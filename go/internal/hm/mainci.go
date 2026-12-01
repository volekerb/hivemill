package hm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Main after merge (docs/judge-ci-gate.md): nothing else tests main of a ci_gate none project, so after a run merges
// its gate_cmd runs on the new main head as a local CI job. A red result sets the repo's red-main record, a green one
// clears it. state/hivemill/mainci/<project>.json keeps what the jobs need; the localci lock guards it.

// mainCIBy marks the red-main records written here: the factory's push-run monitor leaves them alone.
const mainCIBy = "main_ci"

type mainCI struct {
	Project, Slug, Base, Repo string
	// Want: a merge has no job for its main head yet
	Want bool
	// Green is the last main head gate_cmd passed on; Merged lists the PRs merged since then
	Green  string
	Merged []mergedPR
}

type mergedPR struct {
	PR  int
	SHA string
}

func (r *Runner) mainCIDir() string { return filepath.Join(r.Env.StateDir(), "mainci") }

func (r *Runner) readMainCI(project string) (*mainCI, error) {
	m := &mainCI{Project: project}
	b, err := os.ReadFile(filepath.Join(r.mainCIDir(), project+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	return m, json.Unmarshal(b, m)
}

func (r *Runner) saveMainCI(m *mainCI) {
	_ = os.MkdirAll(r.mainCIDir(), 0o700)
	b, err := json.MarshalIndent(m, "", " ")
	if err == nil {
		err = writeFile(filepath.Join(r.mainCIDir(), m.Project+".json"), string(b), 0o600)
	}
	if err != nil {
		r.printf("main CI %s: %v\n", m.Project, err)
	}
}

// mainGate is the gate_cmd that tests main of project: ok only with ci_gate none and a gate_cmd.
func (r *Runner) mainGate(project string) (cmd string, limit time.Duration, ok bool, err error) {
	none, err := r.ciMode(project)
	if err != nil || !none {
		return "", 0, false, err
	}
	cmd, limit, err = r.readProjectGate(project)
	return cmd, limit, err == nil && strings.TrimSpace(cmd) != "", err
}

// startMainCI notes a merged run and queues gate_cmd on the new main head of its project.
func (r *Runner) startMainCI(run *Run) {
	if run.Eval {
		return
	}
	// an unread gate still notes the merge: the next look asks again
	if _, _, ok, err := r.mainGate(run.Project); err == nil && !ok {
		return
	}
	t, err := r.Store.Task(run.Task)
	if err != nil || t == nil {
		r.printf("%s: main CI: cannot read the task: %v\n", run.Task, err)
		return
	}
	l := r.lock("localci", true)
	if l == nil {
		r.printf("%s: main CI: cannot lock the local CI jobs\n", run.Task)
		return
	}
	defer l.Close()
	m, err := r.readMainCI(run.Project)
	if err != nil {
		r.printf("%s: main CI: %v\n", run.Task, err)
		return
	}
	m.Slug, m.Base, m.Repo, m.Want = strings.ToLower(run.Repo), run.Base, t.RepoPath, true
	pr, _ := strconv.Atoi(path.Base(run.PRURL))
	if pr > 0 && !slices.ContainsFunc(m.Merged, func(x mergedPR) bool { return x.PR == pr }) {
		m.Merged = append(m.Merged, mergedPR{PR: pr, SHA: run.MergeSHA})
	}
	r.queueMainCI(m)
	r.saveMainCI(m)
	r.scheduleMainCI()
}

func (r *Runner) scheduleMainCI() {
	for _, err := range r.scheduleCIJobs() {
		r.printf("local CI: %v\n", err)
	}
}

// queueMainCI puts a job for the current main head in the queue, in place of one still queued for an older head. Want
// stays set when it cannot, so a later pass tries again. The caller holds the localci lock.
func (r *Runner) queueMainCI(m *mainCI) {
	cmd, limit, ok, err := r.mainGate(m.Project)
	if err != nil {
		r.printf("main CI %s: %v\n", m.Project, err)
		return
	}
	if !ok {
		m.Want = false
		return
	}
	if rc, _, errs := r.Tools.Git(m.Repo, "fetch", "-q", "origin", m.Base); rc != 0 {
		r.printf("main CI %s: cannot fetch %s: %s\n", m.Project, m.Base, firstLine(errs))
		return
	}
	rc, head, errs := r.Tools.Git(m.Repo, "rev-parse", "origin/"+m.Base)
	if head = strings.TrimSpace(head); rc != 0 || head == "" {
		r.printf("main CI %s: cannot read origin/%s: %s\n", m.Project, m.Base, firstLine(errs))
		return
	}
	now := time.Now()
	j := &ciJob{Task: "main-" + m.Project, Main: m.Project, Head: head, Clone: m.Repo, Cmd: cmd, LimitS: int(limit / time.Second),
		Queued: now, Rank: 1, Order: now}
	j.Dir = filepath.Join(r.mainCIDir(), m.Project, fmt.Sprintf("%.12s", head))
	queued := false
	for _, x := range r.ciJobs() {
		switch {
		case x.Main != m.Project:
		case x.key() == j.key() && !x.Dropped && x.Cmd == cmd && x.LimitS == j.LimitS:
			queued = true
		case x.Started.IsZero() && x.Failed == "" || x.key() == j.key(): // a failed one is reported first
			r.dropCIJob(x)
		}
	}
	if !queued {
		if err := r.saveCIJob(j); err != nil {
			r.printf("main CI %s: %v\n", m.Project, err)
			return
		}
	}
	m.Want = false
}

// requeueMainTimeout queues a main job again after its first timeout, as for a PR job.
func (r *Runner) requeueMainTimeout(j *ciJob, rc int) bool {
	if !j.TimedOut || rc != 124 || j.MainTimeouts > 0 {
		return false
	}
	r.scrubJobLog(j)
	j.MainTimeouts, j.TimedOut, j.Started, j.PID = 1, false, time.Time{}, 0
	if err := r.saveCIJob(j); err != nil {
		r.printf("main CI %s: %v\n", j.Main, err)
		return true // the result stays: a later look tries again
	}
	_ = r.Log.Emit("ci_gate.requeued", nil, Event{Project: j.Main, Data: map[string]any{"head": j.Head, "exit": rc}})
	return true
}

// sweepMainCI records every finished main job and queues the heads still wanted.
func (r *Runner) sweepMainCI() {
	files, _ := filepath.Glob(filepath.Join(r.mainCIDir(), "*.json"))
	if len(files) == 0 {
		return
	}
	l := r.lock("localci", true)
	if l == nil {
		return
	}
	defer l.Close()
	for _, f := range files {
		m, err := r.readMainCI(strings.TrimSuffix(filepath.Base(f), ".json"))
		if err != nil {
			r.printf("main CI: %s: %v\n", f, err)
			continue
		}
		for _, j := range r.ciJobs() {
			if j.Main == m.Project && !j.Dropped {
				r.adoptMainCI(m, j)
			}
		}
		r.handOverRed(m)
		if m.Want {
			r.queueMainCI(m)
		}
		r.saveMainCI(m)
	}
	r.scheduleMainCI()
}

// handOverRed: with no main job any more nothing here would ever clear the record, so the push-run monitor gets it.
func (r *Runner) handOverRed(m *mainCI) {
	if _, _, ok, err := r.mainGate(m.Project); err != nil || ok {
		return
	}
	if st, red := r.Store.RedMain(m.Slug); red && st["by"] == mainCIBy {
		st["by"] = mainCIBy + "_off"
		if err := r.Store.SetRedMain(m.Slug, st); err != nil {
			r.printf("main CI %s: %v\n", m.Project, err)
		}
	}
}

func (r *Runner) adoptMainCI(m *mainCI, j *ciJob) {
	st, rc, err := r.ciJobState(j)
	if err != nil || (st != jobDone && st != jobFailed) {
		return
	}
	cmd, limit, ok, err := r.mainGate(m.Project)
	if err != nil {
		return // unread: nothing to compare the job with
	}
	if !ok || j.Cmd != cmd || j.LimitS != int(limit/time.Second) {
		r.dropCIJob(j) // this result says nothing about the project's gate now
		m.Want = m.Want || ok
		return
	}
	if st == jobFailed {
		r.ownerAlert("main-ci", fmt.Sprintf("main CI of %s could not run on %s head %.12s: %s", m.Project, m.Slug, j.Head, j.Failed))
		r.dropCIJob(j)
		return
	}
	if m.Green != "" && m.Green != j.Head && r.covers(m.Repo, j.Head, m.Green) {
		r.dropCIJob(j) // a newer head already passed
		return
	}
	if r.requeueMainTimeout(j, rc) {
		// a job for a newer head replaces this one
		if slices.ContainsFunc(r.ciJobs(), func(x *ciJob) bool { return x.Main == j.Main && x.key() != j.key() && x.Queued.After(j.Queued) }) {
			r.dropCIJob(j)
		}
		return
	}
	if rc == 0 {
		err = r.mainGreen(m, j.Head)
	} else {
		err = r.mainRed(m, j, rc)
	}
	if err != nil {
		r.printf("main CI %s: %v\n", m.Project, err) // the result stays for a later look
		return
	}
	_ = r.Log.Emit("ci_gate.gate_cmd", nil, Event{Project: m.Project, Data: map[string]any{"head": j.Head, "exit": rc, "main": true}})
	r.saveMainCI(m) // before the job is forgotten
	r.dropCIJob(j)
}

// covers: head is sha or a descendant of it.
func (r *Runner) covers(repo, sha, head string) bool {
	if sha == "" {
		return false
	}
	if sha == head {
		return true
	}
	rc, _, _ := r.Tools.Git(repo, "merge-base", "--is-ancestor", sha, head)
	return rc == 0
}

func (r *Runner) mainGreen(m *mainCI, head string) error {
	if st, red := r.Store.RedMain(m.Slug); red {
		sha, _ := st["sha"].(string)
		if r.covers(m.Repo, sha, head) {
			if err := r.Store.SetRedMain(m.Slug, nil); err != nil {
				return err
			}
		}
	}
	m.Green = head
	m.Merged = slices.DeleteFunc(m.Merged, func(x mergedPR) bool { return r.covers(m.Repo, x.SHA, head) })
	return nil
}

func (r *Runner) mainRed(m *mainCI, j *ciJob, rc int) error {
	log := filepath.Join(j.Dir, "gate-cmd.log")
	r.scrubJobLog(j)
	st := map[string]any{"run": fmt.Sprintf("main-ci:%.12s", j.Head), "sha": j.Head, "url": "", "since": nowISO(), "by": mainCIBy}
	if old, red := r.Store.RedMain(m.Slug); red {
		// the named fix task may still merge, and the freeze keeps its first date
		for _, k := range []string{"task", "since"} {
			if v, ok := old[k].(string); ok && v != "" {
				st[k] = v
			}
		}
	}
	if err := r.Store.SetRedMain(m.Slug, st); err != nil {
		return err
	}
	prs := []int{}
	var names []string
	for _, x := range m.Merged {
		if x.SHA != "" && !r.covers(m.Repo, x.SHA, j.Head) {
			continue // merged after the tested head
		}
		prs = append(prs, x.PR)
		names = append(names, "#"+strconv.Itoa(x.PR))
	}
	_ = r.Log.Emit("main_ci.red", nil, Event{Project: m.Project,
		Data: map[string]any{"repo": m.Slug, "head": j.Head, "exit": rc, "prs": prs, "log": log}})
	merged := "unknown"
	if len(names) > 0 {
		merged = strings.Join(names, ", ")
	}
	text := fmt.Sprintf("red main %s: gate_cmd exit %d on head %.12s; merged since the last green main head: %s; log %s; `factory redmain fix %s <T-id>` names the task that may merge",
		m.Slug, rc, j.Head, merged, log, m.Slug)
	if err := r.Store.AlertFeed("red-main", fmt.Sprintf("%s@%.12s", m.Slug, j.Head), ""); err != nil {
		r.printf("main CI %s: %v\n", m.Project, err)
	}
	r.ownerAlert("red-main", text)
	return nil
}
