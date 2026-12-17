package hm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const repairedRunReason = "repaired: run record damaged, owner retry needed"

var repairTaskID = regexp.MustCompile(`^T-[0-9]+$`)

// RunRepair describes the proposed or completed repair, never the saved payload.
type RunRepair struct {
	Task, State, PRState, Evidence string
	Fields, Discarded              int
	DryRun                         bool
}

func (x RunRepair) String() string {
	prefix := "repaired"
	if x.DryRun {
		prefix = "dry run: would repair"
	}
	s := fmt.Sprintf("%s %s: %d complete fields, %d discarded bytes; state %s, PR %s", prefix, x.Task, x.Fields, x.Discarded, x.State, x.PRState)
	if x.State == Failed {
		s += "; owner retry required (hivemill task retry " + x.Task + ")"
	}
	if x.Evidence != "" {
		s += "; original row saved in " + x.Evidence
	}
	return s
}

type damagedRun struct{ data, state, updated string }

func (s *SQLite) damagedRun(task string) (x damagedRun, err error) {
	err = s.db.QueryRow("SELECT data,state,updated FROM hm_runs WHERE task=?", task).Scan(&x.data, &x.state, &x.updated)
	if errors.Is(err, sql.ErrNoRows) {
		err = fmt.Errorf("%w: no saved run for %s", ErrRefused, task)
	}
	return
}

// salvageRun retains only complete top-level fields before the first damaged
// field. It never substitutes NULs, guesses a value or accepts a partial string.
func salvageRun(task string, data []byte) (*Run, int, int, error) {
	refuse := func(why string) (*Run, int, int, error) {
		return nil, 0, 0, fmt.Errorf("%w: %s: %s", ErrRefused, task, why)
	}
	if json.Valid(data) {
		return refuse("saved JSON is complete; incompatible values require manual inspection")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return refuse("no recoverable JSON object prefix")
	}
	fields := map[string]json.RawMessage{}
	offset := int(d.InputOffset())
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			break
		}
		key, ok := tok.(string)
		if !ok {
			break
		}
		if _, duplicate := fields[key]; duplicate {
			return refuse("duplicate field in the recoverable prefix")
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			break
		}
		fields[key] = value
		offset = int(d.InputOffset())
	}
	b, err := json.Marshal(fields)
	if err != nil {
		return nil, 0, 0, err
	}
	var run Run
	if json.Unmarshal(b, &run) != nil || run.Task != task {
		return refuse("the complete prefix does not identify this run or has incompatible fields")
	}
	return &run, len(fields), len(data) - offset, nil
}

// RepairRun is an offline owner operation. It holds the daemon, pass, dispatch
// and task locks throughout inspection and writing, including a foreign-host
// heartbeat, so a stopped daemon cannot restart in the middle of the repair.
func (r *Runner) RepairRun(task string, dryRun bool) (*RunRepair, error) {
	if r.Env.AgentSession || (r.Env.Actor != "" && r.Env.Actor != "owner") || r.TakeOver {
		return nil, fmt.Errorf("%w: run repair requires the owner with the daemon stopped", ErrRefused)
	}
	if !repairTaskID.MatchString(task) {
		return nil, fmt.Errorf("%w: expected a task id such as T-1234", ErrRefused)
	}
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	lock, err := r.lockErr("daemon", false)
	if err != nil {
		return nil, fmt.Errorf("%w: stop the daemon before run repair: %v", ErrRefused, err)
	}
	defer lock.Close()
	_, release, err := r.holdDaemonLock(context.Background())
	if err != nil {
		return nil, err
	}
	defer release()
	t, err := s.Task(task)
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"pass", "pass-" + t.Project, "dispatch", task} {
		l, err := r.lockErr(name, false)
		if err != nil {
			return nil, fmt.Errorf("%w: stop passes and task actions before run repair (%s): %v", ErrRefused, name, err)
		}
		defer l.Close()
	}
	row, err := s.damagedRun(task)
	if err != nil {
		return nil, err
	}
	if _, err := decodeRun(task, row.data); err == nil {
		return nil, fmt.Errorf("%w: %s already decodes; nothing changed", ErrRefused, task)
	}
	run, fields, discarded, err := salvageRun(task, []byte(row.data))
	if err != nil {
		return nil, err
	}
	for _, pair := range [][2]string{{run.Goal, t.Goal}, {run.Project, t.Project}, {run.Repo, t.GHRepo}, {run.Branch, taskBranch(t)}} {
		if pair[0] != "" && pair[0] != pair[1] {
			return nil, fmt.Errorf("%w: recovered identity disagrees with the task; inspect the saved row manually", ErrRefused)
		}
	}
	run.Goal, run.Project, run.Repo, run.Base, run.Branch = t.Goal, t.Project, t.GHRepo, t.Base, taskBranch(t)
	if t.PRURL != "" && run.PRURL != "" && t.PRURL != run.PRURL {
		return nil, fmt.Errorf("%w: recovered PR disagrees with the task", ErrRefused)
	}
	run.PRURL = or(t.PRURL, run.PRURL)
	result := &RunRepair{Task: task, Fields: fields, Discarded: discarded, DryRun: dryRun, PRState: "unknown"}
	var merged *PR
	if run.PRURL != "" {
		u, err := url.Parse(run.PRURL)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid saved PR URL", ErrRefused)
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if u.Scheme != "https" || u.Host != "github.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || len(parts) != 4 || parts[2] != "pull" || !strings.EqualFold(parts[0]+"/"+parts[1], run.Repo) {
			return nil, fmt.Errorf("%w: the saved PR is not in this task's repository", ErrRefused)
		}
		number, err := strconv.Atoi(parts[3])
		if err != nil || number <= 0 {
			return nil, fmt.Errorf("%w: invalid saved PR number", ErrRefused)
		}
		if pr, err := PRView(r.Tools, run.PRURL); err == nil {
			if pr.Number != number || !strings.EqualFold(pr.URL, run.PRURL) || !ownedContinuationPR(pr, run.Repo, run.Branch) {
				return nil, fmt.Errorf("%w: PR identity could not be verified", ErrRefused)
			}
			result.PRState = pr.State
			if pr.State == "MERGED" {
				_, timeErr := time.Parse(time.RFC3339, pr.MergedAt)
				if pr.MergeCommit == nil || !commitRe.MatchString(pr.MergeCommit.Oid) || timeErr != nil {
					return nil, fmt.Errorf("%w: merged PR has no verified merge commit or time", ErrRefused)
				}
				merged = pr
			}
		}
	}
	if t.Status == "done" && merged == nil {
		return nil, fmt.Errorf("%w: task is done but its merged PR could not be confirmed", ErrRefused)
	}
	// Lost fields can contain approval or held-stop state. Only a confirmed merge
	// is settled automatically; everything else needs an explicit owner retry.
	run.TierApproved, run.Guarded, run.MergeHold = "", "", ""
	run.TierApproval, run.JudgeApproval = nil, nil
	run.HeldAnswer, run.Unattended, run.Car, run.HeldApproval, run.OwnerMerge = 0, false, nil, nil, ""
	run.State, run.Outcome, run.FailReason, run.Ended = Failed, "failed", repairedRunReason, s.now()
	run.RepairPending, run.HookStarted, run.FailKind = true, "", "" // a repaired failure is no spec defect
	if merged != nil {
		markMerged(run, merged, s.now())
		run.RepairPending, run.FailReason = false, ""
	}
	result.State = run.State
	if dryRun {
		return result, nil
	}
	if current, err := s.damagedRun(task); err != nil || current != row {
		return nil, fmt.Errorf("%w: saved run changed during inspection; retry after checking it", ErrRefused)
	}
	result.Evidence, err = r.saveDamagedRun(task, row, s.now())
	if err != nil {
		return nil, fmt.Errorf("preserve damaged row before repair: %w", err)
	}
	if err := s.PutRun(run); err != nil {
		return nil, fmt.Errorf("repair not saved; original row is in %s: %w", result.Evidence, err)
	}
	if err := r.Log.Emit("run.repaired", run, Event{Data: map[string]any{"evidence": result.Evidence, "fields": fields, "discarded_bytes": discarded, "state": run.State, "pr_state": result.PRState}}); err != nil {
		return nil, fmt.Errorf("run was repaired, but its event could not be written (evidence %s): %w", result.Evidence, err)
	}
	if merged != nil {
		err = r.recordMerged(run)
	} else {
		err = s.TaskStatus(task, "blocked", "owner")
	}
	if err != nil {
		return nil, fmt.Errorf("run was repaired, but task bookkeeping failed (evidence %s): %w", result.Evidence, err)
	}
	return result, nil
}

func (r *Runner) saveDamagedRun(task string, row damagedRun, at string) (string, error) {
	if err := os.MkdirAll(r.atticDir(), 0o700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(r.atticDir(), "run-repair-"+task+"-")
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(row.data))
	meta, err := json.MarshalIndent(map[string]any{"task": task, "saved_at": at, "sha256": fmt.Sprintf("%x", sum), "bytes": len(row.data),
		"state_bytes": []byte(row.state), "updated_bytes": []byte(row.updated)}, "", "  ")
	if err != nil {
		return "", err
	}
	for _, x := range []struct{ name, data string }{{"data.bin", row.data}, {"row.json", string(meta)}} {
		f, err := os.OpenFile(filepath.Join(dir, x.name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(x.data)
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return "", err
		}
	}
	d, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return "", err
	}
	parent, err := os.Open(r.atticDir())
	if err != nil {
		return "", err
	}
	defer parent.Close()
	if err := parent.Sync(); err != nil {
		return "", err
	}
	return dir, nil
}
