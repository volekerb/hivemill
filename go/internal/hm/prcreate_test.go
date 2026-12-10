package hm

import (
	"strings"
	"testing"
)

// prCreateSetup is a task session on factory/t-0001 with a gh that records every call; open is the URL its
// `pr list` finds ("" for none), and create answers "already exists" when alreadyExists is set.
func prCreateSetup(t *testing.T, open string, alreadyExists bool) (*Runner, *SQLite, *[][]string, *[]string) {
	t.Helper()
	r, s := testRunner(t, "claude-coder-t-0001-a7")
	if _, err := s.db.Exec(`INSERT INTO agents(name,role,goal_id,task_id,status) VALUES('claude-coder-t-0001-a7','task','G-001','T-0001','live')`); err != nil {
		t.Fatal(err)
	}
	r.Tools.Git = func(_ string, args ...string) (int, string, string) {
		if args[0] == "branch" {
			return 0, "factory/t-0001\n", ""
		}
		return 1, "", "no git here"
	}
	var calls [][]string
	var inputs []string
	r.Tools.GH = func(in string, args ...string) (int, string, string) {
		calls, inputs = append(calls, args), append(inputs, in)
		switch {
		case args[1] == "list":
			return 0, open, ""
		case args[1] == "create" && alreadyExists:
			return 1, "", "a pull request for branch already exists"
		}
		return 0, "https://github.com/zz-test/www/pull/9\n", ""
	}
	return r, s, &calls, &inputs
}

func eventCount(t *testing.T, s *SQLite, action string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM events WHERE entity='task' AND entity_id='T-0001' AND action=?`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPRCreateRefusesIncompleteBody(t *testing.T) {
	r, s, calls, _ := prCreateSetup(t, "", false)
	body := strings.Replace(goodBody, "## Changes\n- title tag\n\n", "", 1)
	body = strings.Replace(body, "## Risk / rollback\nNone; revert.\n\n", "", 1)
	body = body[:strings.Index(body, "<details>")]
	_, err := r.PR("create", "T-0001: change", body, "/wt")
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("incomplete body: %v", err)
	}
	for _, want := range []string{"`## Changes`", "`## Risk / rollback`", "Acceptance walk"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not name %s: %v", want, err)
		}
	}
	if len(*calls) != 0 || eventCount(t, s, "pr-create") != 0 {
		t.Errorf("gh ran for a refused body: %v", *calls)
	}
}

func TestPRCreateRewritesOpenPRBody(t *testing.T) {
	const url = "https://github.com/zz-test/www/pull/9"
	r, s, calls, inputs := prCreateSetup(t, url, true)
	out, err := r.PR("create", "T-0001: new title", goodBody, "/wt")
	if err != nil || !strings.Contains(out, url) || !strings.Contains(out, "updated") {
		t.Fatalf("create on an open PR: %q %v", out, err)
	}
	last := (*calls)[len(*calls)-1]
	if got := strings.Join(last, " "); got != "pr edit "+url+" --title T-0001: new title --body-file -" {
		t.Errorf("last gh call %q", got)
	}
	if (*inputs)[len(*inputs)-1] != goodBody {
		t.Errorf("edit body %q", (*inputs)[len(*inputs)-1])
	}
	if eventCount(t, s, "pr-edit") != 1 || eventCount(t, s, "pr-create") != 0 {
		t.Errorf("events: edit=%d create=%d", eventCount(t, s, "pr-edit"), eventCount(t, s, "pr-create"))
	}
}

func TestPRCreateEditsOnlyOwnPR(t *testing.T) {
	// the lookup is of the task's own branch in its own repo, and a PR of another repo is never edited
	r, s, calls, _ := prCreateSetup(t, "https://github.com/other/repo/pull/3", true)
	if _, err := r.PR("create", "T-0001: x", goodBody, "/wt"); err == nil {
		t.Fatal("a PR of another repo was edited")
	}
	for _, c := range *calls {
		if c[1] == "edit" {
			t.Errorf("edit call %v", c)
		}
	}
	if eventCount(t, s, "pr-edit") != 0 {
		t.Error("pr-edit recorded")
	}
	r, _, calls, _ = prCreateSetup(t, "https://github.com/zz-test/www/pull/9", true)
	if _, err := r.PR("create", "T-0001: x", goodBody, "/wt"); err != nil {
		t.Fatal(err)
	}
	for _, c := range *calls {
		if c[1] != "list" {
			continue
		}
		if got := strings.Join(c, " "); !strings.Contains(got, "-R zz-test/www --head factory/t-0001 --state open") ||
			!strings.Contains(got, "isCrossRepository") {
			t.Errorf("lookup is not the own branch of the own repo, same-repo only: %s", got)
		}
	}
	for _, c := range *calls {
		if c[1] == "edit" && c[2] != "https://github.com/zz-test/www/pull/9" {
			t.Errorf("edit of %s", c[2])
		}
	}
}

// T-2436: `pr body` replaces the body of the session's own open PR and nothing else.
func TestPRBodyChangesOnlyTheBodyOfTheOwnPR(t *testing.T) {
	const url = "https://github.com/zz-test/www/pull/9"
	r, s, calls, inputs := prCreateSetup(t, url, false)
	out, err := r.PR("body", "ignored title", goodBody, "/wt")
	if err != nil || !strings.Contains(out, url) || !strings.Contains(out, "title is unchanged") {
		t.Fatalf("pr body: %q %v", out, err)
	}
	var edits [][]string
	for _, c := range *calls {
		if c[1] != "list" {
			edits = append(edits, c)
		}
	}
	if len(edits) != 1 || strings.Join(edits[0], " ") != "pr edit "+url+" --body-file -" {
		t.Fatalf("gh calls besides the lookup: %v", edits)
	}
	if (*inputs)[len(*inputs)-1] != goodBody || eventCount(t, s, "pr-edit") != 1 {
		t.Errorf("body %q, events %d", (*inputs)[len(*inputs)-1], eventCount(t, s, "pr-edit"))
	}
}

func TestPRBodyRefusals(t *testing.T) {
	const url = "https://github.com/zz-test/www/pull/9"
	t.Run("another repo", func(t *testing.T) {
		r, _, calls, _ := prCreateSetup(t, "https://github.com/other/repo/pull/3", false)
		if _, err := r.PR("body", "", goodBody, "/wt"); err == nil {
			t.Fatal("a PR of another repo was edited")
		}
		for _, c := range *calls {
			if c[1] == "edit" {
				t.Errorf("edit call %v", c)
			}
		}
	})
	t.Run("no open PR", func(t *testing.T) {
		r, _, calls, _ := prCreateSetup(t, "", false)
		if _, err := r.PR("body", "", goodBody, "/wt"); err == nil || !strings.Contains(err.Error(), "no open PR") {
			t.Fatalf("err=%v", err)
		}
		for _, c := range *calls {
			if c[1] == "edit" {
				t.Errorf("edit call %v", c)
			}
		}
	})
	t.Run("incomplete body", func(t *testing.T) {
		r, _, calls, _ := prCreateSetup(t, url, false)
		if _, err := r.PR("body", "", "## Summary\nonly\n", "/wt"); err == nil || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("err=%v", err)
		}
		if len(*calls) != 0 {
			t.Errorf("gh ran: %v", *calls)
		}
	})
	t.Run("empty body", func(t *testing.T) {
		r, _, _, _ := prCreateSetup(t, url, false)
		if _, err := r.PR("body", "", "  ", "/wt"); err == nil {
			t.Fatal("empty body accepted")
		}
	})
}
