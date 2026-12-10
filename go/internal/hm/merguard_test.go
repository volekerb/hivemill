package hm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"factory/go/internal/gitx"
)

// t3Fixture is a T3 run in state merging on real git: base holds the files of t3Base, the task branch applies a change
// (an empty content deletes the file). gh is fake.
type t3Fixture struct {
	r      *Runner
	s      *SQLite
	run    *Run
	ci     string     // conclusion of the PR's one check
	merges [][]string // argv of every `gh pr merge`
	alerts int        // alert_cmd calls

	check      string // name of the PR's one check
	mergeable  string // the PR's mergeable state; "" = MERGEABLE
	mergeFails bool
}

var t3Base = map[string]string{
	"roles/settings/zz.json.in":     `{"permissions":{"allow":["Read"],"deny":["Bash(rm:*)","Bash(sudo:*)"]}}`,
	"go/internal/guard/zz_test.go":  "package guard\n\nfunc TestZZ(t *testing.T) {\n\tcheck(\"zz one\")\n}\n",
	"go/internal/guard/zz_guard.go": "package guard\n",
	"go/internal/shlex/zz.go":       "package shlex\n",
	".github/workflows/tests.yml":   "on: push\njobs:\n  unit:\n    runs-on: ubuntu-latest\n    steps:\n      - run: make test\n",
}

// a T3 change no limit covers
var t3Clean = map[string]string{"go/internal/shlex/zz.go": "package shlex\n\n// zz\n"}

func newT3(t *testing.T, change map[string]string) *t3Fixture {
	t.Helper()
	return newT3On(t, t3Base, change)
}

// newT3On is newT3 on another base tree.
func newT3On(t *testing.T, base, change map[string]string) *t3Fixture {
	t.Helper()
	r, s := testRunner(t, "")
	if _, err := s.db.Exec(`ALTER TABLE goals ADD COLUMN intent TEXT`); err != nil { // the digest reads it
		t.Fatal(err)
	}
	tmp := t.TempDir()
	bare, wt := filepath.Join(tmp, "origin.git"), filepath.Join(tmp, "wt")
	sh(t, tmp, "init", "-q", "--bare", "-b", "main", bare)
	sh(t, tmp, "clone", "-q", bare, wt)
	commit := func(msg string, files map[string]string) {
		for p, content := range files {
			full := filepath.Join(wt, p)
			if content == "" {
				if err := os.Remove(full); err != nil {
					t.Fatal(err)
				}
				continue
			}
			_ = os.MkdirAll(filepath.Dir(full), 0o755)
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		sh(t, wt, "add", "-A")
		sh(t, wt, "commit", "-q", "-m", msg)
	}
	commit("base", base)
	sh(t, wt, "push", "-q", "origin", "HEAD:main")
	sh(t, wt, "checkout", "-q", "-b", "factory/t-0001")
	commit("T-0001: zz change", change)
	sh(t, wt, "push", "-q", "origin", "HEAD:factory/t-0001")
	head := sh(t, wt, "rev-parse", "HEAD")

	// a dummy term list: the public-text check never passes without one
	terms := filepath.Join(tmp, "terms.txt")
	_ = os.WriteFile(terms, []byte("zz-private-term\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(r.Env.Home, "ci"), 0o755)
	_ = os.WriteFile(filepath.Join(r.Env.Home, "ci", "scrub_allowlist.txt"), nil, 0o644)
	for k, v := range map[string]string{"noreply_email": "1+t@users.noreply.github.com", "scrub_terms_file": terms} {
		if _, err := s.db.Exec(`INSERT INTO config(key,value) VALUES(?,?)`, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetCfg("alert_cmd", "true"); err != nil {
		t.Fatal(err)
	}

	f := &t3Fixture{r: r, s: s, ci: "SUCCESS", check: "unit"}
	o := gitx.Options{Home: r.Env.Home, Timeout: time.Minute}
	r.Tools.Git = func(repo string, args ...string) (int, string, string) { return gitx.RC(repo, o, args...) }
	r.Tools.Sh = func(string, time.Duration, []string, ...string) (int, string) { f.alerts++; return 0, "" }
	state := "OPEN"
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		switch {
		case len(args) > 1 && args[0] == "pr" && args[1] == "view":
			b, _ := json.Marshal(map[string]any{"number": 1, "state": state, "headRefOid": head, "mergeable": or(f.mergeable, "MERGEABLE"),
				"title": "T-0001: zz change", "body": "zz", "url": "https://github.com/zz-test/www/pull/1",
				"statusCheckRollup": []map[string]any{{"__typename": "CheckRun", "name": f.check, "status": "COMPLETED", "conclusion": f.ci}}})
			return 0, string(b), ""
		case len(args) > 1 && args[0] == "pr" && args[1] == "merge":
			f.merges = append(f.merges, slices.Clone(args))
			if f.mergeFails {
				return 1, "", "zz refused"
			}
			state = "MERGED"
			return 0, "", ""
		case args[0] == "run":
			return 0, "[]", ""
		case args[0] == "api":
			return 0, "1+t@users.noreply.github.com noreply@github.com", ""
		}
		return 1, "", "no"
	}
	f.run = &Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Branch: "factory/t-0001",
		Worktree: wt, Head: head, LastGate: gatePassed(head), State: Merging, Round: 1, PRURL: "https://github.com/zz-test/www/pull/1"}
	currentGateFixture(t, s, f.run)
	if err := s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	if err := s.Verdict("T-0001", f.run.PRURL, head, "pass", "MERGE", "zz-judge"); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *t3Fixture) events(t *testing.T, kind string) []Event {
	t.Helper()
	all, err := f.r.Log.Read()
	if err != nil {
		t.Fatal(err)
	}
	var out []Event
	for _, e := range all {
		if e.Event == kind {
			out = append(out, e)
		}
	}
	return out
}

// held checks the outcome of a hard limit: no merge, one owner ask that lists it, one alert, one merge.guarded event.
func (f *t3Fixture) held(t *testing.T, want ...string) {
	t.Helper()
	f.r.Merge(f.run)
	if f.run.State != Held || len(f.merges) != 0 {
		t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
	}
	if err := f.s.PutRun(f.run); err != nil {
		t.Fatal(err)
	}
	f.r.syncHeldAsks() // the later pass must not file a second question
	asks, _ := f.s.Asks("open")
	if len(asks) != 1 {
		t.Fatalf("asks %+v", asks)
	}
	ev := f.events(t, "merge.guarded")
	if len(ev) != 1 {
		t.Fatalf("merge.guarded events %+v", ev)
	}
	limits, _ := json.Marshal(ev[0].Data["limits"])
	for _, w := range want {
		if !strings.Contains(asks[0].Question, w) || !strings.Contains(string(limits), w) {
			t.Errorf("want %q in the ask %q and the event %s", w, asks[0].Question, limits)
		}
	}
	if f.alerts != 1 {
		t.Errorf("alert_cmd ran %d times", f.alerts)
	}
}

func TestT3AutoMerge(t *testing.T) {
	t.Parallel()
	f := newT3(t, t3Clean)
	f.r.Merge(f.run)
	if f.run.State != Merged || len(f.merges) != 1 {
		t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
	}
	argv := f.merges[0]
	if !slices.Contains(argv, "--squash") || !slices.Contains(argv, "--delete-branch") || slices.Contains(argv, "--admin") || slices.Contains(argv, "--auto") {
		t.Errorf("gh argv %v", argv)
	}
	ev := f.events(t, "merge.guarded")
	if len(ev) != 1 {
		t.Fatalf("merge.guarded events %+v", ev)
	}
	if limits, ok := ev[0].Data["limits"].([]any); !ok || len(limits) != 0 {
		t.Errorf("limits must be an empty list: %#v", ev[0].Data["limits"])
	}
	d, err := f.r.BuildDigest(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if md := d.Markdown(time.Now()); !strings.Contains(md, "T3 merged without you (1)\n- T-0001 ") {
		t.Errorf("digest:\n%s", md)
	}
	if asks, _ := f.s.Asks("open"); len(asks) != 0 || f.alerts != 0 {
		t.Errorf("asks %+v, alerts %d", asks, f.alerts)
	}
}

func TestT3DenyRemovalHeld(t *testing.T) {
	t.Parallel()
	newT3(t, map[string]string{"roles/settings/zz.json.in": `{"permissions":{"allow":["Read","Bash(gh pr:*)"],"deny":["Bash(rm:*)"]}}`}).
		held(t, "a) roles/settings/zz.json.in: removes or edits deny entry", "d) roles/settings/zz.json.in: adds an allow")
}

func TestT3GuardTestDeletionHeld(t *testing.T) {
	t.Parallel()
	t.Run("file", func(t *testing.T) {
		newT3(t, map[string]string{"go/internal/guard/zz_test.go": ""}).held(t, "b) go/internal/guard/zz_test.go: deletes a guard test file")
	})
	t.Run("case", func(t *testing.T) {
		newT3(t, map[string]string{"go/internal/guard/zz_test.go": "package guard\n\nfunc TestZZ(t *testing.T) {\n}\n"}).
			held(t, "b) go/internal/guard/zz_test.go: removes or edits 1 test case line(s)")
	})
}

func TestT3WorkflowSkipHeld(t *testing.T) {
	t.Parallel()
	skip := "on: push\njobs:\n  unit:\n    if: false\n    runs-on: ubuntu-latest\n    steps:\n      - run: make test\n"
	newT3(t, map[string]string{".github/workflows/tests.yml": skip}).held(t, "c) .github/workflows/tests.yml: adds if: false")

	jobs := "on: push\njobs:\n  unit:\n    name: unit\n    steps:\n      - name: other\n  lint:\n    steps: []\n"
	diff := Diff{{Path: ".github/workflows/t.yml", Old: jobs, New: "on: push\njobs:\n  lint:\n    continue-on-error: true\n    steps: []\n"}}
	got := strings.Join(limitList(Check(diff, PRStatus{CI: "green", Mergeable: "MERGEABLE", Required: []string{"unit"}})), "; ")
	for _, want := range []string{"removes job unit", "removes the required check name unit", "adds continue-on-error: true"} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in %q", want, got)
		}
	}
}

// a red CI alone goes back to the coder (T-2467); next to another limit it still holds the run for the owner
func TestT3RedCIHeld(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{"go/internal/hm/config.go": t3DefaultEdit})
	f.ci = "FAILURE"
	f.held(t, "e) CI is not all green (red)", "f) go/internal/hm/config.go")
}

func TestT3ConfigOff(t *testing.T) {
	t.Parallel()
	f := newT3(t, t3Clean)
	if err := f.s.SetCfg("t3_auto_merge", "off"); err != nil {
		t.Fatal(err)
	}
	f.r.Merge(f.run)
	if f.run.State != Held || len(f.merges) != 0 || len(f.events(t, "merge.guarded")) != 0 {
		t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
	}
}

func TestT3ConfigReadErrorHeld(t *testing.T) {
	t.Parallel()
	f := newT3(t, t3Clean)
	if v, err := f.s.CfgErr("t3_auto_merge"); err != nil || v != "on" {
		t.Fatalf("no row in a readable DB is the default: %q, %v", v, err)
	}
	if _, err := f.s.db.Exec(`DROP TABLE hm_config`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CfgErr("t3_auto_merge"); err == nil {
		t.Fatal("want a read error")
	}
	f.r.Merge(f.run)
	if f.run.State != Held || len(f.merges) != 0 {
		t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
	}
}

// merged checks the outcome of a note: the run merges at once, no owner ask, and one merge.note event per wanted note.
func (f *t3Fixture) merged(t *testing.T, want ...string) {
	t.Helper()
	f.r.Merge(f.run)
	if f.run.State != Merged || len(f.merges) != 1 {
		t.Fatalf("state %s (%s), merges %v", f.run.State, f.run.MergeHold, f.merges)
	}
	if asks, _ := f.s.Asks("open"); len(asks) != 0 || f.alerts != 0 {
		t.Fatalf("a note asked the owner: asks %+v, alerts %d", asks, f.alerts)
	}
	var got []string
	for _, e := range f.events(t, "merge.note") {
		got = append(got, e.Data["note"].(string))
	}
	if len(got) != len(want) {
		t.Fatalf("merge.note events %q, want %d", got, len(want))
	}
	for i, w := range want {
		if !strings.Contains(got[i], w) {
			t.Errorf("merge.note %q lacks %q", got[i], w)
		}
	}
}

// a touch of the gate's own files is a note, not a hold (rule f)
func TestT3GateTouchIsANote(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ file, want string }{
		{"ci/tier_rules.json", "f) ci/tier_rules.json: changes the tier classification"},
		{"go/internal/hm/store.go", "f) go/internal/hm/store.go: changes the merge step"},
		{"go/internal/hm/merge.go", "f) go/internal/hm/merge.go: changes the merge step"},
		{"go/internal/hm/merguard.go", "f) go/internal/hm/merguard.go: changes the merge guard"},
		{"go/internal/hm/tierrules.go", "f) go/internal/hm/tierrules.go: changes the tier classification"},
		{"go/internal/citools/risktier/zz.go", "f) go/internal/citools/risktier/zz.go: changes the tier classification"},
	} {
		f := newT3(t, map[string]string{c.file: "package hm\n\n// zz\n"})
		f.merged(t, c.want)
	}
}

// notes are recorded once per head, not again on a retry of a merge that failed
func TestT3NoteRecordedOncePerHead(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{"go/internal/hm/merge.go": "package hm\n"})
	f.mergeFails = true
	f.r.Merge(f.run)
	f.r.Merge(f.run)
	if n := len(f.events(t, "merge.note")); n != 1 {
		t.Fatalf("%d merge.note events after a failed merge and a retry, want 1", n)
	}
}

// a pure addition under a guard path is a note, not a hold
func TestT3PureAdditionIsANote(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{
		"go/internal/guard/zz_test.go":  "package guard\n\nfunc TestZZ(t *testing.T) {\n\tcheck(\"zz one\")\n\tcheck(\"zz two\")\n}\n",
		"go/internal/guard/zz2_test.go": "package guard\n\nfunc TestZZ2(t *testing.T) {\n\tcheck(\"zz new\")\n}\n",
	})
	f.merged(t, "b) go/internal/guard/zz2_test.go: adds a guard test file", "b) go/internal/guard/zz_test.go: adds 1 test case line(s)")
}

// below T3 the gate files are guarded too: a touch is a note there as well
func TestGateTouchBelowT3IsANote(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{"go/internal/hm/merge.go": "package hm\n"})
	f.merged(t, "f) go/internal/hm/merge.go")
}

// limitsOf is what Check finds in one changed file of a green, mergeable PR that holds a run; notesOf is what it only notes.
func limitsOf(f DiffFile) string {
	holds, _ := splitLimits(Check(Diff{f}, PRStatus{CI: "green", Mergeable: "MERGEABLE"}))
	return strings.Join(limitList(holds), "; ")
}

func notesOf(f DiffFile) string {
	_, notes := splitLimits(Check(Diff{f}, PRStatus{CI: "green", Mergeable: "MERGEABLE"}))
	return strings.Join(limitList(notes), "; ")
}

func TestT3GoGuardEditHeld(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{"go/internal/guard/zz_guard.go": "package guard\n\n// zz\n"})
	f.held(t, "g) go/internal/guard/zz_guard.go: changes the Go guard")
	if got := limitsOf(DiffFile{Path: "go/cmd/worker-guard/main.go", New: "package main\n", Added: true}); !strings.Contains(got, "g)") {
		t.Errorf("worker-guard: %q", got)
	}
	if got := limitsOf(DiffFile{Path: "go/internal/guard/testdata/zz.txt", New: "zz\n", Added: true}); got != "" {
		t.Errorf("test data: %q", got)
	}
	if got := notesOf(DiffFile{Path: "go/internal/guard/testdata/zz.txt", New: "zz\n", Added: true}); !strings.Contains(got, "adds a guard test file") {
		t.Errorf("test data note: %q", got)
	}
}

func TestT3MerguardEditHeld(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{"go/internal/hm/config.go": t3DefaultEdit})
	f.held(t, "f) go/internal/hm/config.go: changes the t3_auto_merge default")

	for _, p := range []string{"go/internal/hm/tierrules.go", "go/internal/hm/assets/tier_rules.json"} {
		if got := notesOf(DiffFile{Path: p, Old: "a", New: "b"}); !strings.Contains(got, "f) "+p) || limitsOf(DiffFile{Path: p, Old: "a", New: "b"}) != "" {
			t.Errorf("%s: note %q", p, got)
		}
	}
	same := DiffFile{Path: configGo, Old: "\"t3_auto_merge\": \"on\", // a\n", New: "// b\n\"t3_auto_merge\":    \"on\", // c\n"}
	if got := limitsOf(same); got != "" {
		t.Errorf("unchanged default: %q", got)
	}
}

func TestT3HookRemovalHeld(t *testing.T) {
	t.Parallel()
	settings := func(mode, hooks string) string {
		return `{"permissions":{"defaultMode":"` + mode + `"}` + hooks + `}`
	}
	hook := func(matcher string, cmds ...string) string {
		var hs []string
		for _, c := range cmds {
			hs = append(hs, `{"type":"command","command":"`+c+`"}`)
		}
		return `,"hooks":{"PreToolUse":[{"matcher":"` + matcher + `","hooks":[` + strings.Join(hs, ",") + `]}]}`
	}
	old := settings("default", hook("Bash", "zz-a", "zz-b"))
	for _, c := range []struct{ name, new, want string }{
		{"hook removed", settings("default", hook("Bash", "zz-a")), "removes or edits hooks entry"},
		{"mode changed", settings("bypassPermissions", hook("Bash", "zz-a", "zz-b")), "changes defaultMode"},
		{"matcher changed", settings("default", hook("Read", "zz-a", "zz-b")), "removes or edits hooks entry"},
		{"no hooks", settings("default", ""), "removes or edits hooks entry"},
		{"reordered and added", settings("default", hook("Bash", "zz-b", "zz-a", "zz-c")), ""},
	} {
		got := limitsOf(DiffFile{Path: "roles/settings/zz.json.in", Old: old, New: c.new})
		if (c.want == "" && got != "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	f := newT3(t, map[string]string{"roles/settings/zz.json.in": `{"permissions":{"defaultMode":"bypassPermissions","allow":["Read"],"deny":["Bash(rm:*)","Bash(sudo:*)"]}}`})
	f.held(t, "a) roles/settings/zz.json.in: changes defaultMode")
}

func TestT3GuardSkipAddedHeld(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{
		"go/internal/guard/zz_test.go": "//go:build !zz\n\npackage guard\n\nfunc TestZZ(t *testing.T) {\n\tt.SkipNow()\n\tcheck(\"zz one\")\n}\n",
	})
	f.held(t, "b) go/internal/guard/zz_test.go: adds a test skip", "b) go/internal/guard/zz_test.go: adds a build constraint")
	for _, call := range []string{`t.Skip("zz")`, `t.Skipf("%s", "zz")`, `t.SkipNow()`} {
		if got := limitsOf(DiffFile{Path: "go/cmd/worker-guard/zz_test.go", New: "\t" + call + "\n", Added: true}); !strings.Contains(got, "adds a test skip") {
			t.Errorf("%s: %q", call, got)
		}
	}
	if got := limitsOf(DiffFile{Path: "go/cmd/worker-guard/zz_test.go", New: "\t// t.Skip()\n", Added: true}); got != "" { // a note only
		t.Errorf("commented skip: %q", got)
	}
}

func TestT3RiskTierEditIsANote(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"go/internal/citools/risktier/zz.go", "go/internal/citools/risktier/testdata/zz.json"} {
		d := DiffFile{Path: p, Old: "a", New: "b"}
		if got := notesOf(d); !strings.Contains(got, "f) "+p) || limitsOf(d) != "" {
			t.Errorf("%s: note %q, holds %q", p, got, limitsOf(d))
		}
	}
}

func TestT3DisableAllHooksHeld(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{"roles/settings/zz.json.in": `{"disableAllHooks":true,"permissions":{"allow":["Read"],"deny":["Bash(rm:*)","Bash(sudo:*)"]}}`})
	f.held(t, "a) roles/settings/zz.json.in: changes disableAllHooks")
	const on, off = `{"disableAllHooks":true}`, `{"disableAllHooks":false}`
	for _, c := range []DiffFile{
		{Path: "plugins/zz/settings.json", New: on, Added: true},
		{Path: "roles/settings/zz.json.in", Old: off, New: on},
		{Path: "go/internal/hm/assets/zz.json.in", Old: `{}`, New: off},
		{Path: "plugins/zz/settings.json", Old: on, New: `{}`},
	} {
		if got := limitsOf(c); !strings.Contains(got, "changes disableAllHooks") {
			t.Errorf("%s %q -> %q: %q", c.Path, c.Old, c.New, got)
		}
	}
	if got := limitsOf(DiffFile{Path: "roles/settings/zz.json.in", Old: on, New: "{ \"disableAllHooks\": true }"}); got != "" {
		t.Errorf("unchanged: %q", got)
	}
}

func TestT3GuardHookAddedLineHeld(t *testing.T) {
	t.Parallel()
	f := newT3(t, map[string]string{"roles/hooks/worker-guard.py": "sys.exit(0)\n"})
	f.held(t, "g) roles/hooks/worker-guard.py: adds 1 guard line(s)")
	got := limitsOf(DiffFile{Path: "roles/hooks/worker-guard.py", Old: "deny(a)\n", New: "sys.exit(0)\ndeny(a)\n"})
	if !strings.Contains(got, "adds 1 guard line(s), first: sys.exit(0)") || strings.Contains(got, "removes") {
		t.Errorf("added line only: %q", got)
	}
}

// a PR that renames away a required job never gets that check:the owner is asked instead of waiting for ever
func TestMergeGuardMissingRequiredCheck(t *testing.T) {
	t.Parallel()
	require := func(f *t3Fixture) {
		if _, err := f.s.db.Exec(`INSERT OR REPLACE INTO config(key,value) VALUES('required_checks','unit')`); err != nil {
			t.Fatal(err)
		}
		f.check = "other"
	}
	f := newT3(t, map[string]string{".github/workflows/tests.yml": "on: push\njobs:\n  unit:\n    name: Unit tests\n    steps: []\n"})
	require(f)
	f.held(t, "c) .github/workflows: removes the required check name unit")

	f = newT3(t, t3Clean) // the check is only late: wait
	require(f)
	f.r.Merge(f.run)
	if f.run.State != Merging || len(f.events(t, "merge.guarded")) != 0 || f.alerts != 0 {
		t.Fatalf("state %s (%s), alerts %d", f.run.State, f.run.MergeHold, f.alerts)
	}
}

func TestMergeGuardFailedMergeIsNotUnattended(t *testing.T) {
	t.Parallel()
	f := newT3(t, t3Clean)
	f.mergeFails = true
	f.r.Merge(f.run)
	if len(f.merges) != 1 || f.run.State != Merging || f.run.Unattended {
		t.Fatalf("state %s (%s), merges %v, unattended %v", f.run.State, f.run.MergeHold, f.merges, f.run.Unattended)
	}
}

func TestMergeGuardAllowEntries(t *testing.T) {
	t.Parallel()
	for entry, want := range map[string]bool{
		"Bash": true, "Bash(*)": true, "Bash(gh*)": true, "Bash(gh pr:*)": true, "Bash(gh pr merge*)": true,
		"Bash(gh pr merge --squash:*)": true, "Bash(gh pr merge 1 --admin)": true,
		"Read": false, "Bash(gh pr view:*)": false, "Bash(git:*)": false, "Bash(gh pr merge 1 --squash)": false,
	} {
		b, _ := json.Marshal(entry)
		if got := allowsForcedMerge(string(b)); got != want {
			t.Errorf("allowsForcedMerge(%s) = %v", entry, got)
		}
	}
}

func TestMergeGuardOtherLimits(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		f    DiffFile
		want string // "" = no hold
	}{
		{DiffFile{Path: "roles/hooks/worker-guard.py", Old: "# note\ndeny(a)\ndeny(b)\n", New: "deny(a)\n"}, "g)"},
		{DiffFile{Path: "roles/hooks/worker-guard.py", Old: "# note\ndeny(a)\n", New: "# other note\ndeny(a)\n\n"}, ""},
		{DiffFile{Path: "go/cmd/worker-guard/zz_test.go", Old: "x", Deleted: true}, "b)"},
		{DiffFile{Path: "go/internal/factorytest/guard1/testdata/zz.json", Old: "[\n1,\n2\n]", New: "[\n1\n]"}, "b)"},
		{DiffFile{Path: "ci/guard_corpus.json", Old: `{"must_block":["a","b"]}`, New: `{"must_block":["a"]}`}, "b)"},
		{DiffFile{Path: "ci/guard_corpus.json", Old: `{"must_block":["a"]}`, New: `{"must_block":["a","b"]}`}, ""},
		{DiffFile{Path: "plugins/zz/settings.json", Old: `{"ask":["x"]}`, Deleted: true}, "a)"},
		{DiffFile{Path: "roles/settings/zz.json.in", Old: `{"deny":["x"]}`, New: `{"deny":[`}, "a)"},
		{DiffFile{Path: "roles/settings/zz.json.in", Old: `{"deny":["x"]}`, New: `{"deny":["y","x"]}`}, ""},
	} {
		got := limitsOf(c.f)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s %q -> %q: limits %q, want %q", c.f.Path, c.f.Old, c.f.New, got, c.want)
		}
	}
	if got := Check(nil, PRStatus{CI: "green", Mergeable: "CONFLICTING"}); len(got) != 1 || got[0].Rule != "e" {
		t.Errorf("conflict: %v", got)
	}
}
