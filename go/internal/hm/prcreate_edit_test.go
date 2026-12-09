package hm

import (
	"strings"
	"testing"
	"time"
)

// prEditRunner: a task session of T-0001 on its own branch, with an open PR there and a fake gh.
func prEditRunner(t *testing.T) (*Runner, *SQLite, *fakePRs, PR) {
	t.Helper()
	r, s := testRunner(t, "claude-coder-t-0001-a7")
	_, _ = s.db.Exec(`INSERT INTO agents(name,role,goal_id,task_id,status) VALUES('claude-coder-t-0001-a7','task','G-001','T-0001','live')`)
	r.Tools.Git = func(_ string, args ...string) (int, string, string) { return 0, "factory/t-0001\n", "" }
	pr := openPRof(7, "factory/t-0001")
	f := newFakePRs(r, pr)
	edits := r.Tools.GH
	r.Tools.GH = func(in string, args ...string) (int, string, string) { // gh refuses a second PR on the branch
		if args[0] == "pr" && args[1] == "create" {
			f.calls, f.inputs = append(f.calls, args), append(f.inputs, in)
			return 1, "", "a pull request for branch already exists: " + pr.URL
		}
		return edits(in, args...)
	}
	return r, s, f, pr
}

func TestPRCreateRetryInPlaceEditsOpenPR(t *testing.T) {
	r, s, f, pr := prEditRunner(t)
	out, err := r.PR("create", "T-0001: second round", "## Summary\nfixed", "/wt")
	if err != nil || strings.TrimSpace(out) != pr.URL {
		t.Fatalf("pr create: %q %v", out, err)
	}
	if got := f.did("edit"); len(got) != 1 || f.inputs[1] != "## Summary\nfixed" || got[0] != "pr edit "+pr.URL+" --title T-0001: second round --body-file -" {
		t.Errorf("gh edits %v, inputs %q", got, f.inputs)
	}
	var edited int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM events WHERE entity='task' AND entity_id='T-0001' AND action='pr-edit'`).Scan(&edited); err != nil || edited != 1 {
		t.Errorf("pr-edit events: %d %v", edited, err)
	}
}

func TestPRCreateEditPathKeepsPublicTextCheck(t *testing.T) {
	r, s, f, _ := prEditRunner(t)
	_ = s.SetFactoryCfg("public_text_repos", "zz-test/www")
	t.Setenv("SCRUB_TERMS_FILE", "")
	if _, err := r.PR("create", "T-0001: x", "b", "/wt"); err == nil || !strings.Contains(err.Error(), "public text") {
		t.Errorf("public text: %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("a refused body was sent: %v", f.calls)
	}
}

func TestPRCreateRefileStillEdits(t *testing.T) {
	r, s, f, pr := prEditRunner(t)
	run := endedRun("T-0001", Failed, pr.URL, time.Hour)
	run.Continues = "T-0000"
	putRuns(t, s, run)
	out, err := r.PR("create", "T-0001: refiled", "## Summary\ny", "/wt")
	if err != nil || strings.TrimSpace(out) != pr.URL {
		t.Fatalf("pr create: %q %v", out, err)
	}
	if len(f.did("edit")) != 1 || !strings.Contains(f.inputs[0], "Re-filed as T-0001") {
		t.Errorf("calls %v, inputs %q", f.calls, f.inputs)
	}
}
