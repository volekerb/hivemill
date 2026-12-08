package hm

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// goalDepsFixture has G-001 (from plannerRunner) and an active release goal G-002, and files T-0001 in G-001 waiting on
// G-002, its --depends value parsed as `task add` parses it.
func goalDepsFixture(t *testing.T) (*Runner, *SQLite) {
	t.Helper()
	r, s, _ := plannerRunner(t, "")
	if err := s.SetCfg("projects", "www"); err != nil {
		t.Fatal(err)
	}
	if g, err := s.NewGoal("www", "App Store release", "ship it", "", 1); err != nil || g != "G-002" {
		t.Fatalf("goal: %q %v", g, err)
	}
	deps, err := ParseDepends(s, " g-002 ")
	if err != nil || !slices.Equal(deps, []string{"G-002"}) {
		t.Fatalf("parse: %q %v", deps, err)
	}
	if _, err := s.AddTask("G-001", "zz-test after release", "spec", "1. works - cmd:true => exit 0", "todo", `["G-002"]`, 1); err != nil {
		t.Fatal(err)
	}
	return r, s
}

func goalReadyIDs(t *testing.T, r *Runner) []string {
	t.Helper()
	ready, err := r.ReadyIn([]string{"www"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, x := range ready {
		ids = append(ids, x.ID)
	}
	return ids
}

func TestGoalDependsStartable(t *testing.T) {
	r, s := goalDepsFixture(t)
	if got := goalReadyIDs(t, r); len(got) != 0 {
		t.Fatalf("startable while G-002 is active: %q", got)
	}
	if err := s.SetGoalStatus("G-002", "done"); err != nil {
		t.Fatal(err)
	}
	if got := goalReadyIDs(t, r); !slices.Equal(got, []string{"T-0001"}) {
		t.Fatalf("not startable once G-002 is done: %q", got)
	}
}

func TestGoalDependsShown(t *testing.T) {
	r, s := goalDepsFixture(t)
	tk, err := s.Task("T-0001")
	if err != nil {
		t.Fatal(err)
	}
	if got := GoalDepLines(s, tk.DependsOn); !slices.Equal(got, []string{"depends on goal G-002 (active): App Store release"}) {
		t.Errorf("task show lines: %q", got)
	}
	if got := listQueue(t, r, true); !slices.Equal(got, []string{"T-0001 G-001 zz-test after release: deps: G-002 (active)"}) {
		t.Errorf("task list --blocked: %q", got)
	}
	if err := s.SetGoalStatus("G-002", "done"); err != nil {
		t.Fatal(err)
	}
	if got := GoalDepLines(s, tk.DependsOn); !slices.Equal(got, []string{"depends on goal G-002 (done): App Store release"}) {
		t.Errorf("task show lines once done: %q", got)
	}
	if got := strings.TrimSpace(strings.Join(listQueue(t, r, true), "")); got != "" {
		t.Errorf("still blocked once G-002 is done: %q", got)
	}
}

func TestGoalDependsUnknown(t *testing.T) {
	_, s := goalDepsFixture(t)
	if _, err := ParseDepends(s, "T-0001,G-999"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "no goal G-999") {
		t.Errorf("parse of an unknown goal: %v", err)
	}
	if _, err := ParseDepends(s, "X-1"); err == nil || !strings.Contains(err.Error(), "not a task or goal id") {
		t.Errorf("parse of a bad id: %v", err)
	}
	if id, err := s.AddTask("G-001", "zz-test never", "spec", "1. works - cmd:true => exit 0", "todo", `["G-999"]`, 1); !errors.Is(err, ErrRefused) ||
		!strings.Contains(err.Error(), "no goal G-999") {
		t.Errorf("add with an unknown goal: %q %v", id, err)
	}
	if ts, err := s.Tasks("", ""); err != nil || len(ts) != 1 || ts[0].ID != "T-0001" {
		t.Errorf("a refused task was stored: %v %v", ts, err)
	}
	_, bucket, err := s.AddReleaseBucketTask("www", "zz-test release", "", "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseDepends(s, bucket); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "never done") {
		t.Errorf("parse of the recurring release goal %s: %v", bucket, err)
	}
	mixed, err := s.NewGoal("www", "Releases", "release builds", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddTask(mixed, "zz-test coding work", "spec", "1. works - cmd:true => exit 0", "todo", "[]", 1); err != nil {
		t.Fatal(err)
	}
	if deps, err := ParseDepends(s, mixed); err != nil || !slices.Equal(deps, []string{mixed}) {
		t.Errorf("parse of a mixed Releases goal %s, which the planner closes: %q %v", mixed, deps, err)
	}
}
