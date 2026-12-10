package hm

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const muCommit = "3333333333333333333333333333333333333333"

// muFix is a coordinator with a recorded build and two clone-mode machines behind a fake ssh runner.
type muFix struct {
	r     *Runner
	bin   string
	state string
	cmds  map[string][]string // machine -> scripts run there
	fail  map[string]bool     // machine -> the binary push fails
}

func newMuFix(t *testing.T) *muFix {
	t.Helper()
	r, s := testRunner(t, "owner")
	f := &muFix{r: r, cmds: map[string][]string{}, fail: map[string]bool{}}
	f.bin = t.TempDir()
	if err := os.WriteFile(filepath.Join(f.bin, "hivemill"), []byte("new-hm"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.state = r.Env.StateDir()
	if err := os.MkdirAll(f.state, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.state, "build.json"), []byte(`{"installed":"`+muCommit+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = s.SetCfg("session_machines", "local,w1,w2")
	for _, m := range []string{"w1", "w2"} {
		_ = s.SetCfg("machine_"+m+"_mode", modeClone)
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[runtime.GOARCH]
	osn := map[string]string{"linux": "Linux", "darwin": "Darwin"}[GOOS]
	r.SSH = func(m, stdin string, _ time.Duration, command string) (int, string, string) {
		f.cmds[m] = append(f.cmds[m], command)
		switch {
		case strings.Contains(command, `echo "$HOME"`):
			return 0, "/home/u\n", ""
		case strings.Contains(command, "uname -s"):
			return 0, osn + " " + arch + "\n", ""
		case strings.Contains(command, "cat > ") && strings.Contains(command, ".local/bin/hivemill") && f.fail[m]:
			return 1, "", "disk full"
		case strings.Contains(command, "exec cat "):
			return 0, `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"command":"x hivemill-guard y"}]}]}}`, ""
		case strings.Contains(command, "hivemill-guard"):
			if strings.Contains(stdin, "--force") {
				return 2, "", ""
			}
			return 0, "", ""
		}
		return 0, "", ""
	}
	return f
}

func (f *muFix) record(t *testing.T) BuildRecord {
	t.Helper()
	rec, err := readBuildRecord(f.state)
	if err != nil {
		t.Fatalf("build.json: %v", err)
	}
	return rec
}

// wrote reports whether a file write (tmp + rename) to a path containing what ran on m.
func (f *muFix) wrote(m, what string) bool {
	for _, c := range f.cmds[m] {
		if strings.Contains(c, "mv -f") && strings.Contains(c, what) {
			return true
		}
	}
	return false
}

func TestMachineUpdateIdleAndBusy(t *testing.T) {
	f := newMuFix(t)
	if err := f.r.Store.PutRun(&Run{Task: "T-0001", Project: "www", State: Working, Machine: "w2", Mirror: "/m", RemoteHome: "/home/u"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	f.r.updateMachines(f.state, f.bin, muCommit, &out)
	rec := f.record(t)
	if rec.Machines["w1"] != muCommit {
		t.Fatalf("w1 not recorded: %+v", rec)
	}
	if _, ok := rec.Machines["w2"]; ok {
		t.Fatalf("w2 has an active run but was updated: %+v", rec)
	}
	if !f.wrote("w1", ".local/bin/hivemill") || !f.wrote("w1", "guard-export.json") {
		t.Fatalf("w1 got no binary or guard export: %q", f.cmds["w1"])
	}
	if len(f.cmds["w2"]) != 0 {
		t.Fatalf("w2 was touched while its run is active: %q", f.cmds["w2"])
	}
	// the run ends: the next pass updates w2
	if err := f.r.Store.PutRun(&Run{Task: "T-0001", Project: "www", State: Merged, Machine: "w2", Mirror: "/m", RemoteHome: "/home/u"}); err != nil {
		t.Fatal(err)
	}
	f.r.updateMachines(f.state, f.bin, muCommit, &out)
	if f.record(t).Machines["w2"] != muCommit {
		t.Fatalf("w2 not updated after its run ended: %+v", f.record(t))
	}
	ev, _ := f.r.Log.Read()
	n := 0
	for _, e := range ev {
		if e.Event == "machine.update" && e.Data["result"] == "ok" && e.Data["to"] == muCommit {
			n++
		}
	}
	if n != 2 {
		t.Errorf("machine.update ok events = %d, want 2 (log %s)", n, f.r.Log.Path)
	}
}

func TestMachineUpdateFails(t *testing.T) {
	f := newMuFix(t)
	f.fail["w1"] = true
	var out bytes.Buffer
	for i := 0; i < 6; i++ {
		f.r.updateMachines(f.state, f.bin, muCommit, &out)
	}
	rec := f.record(t)
	if _, ok := rec.Machines["w1"]; ok {
		t.Fatalf("failed machine recorded: %+v", rec)
	}
	if rec.Machines["w2"] != muCommit {
		t.Errorf("w2 should update despite w1: %+v", rec)
	}
	pushes := 0
	for _, c := range f.cmds["w1"] {
		if strings.Contains(c, "cat > ") && strings.Contains(c, ".local/bin/hivemill") {
			pushes++
		}
	}
	if pushes != machineUpdateTries {
		t.Errorf("pushes = %d, want %d", pushes, machineUpdateTries)
	}
	log, _ := os.ReadFile(f.r.Env.AlertLog())
	if c := strings.Count(string(log), "machine w1"); c != 1 {
		t.Errorf("alerts naming w1 = %d, want 1: %s", c, log)
	}
	for _, m := range []string{"w1", "w2"} {
		for _, what := range []string{"/.config/hivemill/coordinator", "/settings/", "/config"} {
			if f.wrote(m, what) {
				t.Errorf("%s: rewrote %s", m, what)
			}
		}
	}
	// a new commit gets a fresh retry budget
	next := strings.Repeat("4", 40)
	f.r.updateMachines(f.state, f.bin, next, &out)
	if got := f.record(t).MachineFails["w1"]; got.Count != 1 || got.Commit != next {
		t.Errorf("fail record after a new commit: %+v", got)
	}
}
