package hm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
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
		Queued: now, Rank: 1, Order: now, Float: true}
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
		if !m.Want && r.mainMovedWhileRed(m) {
			m.Want = true
		}
		if m.Want {
			r.queueMainCI(m)
		}
		r.saveMainCI(m)
	}
	r.scheduleMainCI()
}

// mainMovedWhileRed: main CI holds this project's main red, no main job is queued or running, and origin/<base> is no
// longer the head the last job tested. Only a runner merge queued main CI, and a red main blocks runner merges, so a
// main fixed by a direct push stayed red until someone edited the state by hand (2026-12-08 21:49 to 12-09 22:50).
// It costs one fetch per pass, and only while main is red.
func (r *Runner) mainMovedWhileRed(m *mainCI) bool {
	if m.Repo == "" || m.Base == "" || m.Slug == "" || m.Tested == "" {
		return false
	}
	st, red := r.Store.RedMain(m.Slug)
	if !red || st["by"] != mainCIBy {
		return false
	}
	if failures, _ := st["main_failures"].(map[string]any); failures[m.Project] == nil {
		return false
	}
	if slices.ContainsFunc(r.ciJobs(), func(j *ciJob) bool { return j.Main == m.Project && !j.Dropped }) {
		return false
	}
	if rc, _, _ := r.Tools.Git(m.Repo, "fetch", "-q", "origin", m.Base); rc != 0 {
		return false // the next pass tries again
	}
	rc, head, _ := r.Tools.Git(m.Repo, "rev-parse", "origin/"+m.Base)
	head = strings.TrimSpace(head)
	return rc == 0 && head != "" && head != m.Tested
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
	if rc == 75 && m.Rechecks[j.Head] == "" {
		// exit 75 says the gate could not test (a package timeout under load, a failed fetch): on 2026-12-08 one such
		// result froze merges for 25 h. Run it once more before main is called red; a second 75 is a result.
		if m.Rechecks == nil {
			m.Rechecks = map[string]string{}
		}
		m.Rechecks[j.Head] = "automatic: the gate exited 75 (it could not test)"
		r.keepFailingOutput(j)
		r.dropCIJob(j)
		m.Want = true
		_ = r.Log.Emit("main_ci.recheck", nil, Event{Project: m.Project, Data: map[string]any{"head": j.Head, "exit": rc, "by": "runner", "reason": m.Rechecks[j.Head]}})
		return
	}
	if rc == 0 {
		err = r.mainGreen(m, j.Head)
		if err == nil {
			_ = os.Remove(filepath.Join(j.Dir, "failing-output.log"))
			_ = os.RemoveAll(filepath.Join(j.Dir, "failing-steps"))
		}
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

// stepLogsScript lists bounded, regular step-log inputs. Prefer the explicit status manifest used by custom gates;
// otherwise inspect generated log files. It emits names only: Go reads bounded tails and strong diagnostics, then scrubs before retention.
const stepLogsScript = `
valid() { [ -f "$1" ] && [ -s "$1" ] && [ ! -L "$1" ]; }
if [ -f .gate-tmp/pr.steps ]; then
  n=0
  while read -r step rc || [ -n "$step" ]; do
    case "$step" in ''|*[!a-zA-Z0-9_-]*) continue ;; esac
    f=".gate-tmp/$step.log"
    if [ "$rc" != 0 ] && valid "$f"; then printf '%s\0' "$f"; n=$((n+1)); fi
    [ "$n" -ge 39 ] && break
  done < .gate-tmp/pr.steps
  if [ -s .gate-tmp/pr.web ] && valid .gate-tmp/web.log; then printf '%s\0' .gate-tmp/web.log; n=$((n+1)); fi
  [ "$n" -gt 0 ] && exit 0
fi
list() { if git rev-parse -q --git-dir >/dev/null 2>&1; then git ls-files -z -o; else find . -type f -not -path './.git/*' -print0; fi; }
pick() {
  list | {
    n=0; seen=0
    while IFS= read -r -d '' f; do
      case "$f" in node_modules/*|*/node_modules/*|vendor/*|*/vendor/*|target/*|*/target/*|.git/*|.next/*|*/.next/*|dist/*|*/dist/*) continue ;; esac
      case "$f" in *.log|*.out|*.txt) ;; *) continue ;; esac
      seen=$((seen+1)); [ "$seen" -gt 5000 ] && break
      valid "$f" || continue
      if [ "$1" = all ] || grep -qiE 'fail|panic|fatal|error|not ok' -- "$f" 2>/dev/null; then
        printf '%s\0' "$f"; n=$((n+1)); [ "$n" -ge 40 ] && break
      fi
    done
    [ "$n" -gt 0 ]
  }
}
if ! pick fail; then pick all; fi
`

// Strong diagnostics are read from the entire file even when its bounded tail no longer contains the failure.
// Ignore oversized diagnostic lines rather than cutting through a possible secret. Output is bounded to 200 lines.
const stepDiagnosticsScript = `awk '
  /--- FAIL:|not ok [0-9]+|panic:|^FAIL:/ {
    if (length($0) <= 4096 && index($0, "PRIVATE KEY-----") == 0) { print; n++; if (n >= 200) exit }
  }' "$1"`

var stepKeyEnd = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY-----`)

// A tail can start inside a PEM block. Remove the partial first line and any orphan closing block before scrubbing.
func scrubStepSlice(raw []byte, truncated bool) string {
	text := string(raw)
	if truncated {
		if at := strings.IndexByte(text, '\n'); at >= 0 {
			text = text[at+1:]
		} else {
			return "[partial long line omitted]\n"
		}
		for {
			end := stepKeyEnd.FindStringIndex(text)
			begin := strings.Index(text, "-----BEGIN ")
			if end == nil || (begin >= 0 && begin < end[0]) {
				break
			}
			text = text[end[1]:]
		}
	}
	return ScrubSecrets(text)
}

func stepDiagnosticIndex(strong, tail string) string {
	var out strings.Builder
	seen := map[string]bool{}
	for _, source := range []string{strong, tail} {
		for _, line := range strings.Split(source, "\n") {
			lower := strings.ToLower(line)
			if !strings.Contains(lower, "fail") && !strings.Contains(lower, "panic") && !strings.Contains(lower, "fatal") && !strings.Contains(lower, "error") && !strings.Contains(lower, "not ok") {
				continue
			}
			if seen[line] || len(line) > 4096 || out.Len()+len(line)+1 > 6144 {
				continue
			}
			seen[line] = true
			out.WriteString(line + "\n")
		}
	}
	return out.String()
}

// scrubbedLogTail always scrubs the complete input first, so truncation cannot split a private-key block.
func scrubbedLogTail(raw []byte, limit int) string {
	text := ScrubSecrets(string(raw))
	if len(text) > limit {
		return fmt.Sprintf("[%d bytes cut from the start]\n", len(text)-limit) + text[len(text)-limit:]
	}
	return text
}

// keepFailingOutput reads up to 40 step tails (8 MiB each), plus bounded strong diagnostics from each complete file,
// and retains separate scrubbed files capped to 256 KiB apiece. The index keeps failure lines from BEFORE each tail, so later
// successful sibling output cannot hide the failing test name. The gate summary remains the fallback.
func (r *Runner) keepFailingOutput(j *ciJob) {
	_ = os.Remove(filepath.Join(j.Dir, "failing-output.log"))
	stepDir := filepath.Join(j.Dir, "failing-steps")
	_ = os.RemoveAll(stepDir) // never retain another attempt's steps
	var index strings.Builder
	if j.Checkout != "" {
		p := r.jobPlace(j, nil)
		rc, names := p.sh(j.Checkout, time.Minute, jobEnv(), "bash", "-c", stepLogsScript)
		if rc == 0 {
			n := 0
			deadline := time.Now().Add(time.Minute)
			for _, name := range strings.Split(names, "\x00") {
				clean := path.Clean(name)
				if name == "" || path.IsAbs(name) || clean == ".." || strings.HasPrefix(clean, "../") || n == 40 {
					continue
				}
				remaining := time.Until(deadline)
				if remaining <= 0 {
					break
				}
				readRC, raw := p.sh(j.Checkout, min(remaining, 15*time.Second), jobEnv(), "tail", "-c", "8388608", "--", clean)
				if readRC != 0 {
					break
				}
				if raw == "" {
					continue
				}
				text := scrubStepSlice([]byte(raw), len(raw) >= 8<<20)
				remaining = time.Until(deadline)
				if remaining <= 0 {
					break
				}
				diagRC, diagnostic := p.sh(j.Checkout, min(remaining, 15*time.Second), jobEnv(), "bash", "-c", stepDiagnosticsScript, "step-diagnostics", clean)
				if diagRC != 0 {
					diagnostic = ""
				}
				diagnostic = ScrubSecrets(diagnostic)
				n++
				file := fmt.Sprintf("%03d.log", n)
				if err := os.MkdirAll(stepDir, 0o700); err != nil {
					r.printf("main CI %s: step logs: %v\n", j.Task, err)
					break
				}
				if err := writeFile(filepath.Join(stepDir, file), scrubbedLogTail([]byte(text), failingOutputMax), 0o600); err != nil {
					r.printf("main CI %s: step log: %v\n", j.Task, err)
					continue
				}
				fmt.Fprintf(&index, "===== %q: failing-steps/%s =====\n", clean, file)
				index.WriteString(stepDiagnosticIndex(diagnostic, text))
			}
		} else {
			r.printf("main CI %s: step logs: exit %d\n", j.Task, rc)
		}
	}
	text := index.String()
	if text == "" {
		var b []byte
		var err error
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
		text = "[no readable step logs were found: only the gate summary follows]\n" + scrubbedLogTail(b, failingOutputMax)
	} else if len(text) > failingOutputMax {
		text = text[:failingOutputMax] + "\n[index truncated; all retained steps are in failing-steps/]\n"
	}
	_ = os.MkdirAll(j.Dir, 0o700)
	if err := writeFile(filepath.Join(j.Dir, "failing-output.log"), text, 0o600); err != nil {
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
