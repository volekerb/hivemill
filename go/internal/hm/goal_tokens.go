package hm

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"time"

	"factory/go/internal/kit/spend"
)

// GoalTokens separates cache reads from the historical advisory limit tally.
// Cost is a model-priced estimate, never actual billed spend.
type GoalTokens struct {
	Input        int64   `json:"input"`
	Output       int64   `json:"output"`
	CacheRead    int64   `json:"cache_read"`
	CacheWrite5m int64   `json:"cache_write_5m"`
	CacheWrite1h int64   `json:"cache_write_1h"`
	Cost         float64 `json:"estimated_usd"`
	Unpriced     int     `json:"unpriced_requests"`
}

func (t GoalTokens) Tally() int64 { return t.Input + t.Output + t.CacheWrite5m + t.CacheWrite1h }
func (t *GoalTokens) add(b spend.Bucket) {
	t.Input += b.Input
	t.Output += b.Output
	t.CacheRead += b.CacheRead
	t.CacheWrite5m += b.CacheWrite5m
	t.CacheWrite1h += b.CacheWrite1h
	t.Cost += b.Cost
	t.Unpriced += b.Unpriced
}

type GoalTokenSnapshot struct {
	ComputedAt   time.Time             `json:"computed_at"`
	Goals        map[string]GoalTokens `json:"goals"`
	Unattributed GoalTokens            `json:"unattributed"`
}

// CachedGoalTokens reads only SQLite; a missing snapshot is not a zero tally.
func (s *SQLite) CachedGoalTokens() (*GoalTokenSnapshot, error) {
	var raw string
	err := s.db.QueryRow("SELECT value FROM hm_config WHERE key='meta:goal_token_snapshot'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snap GoalTokenSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return nil, err
	}
	if snap.ComputedAt.IsZero() || snap.Goals == nil {
		return nil, errors.New("invalid goal token snapshot")
	}
	return &snap, nil
}

type tokenQuery interface {
	Query(string, ...any) (*sql.Rows, error)
}
type tokenOwner struct {
	Goal   string
	Native bool
}
type tokenAttribution struct {
	Owners map[string]tokenOwner
	Goals  map[string]string
}

// Native task ownership wins over historical agent rows. Conflicting historical
// rows have no reliable owner and remain unattributed instead of double-counting.
func goalTokenAttribution(db tokenQuery) (tokenAttribution, error) {
	a := tokenAttribution{map[string]tokenOwner{}, map[string]string{}}
	rows, err := db.Query("SELECT name FROM pragma_table_info('goals')")
	if err != nil {
		return a, err
	}
	org := false
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return a, err
		}
		org = org || name == "org"
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return a, err
	}
	query := "SELECT id,'claude' FROM goals"
	if org {
		query = "SELECT id,coalesce(org,'claude') FROM goals"
	}
	rows, err = db.Query(query)
	if err != nil {
		return a, err
	}
	for rows.Next() {
		var id, o string
		if err := rows.Scan(&id, &o); err != nil {
			rows.Close()
			return a, err
		}
		a.Goals[id] = o
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return a, err
	}
	rows, err = db.Query("SELECT session_id,coalesce(goal_id,'') FROM agents WHERE coalesce(session_id,'')<>''")
	if err != nil {
		return a, err
	}
	for rows.Next() {
		var sid, g string
		if err := rows.Scan(&sid, &g); err != nil {
			rows.Close()
			return a, err
		}
		if old, ok := a.Owners[sid]; ok && old.Goal != g {
			g = ""
		}
		a.Owners[sid] = tokenOwner{Goal: g}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return a, err
	}
	rows, err = db.Query("SELECT s.sid,coalesce(t.goal_id,'') FROM hm_sessions s LEFT JOIN tasks t ON t.id=s.task")
	if err != nil {
		return a, err
	}
	for rows.Next() {
		var sid, g string
		if err := rows.Scan(&sid, &g); err != nil {
			rows.Close()
			return a, err
		}
		a.Owners[sid] = tokenOwner{g, true}
	}
	err = rows.Err()
	rows.Close()
	return a, err
}

// RefreshGoalTokens is serialized separately from passes. Default-off scheduling
// records attempts before scanning, and publishes one atomic complete snapshot.
// Failed scans leave previous data untouched; failure events are hourly at most.
func (r *Runner) RefreshGoalTokens(ctx context.Context, now time.Time) error {
	every := cfgInt(r.Store, "goal_token_tally_s")
	if every <= 0 {
		return nil
	}
	l := r.lock("goal-tokens", false)
	if l == nil {
		return nil
	}
	defer l.Close()
	s, err := r.sq()
	if err != nil {
		return err
	}
	last, _ := time.Parse(time.RFC3339Nano, s.Meta("goal_token_attempt"))
	if !last.IsZero() && now.Sub(last).Seconds() < float64(every) {
		return nil
	}
	if err := s.SetMeta("goal_token_attempt", now.Format(time.RFC3339Nano)); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	err = r.computeGoalTokens(ctx, now, s)
	if err != nil {
		last, _ := time.Parse(time.RFC3339Nano, s.Meta("goal_token_failure"))
		if last.IsZero() || now.Sub(last) >= time.Hour {
			// Fixed text avoids putting transcript paths or content in public event views.
			if e := s.Event("hivemill", "goal", "", "goal-token-tally-failed", "transcript scan incomplete; previous cached totals retained"); e != nil {
				return e
			}
			if e := s.SetMeta("goal_token_failure", now.Format(time.RFC3339Nano)); e != nil {
				return e
			}
		}
	}
	return err
}

func (r *Runner) computeGoalTokens(ctx context.Context, now time.Time, s *SQLite) error {
	before, err := goalTokenAttribution(s.db)
	if err != nil {
		return err
	}
	totals, err := spend.AllSessionCostsComplete(ctx, filepath.Join(r.Env.UserHome, ".claude", "projects"))
	if err != nil {
		return err
	}
	// An absent registered native transcript is unknown, not zero usage. Legacy
	// archived agents without local logs follow the historical available-log scope.
	for sid, o := range before.Owners {
		if o.Native {
			if _, ok := totals[sid]; !ok {
				return fmt.Errorf("native session %q has no transcript", sid)
			}
		}
	}
	snap := GoalTokenSnapshot{ComputedAt: now, Goals: map[string]GoalTokens{}}
	for id, org := range before.Goals {
		if org != "cursor" {
			snap.Goals[id] = GoalTokens{}
		}
	}
	for sid, b := range totals {
		g := before.Owners[sid].Goal
		if t, ok := snap.Goals[g]; ok {
			t.add(b)
			snap.Goals[g] = t
		} else {
			snap.Unattributed.add(b)
		}
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	after, err := goalTokenAttribution(tx)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(before, after) {
		return errors.New("session ownership changed during goal tally")
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO hm_config(key,value) VALUES('meta:goal_token_snapshot',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", string(raw)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLite) GoalTokenOrg(id string) (string, error) {
	a, err := goalTokenAttribution(s.db)
	if err != nil {
		return "", err
	}
	org, ok := a.Goals[id]
	if !ok {
		return "", fmt.Errorf("no goal %s", id)
	}
	return org, nil
}

// GoalTaskCost is one task's priced sessions (task, gate and judge roles alike), at model prices.
type GoalTaskCost struct {
	Task   string
	USD    float64
	Priced int // sessions with a transcript that could be priced
	Total  int // sessions recorded for the task
}

// GoalCost sums the priced sessions of every task of a goal. Priced is 0 when no session of the goal was priced.
type GoalCost struct {
	USD    float64
	Priced int
	Tasks  []GoalTaskCost // tasks with at least one recorded session, by id
}

// GoalSessionCost prices the sessions of every task of a goal: those in hm_sessions and those only the event log
// names (session.started / session.ended), as the scoreboard does. A session's $ is its local transcript's
// priced requests (one scan for the whole goal) or, when no transcript here prices it, the cumulative USD its
// session.ended logged (a remote session), the same rule as the scoreboard. A session with neither is not priced.
func (r *Runner) GoalSessionCost(goal string) (GoalCost, error) {
	var out GoalCost
	s, err := r.sq()
	if err != nil {
		return out, err
	}
	tasks, err := s.Tasks(goal, "")
	if err != nil {
		return out, err
	}
	of := map[string]string{} // session id -> task
	ofTask := map[string]bool{}
	for _, t := range tasks {
		ofTask[t.ID] = true
		sess, err := s.Sessions(t.ID)
		if err != nil {
			return out, err
		}
		for _, x := range sess {
			of[x.SID] = t.ID
		}
	}
	evs, err := r.Log.Read()
	if err != nil {
		return out, err
	}
	logged := map[string]float64{} // every session's last logged USD; filtered by of below, so event order does not matter
	for _, e := range evs {
		if e.Session == "" || (e.Event != "session.started" && e.Event != "session.ended") {
			continue
		}
		if _, ok := of[e.Session]; !ok && ofTask[e.TaskID] {
			of[e.Session] = e.TaskID
		}
		if e.Event != "session.ended" {
			continue
		}
		if u, ok := usageOf(e); ok { // cumulative: the last line wins
			logged[e.Session] = u.USD
		}
	}
	if len(of) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(of))
	for sid := range of {
		ids = append(ids, sid)
	}
	usd := map[string]float64{}
	for sid, b := range spend.SessionCosts(filepath.Join(r.Env.UserHome, ".claude", "projects"), ids) {
		if b.Requests > b.Unpriced && b.Cost > 0 {
			usd[sid] = b.Cost
		}
	}
	for sid, v := range logged { // the scoreboard's rule: the logged USD only when no transcript here prices it
		if _, ok := of[sid]; ok && usd[sid] == 0 && v > 0 {
			usd[sid] = v
		}
	}
	count := map[string]int{}
	for _, task := range of {
		count[task]++
	}
	at := map[string]int{} // task -> index in out.Tasks, in task id order
	for _, t := range tasks {
		if n := count[t.ID]; n > 0 {
			at[t.ID] = len(out.Tasks)
			out.Tasks = append(out.Tasks, GoalTaskCost{Task: t.ID, Total: n})
		}
	}
	for sid, v := range usd {
		v = math.Round(v*10000) / 10000 // as SessionCosts rounds
		tc := &out.Tasks[at[of[sid]]]
		tc.USD += v
		tc.Priced++
		out.USD += v
		out.Priced++
	}
	return out, nil
}
