package hm

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Boss wake (owner decision 2026-12-09, "Wake on new asks"): the daemon types one short note into the boss pane when
// there are open asks or held runs the boss has not been told about yet, so it settles what is within its authority
// (`--reason`) and leaves the owner's items open. Each item is a durable hm_boss_work row (ask:<id>,
// held:<task>@<judged head>): delivered once, acked when the boss's UserPromptSubmit hook sees the note's wake id, and
// typed again only when the ack does not come within bossWakeAck (at most bossWakeMaxAttempts times) or a new boss
// session starts. A row closes when its item is no longer open or held. The note goes in only while the boss is idle
// (no turn in progress, no dialog) with an empty input line, at most once per bossWakeGap. The note starts with
// BossWakeMarker: the hook never records a prompt that holds it as owner words (owner.said), so nothing the daemon
// types can be quoted as --owner-words. `hivemill config boss_wake off` (owner-reserved) turns it off.

// BossWakeMarker starts every boss wake note. A prompt that contains it anywhere is never owner words.
const BossWakeMarker = "hivemill-wake boss v1"

const (
	bossWakeGap         = 5 * time.Minute  // at most one note per this long
	bossWakeAck         = 15 * time.Minute // a delivered item the hook has not acked is typed again after this
	bossWakeMaxAttempts = 3                // deliveries of one item before it is left to the owner's own reading
	bossWakeMaxRefs     = 20               // items named in one note; the rest go in the next one
)

func init() { Defaults["boss_wake"] = "on" } // off: the daemon never types into the boss pane

func checkBossWakeCfg(key, value string) error {
	if key == "boss_wake" && value != "on" && value != "off" {
		return fmt.Errorf("boss_wake %q refused: use on or off", value)
	}
	return nil
}

// bossWork is one hm_boss_work row: an item the boss is told about by a wake note.
type bossWork struct {
	ID               int64
	Ref, Wake        string
	Delivered, Acked string
	Attempts         int
}

func (s *SQLite) openBossWork() ([]bossWork, error) {
	rows, err := s.db.Query(`SELECT id,ref,wake,COALESCE(delivered,''),COALESCE(acked,''),attempts FROM hm_boss_work
		WHERE closed IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []bossWork
	for rows.Next() {
		var w bossWork
		if err := rows.Scan(&w.ID, &w.Ref, &w.Wake, &w.Delivered, &w.Acked, &w.Attempts); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// syncBossWork opens a row for each current item that has none and closes the open rows of items that are gone.
func (s *SQLite) syncBossWork(refs []string, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := now.UTC().Format(time.RFC3339)
	live := map[string]bool{}
	for _, ref := range refs {
		live[ref] = true
		if _, err := tx.Exec(`INSERT OR IGNORE INTO hm_boss_work(ref,opened) VALUES(?,?)`, ref, at); err != nil {
			return err
		}
	}
	rows, err := tx.Query(`SELECT id,ref FROM hm_boss_work WHERE closed IS NULL`)
	if err != nil {
		return err
	}
	var gone []int64
	for rows.Next() {
		var id int64
		var ref string
		if err := rows.Scan(&id, &ref); err != nil {
			rows.Close()
			return err
		}
		if !live[ref] {
			gone = append(gone, id)
		}
	}
	rows.Close()
	for _, id := range gone {
		if _, err := tx.Exec(`UPDATE hm_boss_work SET closed=? WHERE id=?`, at, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLite) deliverBossWork(ids []int64, wake string, now time.Time) error {
	at := now.UTC().Format(time.RFC3339)
	for _, id := range ids {
		if _, err := s.db.Exec(`UPDATE hm_boss_work SET wake=?, delivered=?, acked=NULL, attempts=attempts+1
			WHERE id=? AND closed IS NULL`, wake, at, id); err != nil {
			return err
		}
	}
	return nil
}

// ackBossWake marks the open rows of one wake note as seen by the boss session.
func (s *SQLite) ackBossWake(wake string, now time.Time) (int64, error) {
	res, err := s.db.Exec(`UPDATE hm_boss_work SET acked=? WHERE wake=? AND wake<>'' AND acked IS NULL AND closed IS NULL`,
		now.UTC().Format(time.RFC3339), wake)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// redeliverBossWork marks every open row as never delivered, for a new boss session that has not seen the notes.
func (s *SQLite) redeliverBossWork() error {
	_, err := s.db.Exec(`UPDATE hm_boss_work SET wake='', delivered=NULL, acked=NULL, attempts=0 WHERE closed IS NULL`)
	return err
}

// bossWakeRefs are the items the boss is told about: every open ask (ask:<id>) and every held run as `hivemill brief`
// lists it (held:<task>@<judged head>: a new head is a new hold).
func (r *Runner) bossWakeRefs(s *SQLite) ([]string, error) {
	asks, err := s.Asks("open")
	if err != nil {
		return nil, err
	}
	var refs []string
	for _, a := range asks {
		refs = append(refs, fmt.Sprintf("ask:%d", a.ID))
	}
	runs, err := r.Store.Runs()
	if err != nil {
		return nil, err
	}
	for i := range runs {
		x := &runs[i]
		if heldForOwner(x) && !x.Eval {
			refs = append(refs, "held:"+x.Task+"@"+or(x.JudgeHead, x.Head))
		}
	}
	return refs, nil
}

// bossWakeDue are the rows to type now: never delivered, or delivered more than bossWakeAck ago without an ack and
// typed fewer than bossWakeMaxAttempts times.
func bossWakeDue(work []bossWork, now time.Time) []bossWork {
	var due []bossWork
	for _, w := range work {
		if w.Acked != "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, w.Delivered)
		if w.Delivered == "" || err != nil || (now.Sub(t) > bossWakeAck && w.Attempts < bossWakeMaxAttempts) {
			due = append(due, w)
		}
	}
	return due
}

// BossWakeNote is the one line typed into the boss: the marker, the wake id the hook acks, the items by id only (never
// a question's text or anyone's quote) and what to do. It holds no approving word (ownerWordsApprove).
func BossWakeNote(wake string, refs []string, more int) string {
	var asks, held []string
	for _, ref := range refs {
		if id, ok := strings.CutPrefix(ref, "ask:"); ok {
			asks = append(asks, "#"+id)
		} else if x, ok := strings.CutPrefix(ref, "held:"); ok {
			task, _, _ := strings.Cut(x, "@")
			held = append(held, task)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s id=%s:", BossWakeMarker, wake)
	if len(asks) > 0 {
		b.WriteString(" new open asks " + strings.Join(asks, ","))
		if len(held) > 0 {
			b.WriteString(";")
		}
	}
	if len(held) > 0 {
		b.WriteString(" new held runs " + strings.Join(held, ","))
	}
	if more > 0 {
		fmt.Fprintf(&b, " (+%d more in the next note)", more)
	}
	b.WriteString(". Settle those within your authority (an ask: hivemill ask answer N with your reason; a held run: --reason)" +
		"; an ask you filed yourself that your authority now covers: act on it yourself with --reason, then withdraw it;" +
		" leave the owner-only ones open;" +
		" the owner is alerted for each decision you record. This note is from the daemon, not the owner.")
	return b.String()
}

// ContainsBossWake reports whether a prompt holds a boss wake note (case and whitespace do not count, so a wrapped or
// re-spaced paste is still caught). Such a prompt is never recorded as owner words.
func ContainsBossWake(prompt string) bool {
	return strings.Contains(normWords(prompt), normWords(BossWakeMarker))
}

var bossWakeIDRe = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(BossWakeMarker) + `\s+id=([0-9]+)`)

// bossWakeIDs are the wake ids of the notes in a prompt.
func bossWakeIDs(prompt string) []string {
	var out []string
	for _, m := range bossWakeIDRe.FindAllStringSubmatch(prompt, -1) {
		out = append(out, m[1])
	}
	return out
}

// BossInputEmpty reports whether a Claude Code screen (`hc read`) shows an empty input line: the last two horizontal
// rules hold exactly one line, the prompt sign alone. Anything else (a draft, a dialog, a screen it cannot read) is
// not empty, so the daemon does not type.
func BossInputEmpty(screen string) bool {
	lines := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	var rules []int
	for i, l := range lines {
		if isRule(l) {
			rules = append(rules, i)
		}
	}
	if len(rules) < 2 {
		return false
	}
	a, b := rules[len(rules)-2], rules[len(rules)-1]
	if b-a != 2 {
		return false
	}
	in := strings.TrimSpace(strings.Trim(strings.TrimSpace(lines[a+1]), "│"))
	return in == "❯" || in == ">"
}

// isRule: a line drawn of box rules only (at least 10), as Claude Code draws above and below its input line.
func isRule(l string) bool {
	rs := []rune(strings.TrimSpace(l))
	if len(rs) == 0 || !isRuleRune(rs[0]) || !isRuleRune(rs[len(rs)-1]) {
		return false
	}
	// Claude Code may draw the session name into the rule (`──── boss ─`): one short label between rule runs is allowed
	n, label, segs, inLabel := 0, 0, 0, false
	for _, c := range rs {
		if isRuleRune(c) {
			n++
			inLabel = false
			continue
		}
		if !inLabel {
			segs++
			inLabel = true
		}
		label++
	}
	return n >= 10 && segs <= 1 && label <= 40
}

func isRuleRune(c rune) bool {
	switch c {
	case '─', '╭', '╮', '╰', '╯':
		return true
	}
	return false
}

// BossWake is the daemon's boss wake step, run after BossKeep: it syncs the items, and when some are due types one
// note into an idle boss with an empty input line. It reports whether it typed.
func (r *Runner) BossWake(now time.Time) bool {
	if !r.bossOn() || r.Store.Cfg("boss_wake") == "off" {
		return false
	}
	s, err := r.sq()
	if err != nil {
		return false
	}
	refs, err := r.bossWakeRefs(s)
	if err != nil {
		r.printf("boss wake: %v\n", err)
		return false
	}
	if err := s.syncBossWork(refs, now); err != nil {
		r.printf("boss wake: %v\n", err)
		return false
	}
	work, err := s.openBossWork()
	if err != nil {
		r.printf("boss wake: %v\n", err)
		return false
	}
	due := bossWakeDue(work, now)
	if len(due) == 0 {
		_ = r.Store.SetMeta("boss_wake_pending", "")
		return false
	}
	pending := func(why string) bool {
		_ = r.Store.SetMeta("boss_wake_pending", fmt.Sprintf("%d items: %s", len(due), why))
		return false
	}
	if ts, err := strconv.ParseInt(r.Store.Meta("boss_wake_last"), 10, 64); err == nil && now.Sub(time.Unix(ts, 0)) < bossWakeGap {
		return pending("next note after " + time.Unix(ts, 0).Add(bossWakeGap).UTC().Format(time.RFC3339))
	}
	l := r.lock(BossName, false)
	if l == nil {
		return pending("boss start|stop holds the lock")
	}
	defer l.Close()
	list, ok := Terminals(r.Tools)
	if !ok {
		return pending("hc cannot list terminals")
	}
	idle := false
	for _, t := range list {
		if t.Name == BossName && t.State == "live" && t.Agent == "claude-code" && (t.Status == "idle" || t.Status == "done") {
			idle = true
		}
	}
	if !idle {
		return pending("boss not idle")
	}
	if rc, screen, _ := r.Tools.HC("read", BossName); rc != 0 || !BossInputEmpty(screen) {
		return pending("boss input line not empty")
	}
	batch, more := due, 0
	if len(batch) > bossWakeMaxRefs {
		batch, more = due[:bossWakeMaxRefs], len(due)-bossWakeMaxRefs
	}
	wake := strconv.FormatInt(now.Unix(), 10)
	ids := make([]int64, len(batch))
	names := make([]string, len(batch))
	for i, w := range batch {
		ids[i], names[i] = w.ID, w.Ref
	}
	if err := r.sendBossWake(BossWakeNote(wake, names, more)); err != nil {
		return pending("send failed: " + firstLine(err.Error()))
	}
	if err := s.deliverBossWork(ids, wake, now); err != nil {
		r.printf("boss wake: %v\n", err)
	}
	_ = r.Store.SetMeta("boss_wake_last", wake)
	_ = r.Store.SetMeta("boss_wake_pending", "")
	_ = r.Log.Emit("boss.woken", nil, Event{Role: BossName, Data: map[string]any{"wake": wake, "items": names, "more": more}})
	return true
}

// sendBossWake is the one way the runner types into the boss: a note that starts with BossWakeMarker, never with
// --force (a blocked boss shows a dialog the note would answer). Prompt still refuses the boss.
func (r *Runner) sendBossWake(note string) error {
	if !strings.HasPrefix(note, BossWakeMarker+" ") || strings.ContainsAny(note, "\r\n") {
		return fmt.Errorf("%w: not a boss wake note", ErrRefused)
	}
	if rc, _, errs := r.Tools.HC("send", BossName, note); rc != 0 {
		return fmt.Errorf("hc send %s: exit %d: %s", BossName, rc, firstLine(errs))
	}
	return nil
}

// ackBossWakePrompt acks the wake notes a boss prompt holds.
func (r *Runner) ackBossWakePrompt(prompt string, now time.Time) {
	s, err := r.sq()
	if err != nil {
		return
	}
	for _, wake := range bossWakeIDs(prompt) {
		if n, err := s.ackBossWake(wake, now); err == nil && n > 0 {
			_ = r.Log.Emit("boss.wake_acked", nil, Event{Role: BossName, Data: map[string]any{"wake": wake, "items": n}})
		}
	}
}
