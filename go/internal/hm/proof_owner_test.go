package hm

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/guard"
)

const runnerGoCommand = "cd go && go test -count=1 -v ./internal/hm -run '^Test(One|Two)$'"
const runnerAcceptance = "1. verify both names - cmd: [runner] " + runnerGoCommand + " => exit 0"
const runnerOK = "--- PASS: TestOne (0.01s)\n--- PASS: TestTwo (0.02s)\nPASS\n"

func TestRunnerProofDispatchAndEvidence(t *testing.T) {
	t.Setenv("FACTORY_ROLE", "task")
	if err := guard.Check("GOTOOLCHAIN=local ~/.local/go/bin/go -C go test -count=1 -v ./internal/hm -run '^Test(One|Two)$'", t.TempDir(), "coder", false); err == nil {
		t.Fatal("worker guard accepted the anchor")
	}
	if p := DispatchProblems(runnerAcceptance); len(p) != 0 {
		t.Fatal(p)
	}
	kick := Kickoff(&Run{}, &Task{Acceptance: runnerAcceptance})
	if !strings.Contains(kick, "[runner]") || !strings.Contains(kick, "Do not run") {
		t.Fatalf("no runner instructions: %s", kick)
	}
	if p := parseEvidence(nil, os.ErrNotExist, Criteria(runnerAcceptance)); len(p) != 0 {
		t.Fatal(p)
	}
	mixed := Criteria(runnerAcceptance + "\n2. ordinary - cmd: true => exit 0")
	if p := parseEvidence([]byte("{\"criteria\":[{\"id\":2}]}"), nil, mixed); len(p) != 0 {
		t.Fatal(p)
	}
	if p := parseEvidence([]byte("{\"criteria\":[{\"id\":1}]}"), nil, mixed); len(p) == 0 {
		t.Fatal("missing worker evidence accepted")
	}
	for _, bad := range []string{
		"cmd: [runner] true => exit 0",
		"cmd: [runner] " + runnerGoCommand + " && true => exit 0",
		"cmd: [runner] " + strings.Replace(runnerGoCommand, "One|Two", "One|One", 1) + " => exit 0",
		"cmd: [runner] " + runnerGoCommand + " => exit 7",
		"cmd: [runner] " + strings.Replace(runnerGoCommand, "One|Two", "One|.*", 1) + " => exit 0",
	} {
		if p := DispatchProblems("1. " + bad); len(p) == 0 {
			t.Errorf("accepted %s", bad)
		}
	}
}

// Use real Go output. An empty match or a skip can both exit zero.
func TestRunnerProofExactGoNames(t *testing.T) {
	r, _, run := notRunFixture(t, "")
	pkg := filepath.Join(run.Worktree, "go", "internal", "hm")
	if err := os.MkdirAll(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run.Worktree, "go", "go.mod"), []byte("module example.invalid/test\n\ngo 1.24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	src := "package hm\nimport \"testing\"\nfunc TestOne(t *testing.T){}\nfunc TestTwo(t *testing.T){}\nfunc TestSkip(t *testing.T){ t.Skip() }\nfunc TestOneOther(t *testing.T){ t.Fatal() }\n"
	if err := os.WriteFile(filepath.Join(pkg, "runner_test.go"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	r.Tools.Sh = RealTools(r.Env).Sh
	for _, tc := range []struct {
		pattern string
		want    bool
	}{{"(One|Two)", true}, {"One", true}, {"(One|Absent)", false}, {"(One|Skip)", false}, {"Absent", false}} {
		crit := Criteria(strings.Replace(runnerAcceptance, "(One|Two)", tc.pattern, 1))
		got := r.RerunProofs(run, crit, t.TempDir())[0]
		if got.OK == nil || *got.OK != tc.want {
			t.Errorf("%s: got %+v", tc.pattern, got)
		}
	}
}

func TestRunnerProofStopHook(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		blocked      bool
	}{{"all", runnerOK, false}, {"missing", "--- PASS: TestOne (0s)\n", true}, {"skip", "--- PASS: TestOne (0s)\n--- SKIP: TestTwo (0s)\n", true}} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, run := notRunFixture(t, rejectedBody("Criterion 1 was not run here. The runner owns it."))
			if err := s.UpdateTask(run.Task, map[string]any{"acceptance": runnerAcceptance}); err != nil {
				t.Fatal(err)
			}
			calls := 0
			r.Tools.Sh = func(dir string, _ time.Duration, _ []string, argv ...string) (int, string) {
				if argv[0] == "go" {
					if !strings.HasSuffix(dir, "/go") || strings.Join(argv, " ") != "go test -count=1 -v ./internal/hm -run ^Test(One|Two)$" {
						t.Fatalf("dir=%s argv=%q", dir, argv)
					}
					calls++
					return 0, tc.output
				}
				return 0, ""
			}
			if err := r.GateHook(strings.NewReader("{\"session_id\":\"s-1\"}"), &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			got, err := s.Run(run.Task)
			if err != nil || calls != 1 || got.NotRunReturns != 0 || got.Round != 1 {
				t.Fatalf("calls=%d err=%v run=%+v", calls, err, got)
			}
			if held := strings.Contains(got.MergeHold, "required check not run"); held != tc.blocked {
				t.Fatalf("state=%s hold=%s", got.State, got.MergeHold)
			}
		})
	}
}

func TestRunnerProofAdmissionReceipt(t *testing.T) {
	r, s, run, rec, sent := notRunReturnFixture(t, "")
	if err := s.UpdateTask(run.Task, map[string]any{"acceptance": runnerAcceptance}); err != nil {
		t.Fatal(err)
	}
	r.Tools.Sh = func(string, time.Duration, []string, ...string) (int, string) { return 0, runnerOK }
	crit := Criteria(runnerAcceptance)
	rec.Reruns = r.RerunProofs(run, crit, t.TempDir())
	run.pr = &PR{State: "OPEN", HeadRefOid: rec.Head}
	b, _ := json.Marshal(rec)
	for _, field := range []string{"command_sha256", "executor", "head", "exit", "expect", "log"} {
		if !strings.Contains(string(b), field) || !strings.Contains(proofEvents(t, r), field) {
			t.Errorf("missing %s in gate or event", field)
		}
	}
	const msg = "Criterion 1 could not be run here, the worker guard denied it."
	if r.holdNotRun(run, rec, "s-1", msg) {
		t.Fatal("a verified runner proof did not resolve the admission")
	}
	if err := s.UpdateTask(run.Task, map[string]any{"acceptance": strings.Replace(runnerAcceptance, "One|Two", "One|Other", 1)}); err != nil {
		t.Fatal(err)
	}
	if !r.holdNotRun(run, rec, "s-1", msg) || run.State != Held || run.NotRunReturns != 0 || len(*sent) != 0 {
		t.Fatalf("changed proof did not hold: %s, prompts=%q", run.State, *sent)
	}
}

func TestRunnerProofGoal(t *testing.T) {
	r, _, run, task := goalFixture(t)
	task.Acceptance = runnerAcceptance + "\n2. ordinary - cmd: true => exit 0"
	for _, spec := range []string{"s", strings.Repeat("x", goalMax)} {
		task.Spec = spec
		got := r.goalPrompt(Harness, run, task, Kickoff(run, task))
		condition, _, _ := strings.Cut(got, goalExits)
		if !strings.HasPrefix(condition, "/goal Every worker-owned") || !strings.Contains(condition, "2. ordinary") || strings.Contains(condition, runnerGoCommand) {
			t.Fatalf("worker goal includes a runner command or misses its own proof: %q", condition)
		}
	}
}

// Even tasks already in the database have to pass the same parser at execution.
func TestRunnerProofNeverFallsThroughToShell(t *testing.T) {
	r, _, run := notRunFixture(t, "")
	r.Tools.Sh = func(string, time.Duration, []string, ...string) (int, string) {
		t.Fatal("invalid marked command reached the shell")
		return 0, ""
	}
	for _, s := range []string{"[runner] true", "[other] true", "[runner] " + runnerGoCommand + "; true", "[runner]" + runnerGoCommand} {
		criteria := Criteria("1. cmd: " + s + " => exit 0")
		if result := r.RerunProofs(run, criteria, t.TempDir())[0]; result.OK == nil || *result.OK || result.Receipt != nil {
			t.Errorf("accepted %q", s)
		}
		if code, _ := DryRunCriterion(t.Context(), run.Worktree, criteria[0], time.Second); code != 126 {
			t.Errorf("dry run accepted %q", s)
		}
	}
}

func TestRunnerProofPersistedGate(t *testing.T) {
	r, s, run, rec, _ := notRunReturnFixture(t, "")
	if err := s.UpdateTask(run.Task, map[string]any{"acceptance": runnerAcceptance}); err != nil {
		t.Fatal(err)
	}
	task, err := s.Task(run.Task)
	if err != nil {
		t.Fatal(err)
	}
	crit := Criteria(task.Acceptance)
	r.Tools.Sh = func(string, time.Duration, []string, ...string) (int, string) { return 0, runnerOK }
	rec.Reruns = r.RerunProofs(run, crit, t.TempDir())
	rec.TaskDigest = taskDigest(task)
	run.LastGate, run.Head = rec, rec.Head
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Rerun){
		"valid":        func(*Rerun) {},
		"missing":      func(x *Rerun) { x.Receipt = nil },
		"head":         func(x *Rerun) { x.Receipt.Head = strings.Repeat("f", 40) },
		"executor":     func(x *Rerun) { x.Receipt.Executor = "worker" },
		"digest":       func(x *Rerun) { x.Receipt.CommandSHA256 = "other" },
		"expected":     func(x *Rerun) { x.Receipt.Expect = "exit 2" },
		"exit":         func(x *Rerun) { *x.Receipt.Exit = 2 },
		"missing exit": func(x *Rerun) { x.Receipt.Exit = nil },
		"log":          func(x *Rerun) { x.Log = "" },
		"failed":       func(x *Rerun) { *x.OK = false },
	} {
		t.Run(name, func(t *testing.T) {
			loaded, err := s.Run(run.Task)
			if err != nil {
				t.Fatal(err)
			}
			g := loaded.LastGate
			mutate(&g.Reruns[0])
			want := name == "valid"
			ids, err := r.unrerun(loaded, crit, loaded.Head)
			if err != nil || (len(ids) == 0) != want {
				t.Fatalf("unrerun=%v err=%v", ids, err)
			}
			if ok := r.gateReran(loaded, g, crit, "criterion 1", "Criterion 1 was not run here."); ok != want {
				t.Errorf("settled=%t", ok)
			}
			packet, err := r.Packet(loaded)
			if err != nil || strings.Contains(packet, "UNPROVEN") == want || strings.Contains(packet, "re-run: PASS") != want {
				t.Errorf("packet=%s err=%v", packet, err)
			}
		})
	}
	run.pr = &PR{State: "OPEN", HeadRefOid: strings.Repeat("b", 40)}
	if r.gateReran(run, rec, crit, "criterion 1", "Criterion 1 was not run here.") {
		t.Fatal("proof applied to a different head")
	}
}

const (
	canaryWorkerProof = "grep -Fq TestClaudeAuthCooldownAndRecovery docs/hivemill-machines.md"
	canaryProofs      = "1. docs - cmd: " + canaryWorkerProof + " => exit 0\n2. check both - cmd: [runner] cd go && go test -count=1 -v ./internal/hm -run '^Test(ClaudeAuthAdmission|ClaudeAuthCooldownAndRecovery)$' => exit 0"
	canaryPassed      = "--- PASS: TestClaudeAuthAdmission (0.01s)\n--- PASS: TestClaudeAuthCooldownAndRecovery (0.01s)\nPASS\n"
	canaryDisclosure  = "Criterion 2 is a `[runner]` proof, so the gate owns it and I didn't run it."
	canaryReply       = "- **Proofs:** criterion 1, the `grep` for `TestClaudeAuthCooldownAndRecovery`, exits 0. " + canaryDisclosure
)

func TestRunnerProofDisclosureStopHook(t *testing.T) {
	const body = "Docs-only change: no Go tests were run or changed, 0 tests ran on main and 0 on the branch.\n\n<details>\n- Criterion 2: runner proof pending\n</details>"
	for _, tc := range []struct {
		name, reply string
		rc          int
		blocked     bool
	}{
		{"reported", canaryReply, 0, false},
		{"failed", canaryReply, 1, true},
		{"extra command", canaryReply + " Required check `make extra` was skipped.", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, s, run := notRunFixture(t, body)
			if err := s.UpdateTask(run.Task, map[string]any{"acceptance": canaryProofs}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(run.Worktree, ".hivemill", "evidence.json"), []byte(`{"criteria":[{"id":1}]}`), 0600); err != nil {
				t.Fatal(err)
			}
			worker, runner := 0, 0
			r.Tools.Sh = func(_ string, _ time.Duration, _ []string, argv ...string) (int, string) {
				switch {
				case argv[len(argv)-1] == canaryWorkerProof:
					worker++
				case argv[0] == "go":
					runner++
					return tc.rc, canaryPassed
				}
				return 0, ""
			}
			input, _ := json.Marshal(map[string]string{"session_id": "s-1", "last_assistant_message": tc.reply})
			if err := r.GateHook(bytes.NewReader(input), &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			got, err := s.Run(run.Task)
			if err != nil || worker != 1 || runner != 1 || got.NotRunReturns != 0 || got.Round != 1 {
				t.Fatalf("err=%v worker=%d runner=%d hold=%q", err, worker, runner, got.MergeHold)
			}
			if held := strings.Contains(got.MergeHold, "required check not run"); held != tc.blocked {
				t.Fatalf("unexpected hold %q, want blocked=%v", got.MergeHold, tc.blocked)
			}
		})
	}
}

func TestRunnerProofDisclosureChecks(t *testing.T) {
	r, s, run, rec, _ := notRunReturnFixture(t, "")
	if err := s.UpdateTask(run.Task, map[string]any{"acceptance": canaryProofs}); err != nil {
		t.Fatal(err)
	}
	crit := Criteria(canaryProofs)
	r.Tools.Sh = func(string, time.Duration, []string, ...string) (int, string) { return 0, canaryPassed }
	rec.Reruns = r.RerunProofs(run, crit, t.TempDir())
	run.pr = &PR{State: "OPEN", HeadRefOid: rec.Head}
	for _, tc := range []struct {
		name, reply string
		blocked     bool
	}{
		{"label", canaryDisclosure, false},
		{"repeated", canaryReply + " " + canaryReply, false},
		{"other argument", strings.Replace(canaryReply, "`grep`", "`make extra`", 1), true},
		{"other admission", canaryReply + " `make extra` was skipped.", true},
		{"other check", canaryReply + " Required check not run.", true},
		{"same clause", strings.TrimSuffix(canaryReply, ".") + ", nor `grep`.", true},
		{"wrong owner", strings.Replace(canaryDisclosure, "Criterion 2", "Criterion 1", 1), true},
		{"other marker", strings.Replace(canaryDisclosure, "[runner]", "[runner] true", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if why := r.notRunWhy(run, rec, run.pr, tc.reply); (why != "") != tc.blocked {
				t.Errorf("why=%q, want blocked=%v", why, tc.blocked)
			}
		})
	}
	good := rec.Reruns
	for _, reruns := range [][]Rerun{good[1:], good[:1], {good[0], good[1], good[1]}} {
		rec.Reruns = reruns
		if r.notRunWhy(run, rec, run.pr, canaryReply) == "" {
			t.Error("accepted a missing or duplicate proof")
		}
	}
	rec.Reruns = good
	rec.Reruns[1].Receipt.Head = strings.Repeat("b", 40)
	if r.notRunWhy(run, rec, run.pr, canaryReply) == "" {
		t.Error("accepted stale runner proof")
	}
	rec.Reruns[1].Receipt.Head = rec.Head
	r.Env.Actor = "" // the owner of the fixture project configures its checks
	if err := r.SetProjectChecks("www", []string{"make extra"}); err != nil {
		t.Fatal(err)
	}
	if r.notRunWhy(run, rec, run.pr, canaryReply+" Required check `make extra` not run.") == "" {
		t.Error("accepted missing required check")
	}
}
