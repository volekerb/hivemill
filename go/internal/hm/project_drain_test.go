package hm

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// addDrainProject adds a second project "app" with one goal and the todo task T-0002, and a fresh usage reading so that
// a pass dispatches.
func addDrainProject(t *testing.T, r *Runner, s *SQLite) {
	t.Helper()
	dir := filepath.Join(r.Env.UserHome, ".claude")
	_ = os.MkdirAll(dir, 0o700)
	reading := fmt.Sprintf(`{"five_hour_pct": "10", "seven_day_pct": "12", "updated_at": %d}`, time.Now().Unix())
	if err := os.WriteFile(filepath.Join(dir, "usage-limits.json"), []byte(reading), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO projects(id,name,repo_path,gh_repo) VALUES('app','app','/nonexistent','zz-test/app')`,
		`INSERT INTO goals(id,project_id,title) VALUES('G-002','app','zz-test goal')`,
		`INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0002','G-002','zz-test task','spec','1. x - cmd:true => 0','todo')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetCfg("projects", "www,app"); err != nil {
		t.Fatal(err)
	}
}

func TestDrainProjectOnly(t *testing.T) {
	r, s := testRunner(t, "")
	addDrainProject(t, r, s)
	_ = s.SetCfg("mem_floor_mb", "0")
	_, _ = s.db.Exec(`UPDATE tasks SET status='todo' WHERE id='T-0001'`)
	if err := r.SetProjectDrain("nope", true); !errors.Is(err, ErrRefused) {
		t.Errorf("unknown project: %v", err)
	}
	if err := r.SetProjectDrain("www", true); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.DrainedProjects(), ","); got != "www" || r.Draining() {
		t.Errorf("drained %q, global %v", got, r.Draining())
	}
	if err := r.Start("T-0001"); err == nil || !strings.Contains(err.Error(), "drain") {
		t.Errorf("a drained project must refuse a start: %v", err)
	}
	if err := r.Start("T-0002"); err != nil && strings.Contains(err.Error(), "drain") {
		t.Errorf("the other project is not drained: %v", err)
	}
	var out bytes.Buffer
	r.Out = &out
	if err := r.Pass(true); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); !strings.Contains(got, "T-0002: ") || strings.Contains(got, "T-0001: ") {
		t.Errorf("dispatch: %s", got)
	}
	// an active run of the drained project still advances
	putRuns(t, s, &Run{Task: "T-0001", Project: "www", Agent: "claude-task-t-0001", State: Working})
	out.Reset()
	if err := r.Pass(true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "T-0001: ") {
		t.Errorf("active run: %s", out.String())
	}
	if err := r.SetProjectDrain("www", false); err != nil {
		t.Fatal(err)
	}
	if r.ProjectDraining("www") || len(r.DrainedProjects()) != 0 {
		t.Error("resume lifts the project drain")
	}
}

func TestProjectDrainReleaseAndGlobalIndependence(t *testing.T) {
	t.Parallel()
	g := newReleaseRig(t, "", releaseOK)
	task, err := g.s.Task(g.task)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.r.SetProjectDrain(task.Project, true); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Start(g.task); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "drain") {
		t.Fatalf("release start: %v", err)
	}
	g.r.startReleases()
	if len(g.lines(t)) != 0 {
		t.Fatal("drained release executed")
	}
	if err := g.r.SetDrain(true); err != nil {
		t.Fatal(err)
	}
	if err := g.r.SetProjectDrain(task.Project, false); err != nil {
		t.Fatal(err)
	}
	if !g.r.Draining() {
		t.Fatal("project resume lifted global drain")
	}
	if err := g.r.SetProjectDrain(task.Project, true); err != nil {
		t.Fatal(err)
	}
	if err := g.r.SetDrain(false); err != nil {
		t.Fatal(err)
	}
	if !g.r.ProjectDraining(task.Project) {
		t.Fatal("global resume lifted project drain")
	}
}
