package hm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/citools/risktier"
	"factory/go/internal/guard"
	"factory/go/internal/shlex"
)

// Finding is one review finding (docs/schemas/review-findings.schema.json).
type Finding struct {
	Severity   string `json:"severity"`
	File       string `json:"file,omitempty"`
	Line       *int   `json:"line,omitempty"`
	Issue      string `json:"issue"`
	Resolution string `json:"resolution"`
}

// Rerun is the gate's own run of one proof.
type Rerun struct {
	ID      int           `json:"id"`
	Kind    string        `json:"kind"`
	OK      *bool         `json:"ok"` // nil = not re-run (flow, manual)
	Note    string        `json:"note"`
	Log     string        `json:"log,omitempty"`
	Receipt *ProofReceipt `json:"receipt,omitempty"`
	rc      int           // of the proof's command; with out, what a run on the base commit is compared with
	out     string
	took    time.Duration
}

// baseRunBudget caps the sum of the time limits of the proofs run again on the base commit, so that pass cannot push a
// gate with slow or hanging proofs past the Stop hook's timeout.
var baseRunBudget = 8 * time.Minute

// baseSlack and twice its head run time is what a proof gets on the base commit: one that hangs there is cut.
var baseSlack = time.Minute

// specDefect starts the problem of a proof that cannot pass as written; reasonSpecDefect is the reason_kind of a task
// that fails with one.
const (
	specDefect       = "spec defect:"
	reasonSpecDefect = "spec_defect"
)

// GateRecord is what one gate run found (kept on the run for the judge packet and the report).
type GateRecord struct {
	SpecDefects map[int]string    `json:"spec_defects,omitempty"`
	Head        string            `json:"head"`
	PRURL       string            `json:"pr_url"`
	Tier        string            `json:"tier"`
	TierWhy     string            `json:"tier_why"`
	Checks      map[string]string `json:"checks"`
	Findings    []Finding         `json:"findings"`
	Reruns      []Rerun           `json:"reruns"`
	Required    []RequiredRun     `json:"required,omitempty"` // the project's required checks, run on Head (required_checks.go)
	TestsBase   int               `json:"tests_base"`
	TestsHead   int               `json:"tests_head"`
	Problems    []string          `json:"problems"`
	// Undecided: ssh to the run's clone-mode machine failed during the checks, so they say nothing about the work
	Undecided bool `json:"undecided,omitempty"`
	// TaskDigest identifies the spec and acceptance text these checks were made against (taskDigest)
	TaskDigest string `json:"task_digest,omitempty"`
	// WorktreeDigest pins the files observed by a passing gate for PR-text-only reuse.
	WorktreeDigest string `json:"worktree_digest,omitempty"`
	// merged is the PR the gate found MERGED: not a worker problem, the hook ends the run as done instead
	merged *PR
}

var (
	resolutionRe = regexp.MustCompile(`(?i)^(fixed|not-a-bug|deferred|duplicate)\b`)
	ranRe        = regexp.MustCompile(`(?m)^Ran (\d+) tests? in |(\d+) passed`)
	commitRe     = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	testDefRe    = `^[[:space:]]+(async[[:space:]]+)?def[[:space:]]+test_`
	severities   = map[string]bool{"high": true, "medium": true, "low": true, "info": true}
)

// CheckFindings validates .hivemill/findings.json.
func CheckFindings(path string) ([]string, []Finding) {
	probs, f, _ := checkFindings(path)
	return probs, f
}

func checkFindings(path string) ([]string, []Finding, string) {
	return parseFindings(os.ReadFile(path))
}

// parseFindings is checkFindings over the result of a read, here or on a clone-mode machine.
func parseFindings(b []byte, err error) ([]string, []Finding, string) {
	if errors.Is(err, fs.ErrNotExist) {
		return []string{"no .hivemill/findings.json: run /code-review, fix the findings, then write the file (see your role steps)"}, nil, ""
	}
	var doc struct {
		Head     string    `json:"head"`
		Findings []Finding `json:"findings"`
	}
	if err != nil || json.Unmarshal(b, &doc) != nil || doc.Findings == nil && !bytes.Contains(b, []byte(`"findings"`)) {
		return []string{`.hivemill/findings.json must be valid JSON: {"head": "<sha>", "findings": [...]}`}, nil, ""
	}
	var probs []string
	for i, f := range doc.Findings {
		if !severities[f.Severity] {
			probs = append(probs, fmt.Sprintf("finding %d: severity must be high, medium, low or info", i+1))
		}
		if strings.TrimSpace(f.Issue) == "" {
			probs = append(probs, fmt.Sprintf("finding %d: issue is empty", i+1))
		}
		if !resolutionRe.MatchString(f.Resolution) {
			probs = append(probs, fmt.Sprintf("finding %d: resolution must start with fixed, not-a-bug, deferred or duplicate", i+1))
		}
	}
	return probs, doc.Findings, doc.Head
}

// onlyBaseMerges reports whether head is the reviewed commit plus nothing but clean merges of origin/base, so the review
// still holds. Each commit on head's first-parent path down to reviewed must merge a commit of origin/base, and its tree
// must be exactly git's own merge of its two parents: a conflict resolution or any edit in the merge needs a new review.
// A local branch named like the base, a replace ref or a local merge rule must not widen this by accident, so the base is
// named by its full ref, replace objects are off and such rules refuse. This is no defence against a forged clone: the
// head in findings.json is the session's own statement. at is where the worktree is.
func onlyBaseMerges(at place, wt, base, reviewed, head string) bool {
	g := func(args ...string) (int, string, string) {
		return at.git(wt, append([]string{"--no-replace-objects", "-c", "core.attributesFile=/dev/null"}, args...)...)
	}
	if !commitRe.MatchString(reviewed) || localMergeRules(at, wt) { // session text: only a full commit id reaches git
		return false
	}
	rc, log, _ := g("log", "--first-parent", "--no-show-signature", "--format=%H %P %T", reviewed+".."+head)
	if rc != 0 || log == "" {
		return false
	}
	next := head
	for _, ln := range strings.Split(strings.TrimSpace(log), "\n") {
		f := strings.Fields(ln) // commit, first parent, second parent, tree
		if len(f) != 4 || f[0] != next {
			return false
		}
		if rc, _, _ := g("merge-base", "--is-ancestor", f[2], "refs/remotes/origin/"+base); rc != 0 {
			return false
		}
		// merge-tree reads .gitattributes from the checkout: they must be the ones this merge was made with.
		if rc, _, _ := g("diff", "--quiet", f[1], "--", ":(glob)**/.gitattributes"); rc != 0 {
			return false
		}
		if rc, out, _ := g("merge-tree", "--write-tree", f[1], f[2]); rc != 0 || strings.TrimSpace(out) != f[3] {
			return false
		}
		next = f[1]
	}
	return next == reviewed
}

// localMergeRules reports whether the clone has uncommitted rules that change how git merges (a merge driver, a default
// driver, info/attributes, an untracked .gitattributes over tracked files), or cannot be asked: git would then repeat a merge the review
// never saw, such as a union of two conflicting sides.
func localMergeRules(at place, wt string) bool {
	g := at.git
	if rc, _, _ := g(wt, "config", "--get-regexp", `^merge\.(default$|.*\.driver$)`); rc != 1 { // 1 = no such key
		return true
	}
	rc, attrs, _ := g(wt, "rev-parse", "--git-path", "info/attributes")
	if attrs = strings.TrimSpace(attrs); rc != 0 || attrs == "" {
		return true
	}
	if !filepath.IsAbs(attrs) {
		attrs = filepath.Join(wt, attrs)
	}
	if _, err := at.read(attrs); !errors.Is(err, fs.ErrNotExist) {
		return true
	}
	// Ignored files count too. One whose directory holds no tracked file (an installed dependency's own) shapes no merge.
	rc, others, _ := g(wt, "ls-files", "-z", "--others", "--", ":(glob)**/.gitattributes")
	if rc != 0 {
		return true
	}
	var dirs []string
	for _, f := range strings.Split(others, "\x00") {
		if f != "" {
			dirs = append(dirs, ":(literal)"+path.Dir(f))
		}
	}
	if len(dirs) == 0 {
		return false
	}
	rc, tracked, _ := g(wt, append([]string{"ls-files", "--"}, dirs...)...)
	return rc != 0 || strings.TrimSpace(tracked) != ""
}

// ReviewRan reports whether a /code-review ran in this round: Claude Code records a forked skill run as
// <projects>/<dir>/<session>/subagents/agent-*.forked-skill.json with "skillName": "code-review". The file must belong
// to one of the task's sessions and be newer than the round start.
func (r *Runner) ReviewRan(run *Run) bool {
	since, err := time.Parse(time.RFC3339, run.RoundStart)
	if err != nil {
		since = time.Time{}
	}
	sess, _ := r.Store.Sessions(run.Task)
	for _, s := range sess {
		if s.Role != "task" {
			continue
		}
		if run.cloned() {
			if r.remoteReviewRan(run.Machine, s.SID, since) {
				return true
			}
			continue
		}
		m, _ := filepath.Glob(filepath.Join(r.Env.UserHome, ".claude", "projects", "*", s.SID, "subagents", "*.forked-skill.json"))
		for _, f := range m {
			fi, err := os.Stat(f)
			if err != nil || fi.ModTime().Before(since) {
				continue
			}
			b, _ := os.ReadFile(f)
			var d struct {
				SkillName string `json:"skillName"`
			}
			if json.Unmarshal(b, &d) == nil && d.SkillName == "code-review" {
				return true
			}
		}
	}
	return false
}

// reviewedBefore reports whether an earlier round of run had a decided gate on head whose /code-review ran in that
// round and whose findings.json was valid: the last gate.json the factory itself wrote in that round's log directory. A
// carried review is not carried again.
func (r *Runner) reviewedBefore(run *Run, head string) bool {
	if !commitRe.MatchString(head) {
		return false
	}
	for round := run.Round - 1; round >= 0; round-- {
		b, err := os.ReadFile(filepath.Join(r.logDir(&Run{Task: run.Task, Round: round}), "gate.json"))
		if err != nil {
			continue
		}
		var g GateRecord
		if json.Unmarshal(b, &g) != nil || g.Head != head || g.Undecided || g.Checks["review"] != "/code-review ran in this round" {
			continue
		}
		passed := true
		for _, p := range g.Problems {
			passed = passed && !strings.HasPrefix(p, "review:") && !strings.HasPrefix(p, "findings:")
		}
		if passed {
			return true
		}
	}
	return false
}

// remoteReviewRan is ReviewRan's look at the Claude Code records of one session on a clone-mode machine.
func (r *Runner) remoteReviewRan(machine, sid string, since time.Time) bool {
	rc, _, _ := r.rsh(machine, "", 60*time.Second, fmt.Sprintf(`sid=%s; since=%d
for f in "$HOME"/.claude/projects/*/"$sid"/subagents/*.forked-skill.json; do
  [ -f "$f" ] || continue
  m=$(stat -c %%Y "$f" 2>/dev/null || stat -f %%m "$f") || continue
  if [ "$m" -ge "$since" ] && grep -qE '"skillName"[[:space:]]*:[[:space:]]*"code-review"' "$f"; then exit 0; fi
done
exit 1`, shlex.Quote(sid), max(since.Unix(), 0)))
	return rc == 0
}

// CheckEvidence requires an entry for each criterion the worker owns.
func CheckEvidence(path string, crit []Criterion) []string {
	b, err := os.ReadFile(path)
	return parseEvidence(b, err, crit)
}

func parseEvidence(b []byte, err error, crit []Criterion) []string {
	if errors.Is(err, fs.ErrNotExist) {
		if len(crit) > 0 && !slices.ContainsFunc(crit, func(c Criterion) bool { return !c.RunnerOnly }) {
			return nil
		}
		return []string{"no .hivemill/evidence.json: map each worker criterion to its proof, command and exit code"}
	}
	var doc struct {
		Criteria []struct {
			ID     json.Number `json:"id"`
			Status any         `json:"status"`
		} `json:"criteria"`
	}
	if err != nil || json.Unmarshal(b, &doc) != nil {
		return []string{`.hivemill/evidence.json must be valid JSON: {"criteria": [...]}`}
	}
	have, pending := map[int]bool{}, map[int]bool{}
	for _, c := range doc.Criteria {
		if n, err := strconv.Atoi(string(c.ID)); err == nil {
			have[n] = true
			if s, _ := c.Status.(string); strings.EqualFold(strings.TrimSpace(s), pendingExternal) {
				pending[n] = true
			}
		}
	}
	var missing, internal []string
	for _, c := range crit {
		if !c.RunnerOnly && !have[c.ID] {
			missing = append(missing, strconv.Itoa(c.ID))
		}
		if pending[c.ID] && !externalCriterion(c) {
			internal = append(internal, strconv.Itoa(c.ID))
		}
	}
	var problems []string
	if len(missing) > 0 {
		problems = append(problems, ".hivemill/evidence.json has no entry for criteria "+strings.Join(missing, ", "))
	}
	if len(internal) > 0 {
		problems = append(problems, `.hivemill/evidence.json: only a "manual: [external]" criterion can be "`+pendingExternal+
			`", not criteria `+strings.Join(internal, ", "))
	}
	return problems
}

// TestArgv is how a test: proof runs. A proof with a space in it is a shell command run in the clone, passing on
// exit 0 (`test:pnpm --filter web test`, `test:go test ./internal/x`: any project's own test or gate command); else
// it is Python unittest: a tests/ file (`test:tests/test_x.py`) or a dotted id under tests/ (`test:tests.test_x.T.t`).
func TestArgv(wt, name string) ([]string, string) {
	return testArgv(place{}, wt, name)
}

func testArgv(p place, wt, name string) ([]string, string) {
	if strings.ContainsAny(strings.TrimSpace(name), " \t") {
		return []string{"bash", "-c", name}, wt
	}
	if strings.HasSuffix(name, ".py") {
		dir := filepath.Dir(name)
		if dir == "." {
			dir = "tests"
		}
		return []string{"python3", "-m", "unittest", "discover", "-s", dir, "-p", filepath.Base(name)}, wt
	}
	if !p.isDir(filepath.Join(wt, "tests")) {
		return nil, ""
	}
	return []string{"python3", "-m", "unittest", strings.TrimPrefix(name, "tests.")}, filepath.Join(wt, "tests")
}

func cleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "CLAUDE") || strings.HasPrefix(kv, "GH_TOKEN=") || strings.HasPrefix(kv, "GITHUB_TOKEN=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// RerunProofs runs every test: and cmd: proof of the DB criteria (never the session's evidence file) in the run's
// clone, on the run's machine (proofrun.go).
func (r *Runner) RerunProofs(run *Run, crit []Criterion, logdir string) []Rerun {
	return r.rerunProofs(r.at(run), run, crit, logdir)
}

// rerunProofs is RerunProofs with the place of the worktree: a clone-mode run's proofs run there over ssh, and the logs
// are written here. limits, by criterion id, ends a proof sooner than proofTimeout (exit 124).
func (r *Runner) rerunProofs(at place, run *Run, crit []Criterion, logdir string, limits ...map[int]time.Duration) []Rerun {
	var head string
	if len(limits) == 0 && r.Tools.Git != nil {
		_, head, _ = at.git(run.Worktree, "rev-parse", "HEAD")
	}
	return r.runProofsAtHead(at, run, crit, logdir, head, limits...)
}

func (r *Runner) runProofsAtHead(at place, run *Run, crit []Criterion, logdir, head string, limits ...map[int]time.Duration) []Rerun {
	defer r.holdGate(run)()
	var out []Rerun
	wt := run.Worktree
	proofs := &proofRunner{r: r, run: run}
	for _, c := range crit {
		x := Rerun{ID: c.ID, Kind: c.Kind}
		proof, err := c.runnerProof()
		if err != nil {
			x.OK, x.Note = new(bool), err.Error()
			out = append(out, x)
			continue
		}
		var argv []string
		dir := wt
		switch c.Kind {
		case "manual", "flow":
			x.Note = "not re-run (" + c.Kind + ")"
			out = append(out, x)
			continue
		case "test":
			if len(limits) > 0 && limits[0][c.ID] > 0 && !strings.ContainsAny(strings.TrimSpace(c.Proof), " \t") && !strings.HasSuffix(c.Proof, ".py") {
				// Check the baseline test directory inside the bounded command,
				// rather than spending another SSH timeout before it starts.
				argv = []string{"bash", "-c", `cd "$1/tests" || exit 125; exec python3 -m unittest "$2"`, "proof", wt, strings.TrimPrefix(c.Proof, "tests.")}
			} else {
				argv, dir = testArgv(at, wt, c.Proof)
			}
			if argv == nil {
				f := false
				x.OK, x.Note = &f, TestProofProblem(c.Proof, false)
				if x.Note == "" {
					x.Note = "no Python tests/ dir: write the proof as the project's test command (test:pnpm test) or as cmd:"
				}
				out = append(out, x)
				continue
			}
		case "cmd":
			if proof != nil {
				dir, argv = proof.command(wt)
			} else {
				// A successful output filter must not hide a command that never ran.
				argv = []string{"bash", "-o", "pipefail", "-c", c.Proof}
			}
		default:
			argv = []string{"bash", "-c", c.Proof}
		}
		var rc int
		var text string
		limit := proofTimeout
		x.Log = filepath.Join(logdir, fmt.Sprintf("proof-%d.log", c.ID))
		x.Receipt = c.receipt(head)
		began := time.Now()
		if len(limits) > 0 && limits[0][c.ID] > 0 {
			// The baseline checkout exists on this place, not on a proof fallback
			// machine. Enforce the deadline in the native transport even without timeout(1).
			limit = min(proofTimeout, limits[0][c.ID])
			rc, text = r.boundedProofAt(at, run, dir, limit, argv...)
		} else if run.cloned() {
			rc, text = at.sh(dir, proofTimeout, cleanEnv(), argv...)
			r.logProof(run, x, at.machine, rc, began)
		} else {
			rc, text, limit = proofs.sh(x, dir, argv)
		}
		x.rc, x.out, x.took = rc, text, time.Since(began)
		x.Receipt.Exit = &rc
		logErr := os.WriteFile(x.Log, []byte(text), 0o600)
		ok := rc == 0
		x.Note = fmt.Sprintf("exit %d", rc)
		if c.Kind == "cmd" {
			ok, x.Note = ExpectOK(c.Expect, rc, text)
			if ok && proofDidNotRun(c.Expect, rc, text) {
				ok, x.Note = false, fmt.Sprintf("exit %d: the proof likely did not run (a command not found or not executable, "+
					"a shell syntax error or an unset ${VAR:?}), so its output proves nothing", rc)
			}
		}
		if proof != nil && ok {
			if err := proof.verify(text); err != nil {
				ok, x.Note = false, err.Error()
			} else if logErr != nil {
				ok, x.Note = false, "cannot record runner evidence: "+logErr.Error()
			} else if len(limits) == 0 {
				if !commitRe.MatchString(head) {
					ok, x.Note = false, "runner proof has no verified HEAD"
				} else if code, now, _ := at.git(wt, "rev-parse", "HEAD"); code != 0 || now != head {
					ok, x.Note = false, "runner proof has no matching HEAD"
				}
			}
		}
		if rc == 124 {
			ok, x.Note = false, timeoutNote(limit)
		}
		x.OK = &ok
		out = append(out, x)
	}
	return out
}

// bashErrorRe is bash -c's (or eval's) message about its own command string: "bash: -c: line 1: syntax error ...".
// The shell and its source ("bash: -c") are never translated; the rest may be in the shell's language ("Zeile 1:
// Syntaxfehler"), and some languages put a space before the colon ("bash: -c : ligne 1 : "). It is not anchored to a
// line start: the proof's own output without a trailing newline may come right before it.
var bashErrorRe = regexp.MustCompile(`bash: (?:-c|eval) ?: \S+ \d+ ?: `)

// proofDidNotRun reports a cmd: proof whose shell ran nothing: exit 126 or 127, or a nonzero exit with bash's message about a
// command string it could not parse (the proof as the shell got it, which a transport may have changed: T-2328). Its
// output is an error message that may still hold the expected text (bash quotes the line it cannot parse), so only an
// explicit `=> exit 126` or `=> exit 127` may accept the first two, and nothing accepts the syntax error. A proof that
// ran a script whose own bash -c failed with a nonzero exit fails too: it cannot be told apart, and a failed proof is safe.
func proofDidNotRun(expect string, rc int, text string) bool {
	if rc != 0 && bashErrorRe.MatchString(text) {
		return true
	}
	return (rc == 126 || rc == 127) && !exitRe.MatchString(strings.TrimSpace(expect))
}

func baseCheckout(wt string) string { return wt + ".hivemill-base" }

// dropBaseCheckout removes the base checkout, also one an interrupted gate left half made: a proof that searches the
// clone must not see the old code.
func dropBaseCheckout(at place, task *Run, deadline time.Time) {
	for _, argv := range [][]string{{"rm", "-rf", baseCheckout(task.Worktree)}, {"git", "-c", "core.hooksPath=/dev/null", "worktree", "prune"}} {
		if left := time.Until(deadline); left > 0 {
			at.r.boundedProofAt(at, task, task.Worktree, left, argv...)
		}
	}
}

// specDefects says which failed proofs are the spec's fault, by criterion id, and why: the command exits 2, 126 or 127
// (usage error, command not executable or not found), the gate has no command for it, or it fails with the same exit code and output on the base commit mb, checked out under
// a sibling checkout for this. A proof that timed out, never ran or is over baseRunBudget is not run on the base.
func (r *Runner) specDefects(at place, run *Run, crit []Criterion, reruns []Rerun, mb, logdir string) map[int]string {
	out := map[int]string{}
	deadline := time.Now().Add(baseRunBudget)
	cleanup := min(30*time.Second, baseRunBudget/4)
	failed := map[int]Rerun{}
	var onBase []Criterion
	limits := map[int]time.Duration{}
	var spent time.Duration
	for i, x := range reruns { // reruns[i] is the run of crit[i]
		limit := 2*x.took + baseSlack
		switch {
		case x.OK == nil || *x.OK || x.rc == 124:
		case x.Log == "": // testArgv has no command for it
			out[x.ID] = "the gate has no way to run it"
		case x.rc == 2 || x.rc == 126 || x.rc == 127:
			out[x.ID] = fmt.Sprintf("exit %d: a usage error or a command that cannot run", x.rc)
		case spent+limit <= baseRunBudget:
			spent += limit
			limits[x.ID] = limit
			failed[x.ID] = x
			onBase = append(onBase, crit[i])
		}
	}
	if len(onBase) == 0 || !commitRe.MatchString(mb) {
		return out
	}
	wt := run.Worktree
	dir := baseCheckout(wt)
	defer dropBaseCheckout(at, run, deadline)
	left := time.Until(deadline) - cleanup
	if left <= 0 {
		return out
	}
	if rc, errs := r.boundedProofAt(at, run, wt, left, "git", "-c", "core.hooksPath=/dev/null", "worktree", "add", "-f", "-q", "--detach", dir, mb); rc != 0 {
		r.printf("%s: no checkout of the base commit: %s\n", run.Task, errs)
		return out
	}
	base := *run
	base.Worktree = dir
	logs := filepath.Join(logdir, "base")
	_ = os.MkdirAll(logs, 0o700)
	same := func(s string) string { return strings.ReplaceAll(s, dir, wt) }
	for _, criterion := range onBase {
		left := time.Until(deadline) - cleanup
		if left <= 0 {
			break
		}
		limits[criterion.ID] = min(limits[criterion.ID], left)
		x := r.rerunProofs(at, &base, []Criterion{criterion}, logs, limits)[0]
		head := failed[x.ID]
		if x.OK != nil && !*x.OK && x.Log != "" && x.rc == head.rc && same(x.out) == same(head.out) {
			out[x.ID] = "it fails the same way on the base commit" // no sha: a repeated block must read the same
		}
	}
	return out
}

func (r *Runner) testCount(p place, wt, ref string) int {
	rc, out, _ := p.git(wt, "grep", "-h", "-E", testDefRe, ref, "--", "tests")
	if rc != 0 && rc != 1 {
		return -1
	}
	if out == "" {
		return 0
	}
	return len(strings.Split(out, "\n"))
}

func (r *Runner) findPR(run *Run, t *Task) string {
	if t.PRURL != "" {
		return t.PRURL
	}
	return r.openPR(run)
}

// listOpenPR prints the URL of the open PR of a branch of the repo itself: `--head` also matches a fork's branch of
// the same name, which is not the factory's to adopt or close.
func (r *Runner) listOpenPR(repo, branch string) (int, string, string) {
	return r.listPR(repo, branch, "open")
}

// listPR is listOpenPR for any PR state.
func (r *Runner) listPR(repo, branch, state string) (int, string, string) {
	return r.Tools.GH("", "pr", "list", "-R", repo, "--head", branch, "--state", state, "--json", "url,isCrossRepository",
		"-q", "[.[]|select(.isCrossRepository|not)][0].url")
}

// openPR is the open PR of the run's branch ("": none, or gh failed).
func (r *Runner) openPR(run *Run) string {
	rc, out, _ := r.listOpenPR(run.Repo, run.Branch)
	if rc != 0 {
		return ""
	}
	return strings.TrimSpace(out)
}

// headPR is the URL of the run's branch PR, open or not, that is at head, or "". Task branches are used again by later
// runs, so a merged or closed PR counts only at that head.
func (r *Runner) headPR(run *Run, head string) string {
	rc, out, _ := r.Tools.GH("", "pr", "list", "-R", run.Repo, "--head", run.Branch, "--state", "all", "--json", "url,headRefOid",
		"-q", fmt.Sprintf(`[.[] | select(.headRefOid == %q)][0].url // empty`, head))
	if rc != 0 {
		return ""
	}
	return strings.TrimSpace(out)
}

// affected runs native Go validation; other projects must set a gate_cmd.
func (r *Runner) affected(wt, base string) (bool, string) {
	return r.affectedAt(place{r: r}, nil, "", wt, base)
}

func (r *Runner) affectedAt(p place, run *Run, bin, wt, base string) (bool, string) {
	self, err := SelfBinary()
	if bin != "" {
		self, err = bin, nil
	}
	if err != nil || !filepath.IsAbs(self) {
		return false, "native test gate binary unavailable; configure gate_cmd"
	}
	env := cleanEnv()
	if p.machine == "" {
		env = r.markEnv(run, env) // the gate's test servers carry the run's marker, so the reap finds them
	}
	rc, text := p.sh(wt, 30*time.Minute, env, self, "affected", "--root", wt, "--base", "origin/"+base, "--run")
	tail := lastLines(text, 8)
	if rc != 0 {
		return false, fmt.Sprintf("Go validation incomplete or failed (exit %d):\n%s", rc, tail)
	}
	n := 0
	for _, m := range ranRe.FindAllStringSubmatch(text, -1) {
		v, _ := strconv.Atoi(m[1] + m[2])
		n += v
	}
	if n == 0 && !strings.Contains(text, "no tests: unchanged tree") {
		return false, "native gate reported no completed tests:\n" + tail
	}
	return true, fmt.Sprintf("Go validation ok, ran %d tests", n)
}

func lastLines(s string, n int) string {
	ls := strings.Split(strings.TrimSpace(s), "\n")
	if len(ls) > n {
		ls = ls[len(ls)-n:]
	}
	return strings.Join(ls, "\n")
}

// publicText runs the public-text guard over what the branch publishes and over the PR text: owner terms and secrets
// for a public_text_repos repo, the secret checks alone for any other. A failure names the part that failed.
func (r *Runner) publicText(repo, wt, base string, pr *PR) (bool, string) {
	ok, note, _ := r.publicTextAt(repo, wt, base, "HEAD", pr)
	return ok, note
}

// publicTextAt is publicText over the commits of base..head in wt. hit says that a check ran and found something (exit 1), as
// against one that could not run (no terms, no allowlist, no repo list).
func (r *Runner) publicTextAt(repo, wt, base, head string, pr *PR) (ok bool, note string, hit bool) {
	public, err := r.publicTextRepo(repo)
	if err != nil {
		return false, err.Error(), false
	}
	scan, args := guard.CISecretsGuardMain, []string(nil)
	terms, why := r.guardArgs()
	switch {
	case public && why != "":
		return false, why, false
	case public:
		scan, args = guard.CIPublicTextGuardMain, terms
	case why == "": // private repo: the terms only mask what the note shows
		args = terms
	}
	check := func(what, stdin string, mode ...string) (bool, string, bool) {
		var out, errb bytes.Buffer
		rc := scan(append(append([]string{}, args...), mode...), strings.NewReader(stdin), &out, &errb)
		if rc == 0 {
			return true, "", false
		}
		// no hit line (the guard could not decide): name every check that was running
		part := "secrets"
		owner, secrets := guard.CIHitParts(out.String())
		switch {
		case owner && secrets, public && !owner && !secrets:
			part = "owner terms and secrets"
		case owner:
			part = "owner terms"
		}
		return false, fmt.Sprintf("public-text guard (%s) on %s exited %d: %s", part, what, rc, lastLines(out.String()+errb.String(), 6)), rc == 1 && (owner || secrets)
	}
	allow := filepath.Join(r.Env.Home, "ci", "scrub_allowlist.txt")
	if ok, note, hit := check("the commits", "", "push", "origin/"+base, head, "--repo", wt, "--allowlist", allow); !ok {
		return false, note, hit
	}
	if pr != nil {
		if ok, note, hit := check("the PR title/body", pr.Title+"\n"+pr.Body, "text", "-"); !ok {
			return false, note, hit
		}
	}
	if !public {
		return true, "no secrets (owner terms not checked: the repo is not in public_text_repos)", false
	}
	return true, "no hits", false
}

// guardArgs are the public-text guard's owner-terms arguments; why says that there are no terms, so nothing may pass.
func (r *Runner) guardArgs() (args []string, why string) {
	terms := r.Store.FactoryCfg("scrub_terms_file")
	if terms == "" && os.Getenv("SCRUB_TERMS_FILE") == "" {
		return nil, "no owner terms: set them with `hivemill config scrub_terms_file /abs/path` (the check never passes without them)"
	}
	if terms != "" {
		args = []string{"--terms-file", terms}
	}
	return args, ""
}

// guardText runs the public-text guard over one text.
func (r *Runner) guardText(args []string, text string) (int, string) {
	var out, errb bytes.Buffer
	rc := guard.CIPublicTextGuardMain(append(append([]string{}, args...), "text", "-"), strings.NewReader(text), &out, &errb)
	return rc, out.String()
}

// Gate runs every check in the task clone and returns the record (Problems empty = pass).
func (r *Runner) Gate(run *Run) *GateRecord {
	run.pr, run.prRead = nil, false
	defer r.holdGate(run)()
	started := time.Now()
	at := r.at(run) // the worktree, its commands and its .hivemill files may be on a clone-mode machine
	lost := false
	at.lost = &lost
	g := at.git
	wt, base := run.Worktree, run.Base
	dropBaseCheckout(at, run, time.Now().Add(30*time.Second)) // left by an interrupted gate: no check or proof may see the old code
	rec := &GateRecord{Checks: map[string]string{}}
	t, err := r.Store.Task(run.Task)
	if err != nil {
		rec.Problems = []string{err.Error()}
		return rec
	}
	crit := Criteria(t.Acceptance)
	rec.TaskDigest = taskDigest(t)
	logdir := r.logDir(run)
	_ = os.MkdirAll(logdir, 0o700)
	add := func(name string, ok bool, note string) {
		rec.Checks[name] = note
		if !ok {
			rec.Problems = append(rec.Problems, name+": "+note)
		}
	}
	_, dirty, _ := g(wt, "status", "--porcelain", "--untracked-files=no")
	if dirty != "" {
		add("committed", false, "uncommitted tracked changes: commit them")
	}
	_, rec.Head, _ = g(wt, "rev-parse", "HEAD")
	g(wt, "fetch", "-q", "origin", base)
	rec.PRURL = r.findPR(run, t)
	var pr *PR
	if rec.PRURL == "" {
		add("pr", false, fmt.Sprintf("no open PR for %s: push, then `hivemill pr create --title '%s: ...' --body -`", run.Branch, run.Task))
	} else if pr, err = PRView(r.Tools, rec.PRURL); err != nil {
		add("pr", false, "cannot read the PR: "+err.Error())
	} else if pr.State == "MERGED" && !run.Eval && pr.HeadRefOid == rec.Head { // later local commits are not on main
		rec.merged = pr // no pr block: the work is on main
	} else if pr.State != "OPEN" {
		add("pr", false, "the PR is "+pr.State)
	} else if pr.HeadRefOid != rec.Head {
		add("pushed", false, fmt.Sprintf("PR head %.9s != local HEAD %.9s: push first", pr.HeadRefOid, rec.Head))
	}
	if rec.PRURL != "" {
		run.pr, run.prRead = pr, true
	}
	// fresh: HEAD holds origin/base, or a merge of it is clean
	if rc, _, _ := g(wt, "merge-base", "--is-ancestor", "origin/"+base, "HEAD"); rc == 0 {
		rec.Checks["fresh"] = "HEAD contains origin/" + base
	} else if rc, out, _ := g(wt, "merge-tree", "--write-tree", "--name-only", "origin/"+base, "HEAD"); rc == 1 {
		add("fresh", false, "merging origin/"+base+" conflicts ("+strings.Join(strings.Split(out, "\n")[1:], ", ")+"): merge it, resolve, push")
	} else {
		rec.Checks["fresh"] = "behind origin/" + base + "; a merge is clean"
	}
	// identity: every commit noreply
	_, logs, _ := g(wt, "log", "--format=%H%x09%ae%x09%ce", "origin/"+base+"..HEAD")
	if logs == "" {
		add("identity", false, "no commits beyond origin/"+base)
	}
	for _, ln := range strings.Split(logs, "\n") {
		f := strings.Split(ln, "\t")
		if len(f) == 3 && (!r.isNoreply(f[1]) || !r.isNoreply(f[2])) {
			add("identity", false, fmt.Sprintf("commit %.9s is not authored and committed as %s", f[0], or(r.Store.FactoryCfg("noreply_email"), "a noreply address")))
			break
		}
	}
	// tests and tier
	_, mb, _ := g(wt, "merge-base", "HEAD", "origin/"+base)
	rec.TestsBase, rec.TestsHead = r.testCount(at, wt, mb), r.testCount(at, wt, "HEAD")
	if pr != nil {
		dropped := rec.TestsBase >= 0 && rec.TestsHead >= 0 && rec.TestsHead < rec.TestsBase
		if probs := BodyProblems(pr.Body, dropped); len(probs) > 0 {
			add("body", false, bodyBlock(probs))
		} else {
			rec.Checks["body"] = "follows docs/pr-descriptions.md"
		}
	}
	// the tier rules and the public-text terms are read here: a clone-mode run is checked in the coordinator's mirror
	var mirrored error
	if run.cloned() {
		mirrored = r.syncMirror(run, rec.Head)
	}
	if rules, _, err := r.TierRules(t.Project); err == nil && mirrored == nil {
		tier, why, err := risktier.ClassifyRange(run.coordWT(), "origin/"+base, "HEAD", rules)
		if err == nil {
			rec.Tier, rec.TierWhy = tier, strings.Join(why, "; ")
		}
	}
	ok, note := false, ""
	if mirrored != nil {
		note = mirrored.Error()
	} else {
		ok, note = r.publicText(run.Repo, run.coordWT(), base, pr)
	}
	add("public-text", ok, note)
	none, modeErr := r.ciMode(t.Project)
	cmd, limit := r.projectGate(t.Project)
	if none {
		// a PR head runs pr_gate_cmd when the project sets one; main keeps gate_cmd (mainci.go)
		if prCmd, prLimit, err := r.readPRGate(t.Project); err != nil {
			modeErr = err
		} else if strings.TrimSpace(prCmd) != "" {
			cmd, limit = prCmd, prLimit
		}
	}
	if modeErr != nil {
		add("affected", false, modeErr.Error())
	} else if none && strings.TrimSpace(cmd) == "" {
		add("affected", false, "ci_gate none and the project has no gate_cmd: never merged untested")
	} else if none {
		// gate_cmd is the only CI here, so it runs for every tier, on a clean checkout of HEAD. The gate only queues it:
		// waiting here held the session's Stop hook until its 30-minute timeout whenever jobs were queued (2026-11-27,
		// most sessions idle with no gate decision). A result already in is used; otherwise the merge step waits for it,
		// never merges without a green result on this head, and a red one resumes the session (redCI).
		var note string
		var err error
		if !run.LocalCI.blocked(rec.Head) { // a head that timed out twice is not run again
			note, err = r.requestCIJob(run, rec.Head, cmd, limit, logdir, false)
		}
		switch {
		case err == nil && run.LocalCI.blocked(rec.Head): // nothing for the session to fix: the next pass asks the owner
			rec.Checks["affected"] = fmt.Sprintf("local CI blocked on %.12s: the owner is asked", rec.Head)
		case err == nil:
			add("affected", run.LocalCI != nil && run.LocalCI.Head == rec.Head && run.LocalCI.RC == 0, note)
		case errors.Is(err, errLocalCIRunning):
			rec.Checks["affected"] = fmt.Sprintf("local CI queued or running for %.12s: the merge step waits for its result", rec.Head)
		default:
			lost = lost || errors.Is(err, errLocalCIMachine)
			add("affected", false, err.Error())
		}
	} else if rec.Tier == "T0" {
		rec.Checks["affected"] = "n/a: docs only (T0)"
	} else if cmd != "" {
		ok, note = r.runProjectGateAt(at, run, wt, cmd, limit, logdir)
		add("affected", ok, note)
	} else {
		bin := ""
		if run.cloned() {
			bin = remoteBin(run.RemoteHome)
		}
		ok, note = r.affectedAt(at, run, bin, wt, base)
		add("affected", ok, note)
	}
	// required checks: run here on HEAD, every tier, with real exit codes; a head without a pass of each never passes
	// They share the Stop hook's time with the proof reruns after them: leave those a base-run budget and a margin.
	if checks, src, err := r.requiredChecksAt(at, run); err != nil {
		add("required", false, err.Error())
	} else if len(checks) > 0 {
		deadline := started.Add(gateHookTimeout - baseRunBudget - 5*time.Minute)
		rec.Required = r.runRequiredChecks(at, run, checks, rec.Head, logdir, deadline, dirty == "", priorRequired(run, logdir))
		if probs := requiredProblems(checks, rec.Required, rec.Head); len(probs) > 0 {
			add("required", false, strings.Join(probs, "; "))
		} else {
			rec.Checks["required"] = fmt.Sprintf("%d required checks (%s) passed on %.12s", len(checks), src, rec.Head)
		}
	}
	probs, findings, fhead := parseFindings(at.read(filepath.Join(wt, ".hivemill", "findings.json")))
	rec.Findings = findings
	for _, p := range probs {
		add("findings", false, p)
	}
	sameCode := len(probs) == 0 && (fhead == rec.Head || onlyBaseMerges(at, wt, base, fhead, rec.Head))
	if len(probs) == 0 && !sameCode {
		add("review", false, fmt.Sprintf("findings.json is for head %.9s, not HEAD %.9s: run /code-review on the current head and rewrite "+
			"the file with \"head\": the output of `git rev-parse HEAD`", fhead, rec.Head))
	}
	switch {
	case r.ReviewRan(run):
		rec.Checks["review"] = "/code-review ran in this round"
	case sameCode && r.reviewedBefore(run, fhead):
		// a round that changed only the PR body, or only merged main cleanly, has no new code to review
		rec.Checks["review"] = fmt.Sprintf("review carried from %.12s: no code change since", fhead)
	default:
		add("review", false, "no /code-review ran in this round: run /code-review, fix the findings, commit, then write .hivemill/findings.json")
	}
	b, err := at.read(filepath.Join(wt, ".hivemill", "evidence.json"))
	ev := parseEvidence(b, err, crit)
	for _, p := range ev {
		add("evidence", false, p)
	}
	if len(ev) == 0 {
		rec.Reruns = r.runProofsAtHead(at, run, crit, logdir, rec.Head)
		onto := mb
		if time.Since(started) > gateHookTimeout-baseRunBudget-2*time.Minute {
			onto = "" // too late for a base pass: the Stop hook must still get the block
		}
		defects := r.specDefects(at, run, crit, rec.Reruns, onto, logdir)
		rec.SpecDefects = defects
		var first []string // spec defects lead, so a cut failure reason still names them
		for _, x := range rec.Reruns {
			if x.OK == nil || *x.OK {
				continue
			}
			p := fmt.Sprintf("criterion %d (%s): the factory re-ran its proof and it failed: %s", x.ID, x.Kind, x.Note)
			if why := defects[x.ID]; why != "" {
				first = append(first, fmt.Sprintf("%s %s (%s)", specDefect, p, why))
			} else {
				rec.Problems = append(rec.Problems, p)
			}
		}
		rec.Problems = append(first, rec.Problems...)
	}
	if len(rec.Problems) == 0 {
		rec.WorktreeDigest, _ = at.treeDigest(wt)
	}
	if lost {
		rec.Undecided, rec.Problems = true, []string{"machine: ssh to " + run.Machine + " failed during the checks; the gate is not decided"}
	}
	b, _ = json.MarshalIndent(rec, "", " ")
	_ = os.WriteFile(filepath.Join(logdir, "gate.json"), b, 0o600)
	return rec
}

// isNoreply: the email is the configured noreply_email (any GitHub noreply address when none is configured).
func (r *Runner) isNoreply(email string) bool {
	want := strings.ToLower(strings.TrimSpace(r.Store.FactoryCfg("noreply_email")))
	if want == "" {
		return noreply(email)
	}
	return strings.ToLower(strings.TrimSpace(email)) == want
}

func noreply(email string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(email)), "@users.noreply.github.com")
}

// HookInput is what Claude Code sends a Stop or SessionStart hook on stdin.
type HookInput struct {
	SessionID            string `json:"session_id"`
	TranscriptPath       string `json:"transcript_path"`
	LastAssistantMessage string `json:"last_assistant_message"`
	StopHookActive       bool   `json:"stop_hook_active"`
}

func readHook(in io.Reader) HookInput {
	var h HookInput
	b, _ := io.ReadAll(in)
	_ = json.Unmarshal(b, &h)
	return h
}

func (r *Runner) runFor(agent string) *Run {
	runs, _ := r.Store.Runs()
	for i := range runs {
		if runs[i].Agent == agent {
			return &runs[i]
		}
		for _, j := range runs[i].Judges {
			if j == agent {
				return &runs[i]
			}
		}
	}
	return nil
}

func (r *Runner) noteSession(run *Run, sid, agent string) error {
	if sid == "" {
		return nil
	}
	role := "task"
	if strings.Contains(agent, "judge") {
		role = "judge"
	}
	session := Session{SID: sid, Task: run.Task, Role: role, Agent: agent, Started: nowISO()}
	if r.totalBudgetOn() {
		return r.recordBudgetSession(session)
	}
	_ = r.Store.AddSession(session)
	return nil
}

// answerGuardStop handles a stop on a worker-guard block: it keeps the session going with the remedy (the run's first
// block) or fails the run (onGuardBlock). false: the session did not stop on a block.
func (r *Runner) answerGuardStop(run *Run, h HookInput, out io.Writer) (bool, error) {
	block, identity := stoppedOnGuard(h)
	if block == "" {
		return false, nil
	}
	prompt := r.onGuardBlock(run, block, identity)
	if prompt == "" {
		return true, nil
	}
	if err := json.NewEncoder(out).Encode(map[string]string{"decision": "block", "reason": prompt}); err != nil {
		return true, err
	}
	r.recordGuardBlock(run, block, identity)
	r.recordPrompt(run, "task", "nudge", prompt)
	return true, nil
}

// gateHookTimeout is the timeout of the gate hook in assets/task.json.in: Claude Code ends the hook after it.
const gateHookTimeout = 1800 * time.Second

// noPRProblem starts the gate problem of a run whose PR the gate did not find.
const noPRProblem = "pr: no open PR for "

// onlyNoPR: the gate missed the PR and nothing else. A gate with any other failure is not rescued.
func onlyNoPR(problems []string) bool {
	return len(problems) == 1 && strings.HasPrefix(problems[0], noPRProblem)
}

// rescueOpenPR moves a run that is about to fail (why) to evaluation when its branch has an open PR: the gated state,
// so CI, the judge and the merge decide about the PR. It returns false, and the caller fails the run, for an eval run,
// with no open non-draft PR, when the worktree is not at the PR head (the judge reads the diff there), for a head the
// judge already rejected, with uncommitted tracked changes, and for a head that was rescued before or that the session
// was resumed to change (resumeAs). ran is the record of a gate that just ran: its proof re-runs of that head count.
func (r *Runner) rescueOpenPR(run *Run, why string, ran ...*GateRecord) bool {
	if run.Eval {
		return false
	}
	// a rescued head has no run of the project's required checks, so it could not reach the judge
	if checks, _, err := r.RequiredChecks(run); err != nil || len(checks) > 0 {
		return false
	}
	url := r.openPR(run)
	if url == "" {
		return false
	}
	pr, err := PRView(r.Tools, url)
	if err != nil || pr.State != "OPEN" || pr.IsDraft || pr.HeadRefOid == run.RescuedHead {
		return false
	}
	// a keep-draft task reaches evaluation only by a gate pass and a handoff
	if wait, err := r.needsHandoff(run, pr.HeadRefOid); wait || err != nil {
		return false
	}
	if v, _, err := r.Store.LaneVerdict(run.Task, pr.HeadRefOid); err != nil || v == "fail" {
		return false
	}
	if rc, head, _ := r.at(run).git(run.Worktree, "rev-parse", "HEAD"); rc != 0 || head != pr.HeadRefOid {
		return false
	}
	// a pushed first commit with more work still uncommitted is not a finished PR
	if rc, dirty, _ := r.at(run).git(run.Worktree, "status", "--porcelain", "--untracked-files=no"); rc != 0 || dirty != "" {
		return false
	}
	// a PR that admits a required check was not run is held for the planner, never taken to the judge
	if held := r.notRunWhy(run, nil, pr, ""); held != "" {
		r.gateHold(run, held)
		return true
	}
	tier := run.Tier
	if !run.cloned() || r.syncMirror(run, pr.HeadRefOid) == nil {
		tier = or(r.tierOf(run.Project, run.coordWT(), run.Base, pr.HeadRefOid), tier)
	}
	run.State, run.PRURL, run.Head, run.RescuedHead, run.Gated = Gated, url, pr.HeadRefOid, pr.HeadRefOid, nowISO()
	// the judge packet prints Checks (cut at 200 characters), so it must say there that nothing was verified
	checks := map[string]string{
		"gate":     "FAIL no pass on this head: only the proof re-runs below, no test count or review was verified; judge the PR on its diff",
		"gate-why": "the runner took the open PR to evaluation instead of failing the run: " + why,
	}
	run.Tier, run.Proven, run.Manual = tier, 0, 0
	run.LastGate = &GateRecord{PRURL: url, Head: pr.HeadRefOid, Tier: tier, Checks: checks,
		Problems: []string{"gate: " + checks["gate"]}}
	if t, err := r.Store.Task(run.Task); err == nil {
		// without a record of each proof on this head (the clone is clean at it) the PR could never merge
		run.LastGate.TaskDigest = taskDigest(t)
		if len(ran) > 0 && ran[0].Head == pr.HeadRefOid && ran[0].TaskDigest == run.LastGate.TaskDigest && ran[0].Reruns != nil {
			run.LastGate.Reruns = ran[0].Reruns // the Stop hook has no time to run them twice

		}
	}
	for _, x := range run.LastGate.Reruns {
		if x.OK != nil && *x.OK {
			run.Proven++
		}
		if x.Kind == "manual" {
			run.Manual++
		}
	}
	run.IdleSince, run.HookStarted = "", ""
	_ = r.Store.TaskPR(run.Task, url, tier)
	_ = r.Store.TaskStatus(run.Task, "in_review", "")
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-rescue", truncate(url+": "+why, 900))
	_ = r.Log.Emit("run.rescued", run, Event{Data: map[string]any{"pr": url, "head": pr.HeadRefOid, "why": truncate(why, 900)}})
	return true
}

// GateHook is the Stop hook of a task session. It allows the stop when the gate passes and blocks with the problems
// otherwise, at most gate_max_blocks times per round; then it allows the stop and marks the task FAIL for the owner.
// At gate_hold_blocks repeated blocks (below gate_max_blocks) it allows the stop and holds the run for the boss instead.
func (r *Runner) GateHook(in io.Reader, out io.Writer) error {
	h := readHook(in)
	found := r.runFor(r.Env.Actor)
	if found == nil || found.Agent != r.Env.Actor {
		return nil
	}
	l := r.lock(found.Task, true)
	if l != nil {
		defer l.Close()
	}
	run, err := r.Store.Run(found.Task)
	if err != nil || run == nil || run.State != Working {
		return err
	}
	if err := r.noteSession(run, h.SessionID, r.Env.Actor); err != nil {
		r.fail(run, err.Error())
		return nil
	}
	if r.stopTotalBudget(run) {
		return nil
	}
	// Saved before the checks, so a hook that is killed leaves its start behind: idleWatch reads it.
	run.HookStarted, run.IdleSince = nowISO(), ""
	_ = r.Store.PutRun(run)
	defer func() {
		run.HookStarted = ""
		_ = r.Store.PutRun(run)
	}()
	if r.failBlocked(run) {
		return nil
	}
	run.SpecDefect, run.SpecDefectHead = "", "" // deferred or newer gates cannot inherit an old classification
	// No PR yet: the session is mid-work (often waiting for a background /code-review that wakes it again). Let it
	// stop without a block; the runner's idle watch nudges a session that stays idle with no PR.
	if t, err := r.Store.Task(run.Task); err == nil && t.PRURL == "" && r.findPR(run, t) == "" {
		if blocked, err := r.answerGuardStop(run, h, out); blocked {
			return err
		}
		_ = r.Log.Emit("gate.deferred", run, Event{Session: h.SessionID, Role: "task", Data: map[string]any{"why": "no PR yet"}})
		return nil
	}
	// A PR exists (a takeover of an older branch, or a later round) but no findings are written yet: the session is
	// still mid-work (a background /code-review writes its run record when it starts, so that record alone does not
	// mean the review is done). The stop is not a gate attempt; the idle watch nudges and then fails a session that
	// stays idle like this.
	if run.Eval && run.EvalMode == EvalReview {
		if _, findings, _ := parseFindings(r.at(run).read(filepath.Join(run.Worktree, ".hivemill", "findings.json"))); findings != nil {
			run.LastGate = &GateRecord{Findings: findings}
			run.FindingsTotal = len(findings)
			r.evalFinish(run, Evaluated, fmt.Sprintf("review: %d findings", len(findings)))
		}
		return nil
	}
	if r.mergedNoRound(run) { // merged outside the runner: done, whatever the session wrote
		return nil
	}
	if _, err := r.at(run).read(filepath.Join(run.Worktree, ".hivemill", "findings.json")); err != nil {
		if blocked, err := r.answerGuardStop(run, h, out); blocked {
			return err
		}
		why := "no findings.json yet"
		if run.RejectedHead != "" && !r.stoppedBusy(run) {
			rec, undecided := r.bodyOnlyGate(run)
			if undecided {
				why = "PR-text-only fix undecided: a read failed"
			}
			if rec != nil {
				switch {
				case r.holdNotRun(run, rec, h.SessionID, LastAssistantText(h)):
				case len(rec.Problems) == 0:
					r.rejudge(run, rec, h.SessionID)
				default:
					return r.blockGate(run, rec, h.SessionID, out)
				}
				return nil
			}
		}
		_ = r.Log.Emit("gate.deferred", run, Event{Session: h.SessionID, Role: "task", Data: map[string]any{"why": why}})
		return nil
	}
	rec := r.Gate(run)
	if rec.merged != nil { // merged while the gate ran: the PR found there may be one the run did not record
		run.PRURL = rec.PRURL
	}
	if rec.Undecided && rec.merged == nil { // neither a pass nor an attempt: the idle watch brings the session back to stop again
		_ = r.Log.Emit("gate.deferred", run, Event{Session: h.SessionID, Role: "task", Data: map[string]any{"why": rec.Problems[0]}})
		return nil
	}
	if rec.merged != nil { // merged outside the runner: record the task done, as a runner merge does
		run.Unattended = false
		_ = r.Log.Emit("run.reconciled", run, Event{Data: map[string]any{"repaired": []string{"PR merged outside the runner"}}})
		r.finish(run, rec.merged)
		return nil
	}
	// A PR body or summary that admits a required check was not run fails the gate whatever else it found: the run is
	// held for the planner with the admitted text, never judged, nudged again or failed (notrun.go).
	if r.holdNotRun(run, rec, h.SessionID, LastAssistantText(h)) {
		return nil
	}
	if len(rec.Problems) == 0 {
		run.State, run.Head, run.PRURL, run.Tier, run.Gated, run.LastGate = Gated, rec.Head, rec.PRURL, rec.Tier, nowISO(), rec
		run.LastBlock = "" // a later failure is not about an earlier block
		fixed := 0
		for _, f := range rec.Findings {
			if strings.HasPrefix(strings.ToLower(f.Resolution), "fixed") {
				fixed++
			}
		}
		run.FindingsTotal += len(rec.Findings)
		run.FindingsFixed += fixed
		run.Proven, run.Manual = 0, 0
		for _, x := range rec.Reruns {
			if x.OK != nil && *x.OK {
				run.Proven++
			}
			if x.Kind == "manual" {
				run.Manual++
			}
		}
		_ = r.Store.TaskPR(run.Task, rec.PRURL, rec.Tier)
		_ = r.Store.TaskStatus(run.Task, "in_review", "")
		_ = r.Store.Event(r.actor(), "task", run.Task, "run-gate-pass", map[string]any{"head": rec.Head, "round": run.Round})
		_ = r.Log.Emit("review.findings", run, Event{Session: h.SessionID, Role: "review", Data: map[string]any{"count": len(rec.Findings),
			"fixed": fixed, "findings": rec.Findings}})
		_ = r.Log.Emit("gate.passed", run, Event{Session: h.SessionID, Role: "task", Data: map[string]any{"head": rec.Head,
			"round": run.Round, "reruns": rec.Reruns, "tier": rec.Tier}})
		// on a read error the run stays Gated: gated() asks again before CI and the judge, and parks only a real wait
		if wait, err := r.needsHandoff(run, rec.Head); err != nil {
			r.printf("%s: cannot check the handoff: %v\n", run.Task, err)
		} else if wait {
			r.parkHandoff(run, rec.Head) // never Gated: only `run handoff` starts CI and the judge
		}
		return nil
	}
	return r.blockGate(run, rec, h.SessionID, out)
}

// blockGate counts a gate with problems against the caps and, below them, keeps the session going with the problems.
func (r *Runner) blockGate(run *Run, rec *GateRecord, sid string, out io.Writer) error {
	// A block counts toward the cap only when it repeats the last block's problems: a session that fixes one problem and
	// stops again (T-1858 fixed three PR-body problems in 35 s) is making progress. BlockStops bounds a loop anyway.
	probs := strings.Join(rec.Problems, "\n")
	run.BlockStops++
	if probs == run.LastBlock || run.BlockStops > 3*cfgInt(r.Store, "gate_max_blocks") || run.GateBlocks == 0 {
		run.GateBlocks++
	}
	run.LastBlock, run.BlockHead = probs, rec.Head
	for _, x := range rec.Reruns {
		if why := rec.SpecDefects[x.ID]; why != "" {
			run.SpecDefect = fmt.Sprintf("%s criterion %d: %s", specDefect, x.ID, why)
			run.SpecDefectHead = rec.Head
			break
		}
	}
	run.GateBlocksTotal++
	for _, x := range rec.Reruns {
		if x.OK != nil && !*x.OK {
			run.RerunFailures++
		}
	}
	limit := cfgInt(r.Store, "gate_max_blocks")
	_ = r.Log.Emit("gate.blocked", run, Event{Session: sid, Role: "task", Data: map[string]any{"blocks": run.GateBlocks,
		"problems": rec.Problems}})
	if r.gateCapped(run, rec.Problems, limit, rec) {
		return nil
	}
	if hold := r.gateHoldAt(run, limit); hold > 0 {
		limit = hold // the session is held there, so that is the count it is told
	}
	reason := fmt.Sprintf("Factory gate (%d/%d): fix these, then stop again:\n- %s", run.GateBlocks, limit, strings.Join(rec.Problems, "\n- "))
	return json.NewEncoder(out).Encode(map[string]string{"decision": "block", "reason": reason + r.writeStatus(run, rec.PRURL, rec.Problems)})
}

// gateCapped ends the round of a run whose gate blocked often enough and reports whether it did. At gate_max_blocks the
// run fails; at gate_hold_blocks, when that is below gate_max_blocks, it is held for the boss instead of nudged again.
// An eval run is never asked about and a proof that cannot pass is the planner's to re-file: both are nudged up to
// gate_max_blocks as before. A block whose only problem is the missing PR first tries to rescue an open PR.
func (r *Runner) gateCapped(run *Run, problems []string, limit int, ran ...*GateRecord) bool {
	end := r.fail
	if run.GateBlocks < limit {
		if hold := r.gateHoldAt(run, limit); hold <= 0 || run.GateBlocks < hold {
			return false
		}
		end = r.gateHold
	}
	why := fmt.Sprintf("gate blocked %d times in round %d: %s", run.GateBlocks, run.Round, truncate(strings.Join(problems, "; "), 600))
	if !onlyNoPR(problems) || !r.rescueOpenPR(run, why, ran...) {
		end(run, why)
	}
	return true
}

// gateHoldAt is the block count at which the run is held, or 0 when it is not held but fails at limit.
func (r *Runner) gateHoldAt(run *Run, limit int) int {
	hold := cfgInt(r.Store, "gate_hold_blocks")
	if hold <= 0 || hold >= limit || run.Eval || run.SpecDefect != "" {
		return 0
	}
	return hold
}

// gateHold holds a run at gate_hold_blocks for the boss. The hook runs inside the task session that hold would close,
// so the held state is saved before the sessions are ended and closed.
func (r *Runner) gateHold(run *Run, why string) { r.gateHoldKeep(run, why, false) }

// gateHoldKeep is gateHold that keeps run.JudgeHead when keepJudge: the held head still has its judge MERGE.
func (r *Runner) gateHoldKeep(run *Run, why string, keepJudge bool) {
	// checkHeld follows the PR: the branch's open one. A stored PR of an earlier round or attempt may be merged or
	// closed, and checkHeld would finish or fail the run on it, so it is dropped even when the list cannot be read.
	rc, out, _ := r.listOpenPR(run.Repo, run.Branch)
	run.PRURL = ""
	if rc == 0 {
		run.PRURL = strings.TrimSpace(out)
		_ = r.Store.TaskPR(run.Task, run.PRURL, run.Tier) // "" too: the gate defers a stop while the task has no PR
	}
	// No head of this round passed the gate: an earlier judged head is not the boss's to approve (the console then says
	// to merge or close the PR by hand), and a new round judges its own head.
	if !keepJudge {
		run.JudgeHead = ""
	}
	agent, judges := run.Agent, run.Judges
	run.Agent, run.Judges = "", nil // hold closes no session here: closeSessions does, and logs it
	r.hold(run, why)
	run.Agent, run.Judges, run.HookStarted = agent, judges, ""
	if err := r.Store.PutRun(run); err != nil { // never close the session before its held state is durable
		r.printf("%s: cannot save the gate hold: %v\n", run.Task, err)
		return
	}
	if s, err := r.sq(); err == nil {
		r.gateHeldAsk(s, run, why, keepJudge)
	}
	// the boss settles a gate hold: the owner reads it in the digest, and is alerted only for a hold of the owner list
	r.bossLog("hivemill-gate-hold", run, fmt.Sprintf("%s is held for the boss: %s. PR %s", run.Task, why, or(run.PRURL, "-")))
	r.endSessions(run)
	r.closeSessions(run)
}

// gateHeldAsk files the boss question of a gate hold. No head passed the gate, so there is nothing to approve: the
// question asks for a merge or close by hand, or for what to change.
func (r *Runner) gateHeldAsk(s *SQLite, x *Run, why string, keptJudge ...bool) {
	if err := s.retireOldHoldQuestion(heldRef(x), x.Dispatched); err != nil {
		r.printf("%s: cannot retire old hold question: %v\n", x.Task, err)
		return
	}
	pr := "PR " + x.PRURL + ". Merge it by hand, close it, or answer with what to change"
	if x.PRURL == "" {
		pr = "It has no open PR. Answer with what to change"
	}
	tail := "No head of this round passed the gate, so there is no judged head to approve."
	if len(keptJudge) > 0 && keptJudge[0] {
		tail = "The judge's MERGE verdict of the run's head stands; the hold is about the worker's report."
	}
	q := fmt.Sprintf("%s is held for the boss: %s. %s. %s", x.Task, why, pr, tail)
	id, created, err := s.AddAsk(Ask{Ref: heldRef(x), Project: x.Project, Goal: x.Goal, Task: x.Task, Question: q, AskedBy: "runner", To: AskToBoss})
	switch {
	case err != nil:
		r.printf("%s: cannot file the gate hold question: %v\n", x.Task, err)
	case created:
		_ = r.Log.Emit("ask.added", nil, Event{Project: x.Project, Data: map[string]any{"id": id, "by": "runner", "task": x.Task}})
	default: // a runner pass may have filed the usual held question, which offers an approval, since the run was saved
		if _, err := s.db.Exec(`UPDATE hm_asks SET question=? WHERE id=? AND status='open' AND asked_by='runner'`, q, id); err != nil {
			r.printf("%s: cannot reword the held question: %v\n", x.Task, err)
		}
	}
}

// SessionHook records a new session id (/clear, resume) so every session's spend maps to its task.
func (r *Runner) SessionHook(in io.Reader) error {
	h := readHook(in)
	if r.Env.Actor == PlannerName && h.SessionID != "" {
		return r.notePlannerSession(h.SessionID)
	}
	if r.Env.Actor == BossName && h.SessionID != "" && r.Store.AgentRole(BossName) == BossName {
		return r.noteBossSession(h.SessionID)
	}
	run := r.runFor(r.Env.Actor)
	if run == nil || h.SessionID == "" {
		return nil
	}
	if err := r.noteSession(run, h.SessionID, r.Env.Actor); err != nil {
		return err
	}
	return r.Store.AgentSession(r.Env.Actor, h.SessionID)
}
