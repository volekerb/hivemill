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
	// Tested is the last main head a job finished on; Rechecks maps a head to the reason of its supported recheck
	Tested   string
	Rechecks map[string]string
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

func (r *Runner) saveMainCI(m *mainCI) error {
	_ = os.MkdirAll(r.mainCIDir(), 0o700)
	b, err := json.MarshalIndent(m, "", " ")
	if err == nil {
		err = writeFile(filepath.Join(r.mainCIDir(), m.Project+".json"), string(b), 0o600)
	}
	if err != nil {
		r.printf("main CI %s: %v\n", m.Project, err)
	}
	return err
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
	if err := r.saveMainCI(m); err != nil {
		return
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
		if m.Want {
			r.queueMainCI(m)
		}
		r.saveMainCI(m)
	}
	r.scheduleMainCI()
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
	if r.requeueTimedOut(j, rc) {
		// a job for a newer head replaces this one
		if slices.ContainsFunc(r.ciJobs(), func(x *ciJob) bool { return x.Main == j.Main && x.key() != j.key() && x.Queued.After(j.Queued) }) {
			r.dropCIJob(j)
		}
		return
	}
	if rc == 0 {
		err = r.mainGreen(m, j.Head)
	} else {
		r.keepFailingOutput(j)
		err = r.mainRed(m, j, rc)
	}
	if err == nil {
		m.Tested = j.Head
	}
	if err != nil {
		r.printf("main CI %s: %v\n", m.Project, err) // the result stays for a later look
		return
	}
	_ = r.Log.Emit("ci_gate.gate_cmd", nil, Event{Project: m.Project, Data: map[string]any{"head": j.Head, "exit": rc, "main": true}})
	if err := r.saveMainCI(m); err != nil {
		return
	} // retain the result until state is durable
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
		failures, ok := st["main_failures"].(map[string]any)
		if ok {
			sha, _ := failures[m.Project].(string)
			if r.covers(m.Repo, sha, head) {
				delete(failures, m.Project)
				if len(failures) == 0 && st["by"] == mainCIBy {
					st = nil
				} else {
					st["main_failures"] = failures
					if st["by"] == mainCIBy && len(failures) > 0 {
						keys := make([]string, 0, len(failures))
						for project := range failures {
							keys = append(keys, project)
						}
						slices.Sort(keys)
						st["sha"] = failures[keys[0]]
						st["run"] = fmt.Sprintf("main-ci:%.12s", st["sha"])
					}
				}
				if err := r.Store.SetRedMain(m.Slug, st); err != nil {
					return err
				}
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
	failures := map[string]any{}
	if old, red := r.Store.RedMain(m.Slug); red {
		if prior, ok := old["main_failures"].(map[string]any); ok {
			failures = prior
		}
		if old["by"] != mainCIBy {
			// A local green result cannot clear a failure owned by another monitor.
			st = old
		} else {
			for _, k := range []string{"task", "since"} {
				if v, ok := old[k].(string); ok && v != "" {
					st[k] = v
				}
			}
		}
	}
	failures[m.Project] = j.Head
	st["main_failures"] = failures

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
	text := fmt.Sprintf("red main %s: gate_cmd exit %d on head %.12s; merged since the last green main head: %s; log %s; `hivemill redmain fix %s <T-id>` names the task that may merge",
		m.Slug, rc, j.Head, merged, log, m.Slug)
	if err := r.Store.AlertFeed("red-main", fmt.Sprintf("%s@%.12s", m.Slug, j.Head), ""); err != nil {
		r.printf("main CI %s: %v\n", m.Project, err)
	}
	r.ownerAlert("red-main", text)
	return nil
}

// failingOutputMax bounds the output kept of a failing main job: its last bytes, where a failure shows.
const failingOutputMax = 256 << 10

// stepLogsScript runs in the checkout of a finished job and prints the log files the gate left there: any gate_cmd
// writes its own step logs somewhere under the working directory (for example .gate-tmp/<step>.log) and prints only
// a summary. Files the job made (untracked or ignored; dependency and build trees skipped) that end in .log, .out or
// .txt, the ones that mention a failure first-choice (all of them when none does), at most 40 files, the last 6 KiB
// of each, so that 40 of them fit the kept budget whole.
const stepLogsScript = `
list() { if git rev-parse -q --git-dir >/dev/null 2>&1; then git ls-files -z -o; else find . -type f -not -path './.git/*' -print0; fi; }
pick() {
  n=0; seen=0
  list | while IFS= read -r -d '' f; do
    case "$f" in node_modules/*|*/node_modules/*|vendor/*|*/vendor/*|target/*|*/target/*|.git/*) continue ;; esac
    case "$f" in *.log|*.out|*.txt) ;; *) continue ;; esac
    [ -s "$f" ] && [ ! -L "$f" ] || continue
    seen=$((seen+1)); [ "$seen" -gt 5000 ] && break
    if [ "$1" = all ] || grep -qiE 'fail|panic|fatal|error' -- "$f" 2>/dev/null; then
      n=$((n+1)); [ "$n" -gt 40 ] && break
      printf '===== %s =====\n' "$f"; tail -c 6144 -- "$f"; printf '\n'
    fi
  done
}
out=$(pick fail; echo x); out=${out%x}
if [ -n "${out//[[:space:]]/}" ]; then printf '%s' "$out"; else pick all; fi
`

// keepFailingOutput saves the real output of the failing steps of a failed main job, bounded and scrubbed, as
// failing-output.log in the job directory: the checkout goes with the job, the failing test's name must not. The step
// logs the gate left in the checkout come first; the gate-cmd.log summary is only the fallback, and says so.
func (r *Runner) keepFailingOutput(j *ciJob) {
	_ = os.Remove(filepath.Join(j.Dir, "failing-output.log")) // never a stale one from an earlier run at this head
	var b []byte
	if j.Checkout != "" {
		rc, out := r.jobPlace(j, nil).sh(j.Checkout, time.Minute, jobEnv(), "bash", "-c", stepLogsScript)
		if rc == 0 {
			b = []byte(out)
		} else {
			r.printf("main CI %s: step logs: exit %d\n", j.Task, rc)
		}
	}
	note := ""
	if strings.TrimSpace(string(b)) == "" {
		var err error
		note = "[no step logs were found in the checkout: only the gate summary follows]\n"
		if j.Machine == "" {
			b, err = os.ReadFile(filepath.Join(j.Dir, "gate-cmd.log"))
		} else {
			b, err = r.jobPlace(j, nil).read(path.Join(j.RDir, "log"))
		}
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				r.printf("main CI %s: failing output: %v\n", j.Task, err)
			}
			return
		}
	}
	text := ScrubSecrets(string(b)) // whole, before the cut: a cut must not split a key block
	if len(text) > failingOutputMax {
		text = fmt.Sprintf("[%d bytes cut from the start]\n", len(text)-failingOutputMax) + text[len(text)-failingOutputMax:]
	}
	_ = os.MkdirAll(j.Dir, 0o700)
	if err := writeFile(filepath.Join(j.Dir, "failing-output.log"), note+text, 0o600); err != nil {
		r.printf("main CI %s: failing output: %v\n", j.Task, err)
	}
}

// testedMainHead is the main head the project's last main job finished on. State written before Tested existed has no
// such field: the recorded main failure of the project (the red-main record) is then the authority, and only when none is
// recorded the last green head. Anything unknown or ambiguous is an error: nothing is queued on a guess.
func (r *Runner) testedMainHead(m *mainCI) (string, error) {
	if m.Tested != "" {
		return m.Tested, nil
	}
	st, red := r.Store.RedMain(m.Slug)
	if red {
		if st["run"] == "?" && len(st) == 1 {
			return "", fmt.Errorf("the red-main record of %s cannot be read: the last tested head of %s is unknown", m.Slug, m.Project)
		}
		if raw, has := st["main_failures"]; has {
			failures, ok := raw.(map[string]any)
			if !ok {
				return "", fmt.Errorf("the red-main record of %s has unreadable main failures: the last tested head of %s is unknown", m.Slug, m.Project)
			}
			if v, has := failures[m.Project]; has {
				sha, _ := v.(string)
				if sha == "" {
					return "", fmt.Errorf("the recorded main failure of %s names no head", m.Project)
				}
				return sha, nil
			}
		}
	}
	if m.Green == "" {
		return "", fmt.Errorf("no failure and no green head are recorded for %s: its last tested head is unknown", m.Project)
	}
	return m.Green, nil
}

// MainCIRecheck queues one main CI job for the unchanged main head of project, with the reason on record. The
// boss or the owner may ask; it is refused while a main job of the project is queued or running, when main moved since
// the last result, and for a second recheck at the same head unless the owner themself passes again.
func (r *Runner) MainCIRecheck(project, reason string, again bool) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", fmt.Errorf("%w: a recheck needs a reason", ErrRefused)
	}
	actor := r.Env.Actor
	if actor == "" && !r.Env.AgentSession {
		actor = "owner"
	}
	owner := actor == "owner" && !r.Env.AgentSession
	if role := r.Store.AgentRole(actor); !owner && role != "boss" {
		return "", fmt.Errorf("%w: only owner or boss may recheck main", ErrRefused)
	}
	if again && !owner {
		return "", fmt.Errorf("%w: only the owner may approve a second recheck at the same head", ErrRefused)
	}
	if _, _, ok, err := r.mainGate(project); err != nil {
		return "", err
	} else if !ok {
		return "", fmt.Errorf("%w: %s has no main CI (it needs ci_gate none and a gate_cmd)", ErrRefused, project)
	}
	l := r.lock("localci", true)
	if l == nil {
		return "", errors.New("cannot lock the local CI jobs")
	}
	defer l.Close()
	m, err := r.readMainCI(project)
	if err != nil {
		return "", err
	}
	if m.Repo == "" || m.Base == "" {
		return "", fmt.Errorf("%w: main CI of %s has not run yet", ErrRefused, project)
	}
	if m.Want || slices.ContainsFunc(r.ciJobs(), func(x *ciJob) bool { return x.Main == project && !x.Dropped }) {
		return "", fmt.Errorf("%w: a main job of %s is queued or running", ErrRefused, project)
	}
	if rc, _, errs := r.Tools.Git(m.Repo, "fetch", "-q", "origin", m.Base); rc != 0 {
		return "", fmt.Errorf("cannot fetch %s: %s", m.Base, firstLine(errs))
	}
	rc, head, errs := r.Tools.Git(m.Repo, "rev-parse", "origin/"+m.Base)
	if head = strings.TrimSpace(head); rc != 0 || head == "" {
		return "", fmt.Errorf("cannot read origin/%s: %s", m.Base, firstLine(errs))
	}
	tested, err := r.testedMainHead(m)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrRefused, err)
	}
	if tested != head {
		return "", fmt.Errorf("%w: main of %s is at %.12s, last tested at %q: a changed or untested head queues by itself after a merge", ErrRefused, project, head, tested)
	}
	if prior, done := m.Rechecks[head]; done && !again {
		return "", fmt.Errorf("%w: %.12s was rechecked already (%s): the owner approves another with --again", ErrRefused, head, prior)
	}
	// recorded before the job is queued: a save that fails must not leave a rerun unrecorded
	if m.Rechecks == nil {
		m.Rechecks = map[string]string{}
	}
	prior, had := m.Rechecks[head]
	m.Rechecks[head] = reason
	if err := r.saveMainCI(m); err != nil {
		return "", err
	}
	m.Want = true
	r.queueMainCI(m)
	if m.Want || !slices.ContainsFunc(r.ciJobs(), func(x *ciJob) bool { return x.Main == project && x.Head == head }) {
		if had {
			m.Rechecks[head] = prior
		} else {
			delete(m.Rechecks, head)
		}
		m.Want = false
		r.saveMainCI(m)
		return "", fmt.Errorf("main CI of %s could not be queued", project)
	}
	if err := r.saveMainCI(m); err != nil {
		return head, fmt.Errorf("queued, but the state is not saved: %w", err)
	}
	_ = r.Log.Emit("main_ci.recheck", nil, Event{Project: project, Data: map[string]any{"head": head, "reason": reason, "again": again}})
	r.scheduleMainCI()
	return head, nil
}
