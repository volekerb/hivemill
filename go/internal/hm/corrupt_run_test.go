package hm

import (
	"strings"
	"testing"
	"time"
)

func TestCorruptRunStateFailsClosed(t *testing.T) {
	for _, data := range []string{"{\"Task\":\"secret-sentinel\",\"History\":[\"bad\x00text\"]}", "null"} {
		t.Run(data[:1], func(t *testing.T) {
			r, s := testRunner(t, "owner")
			if err := s.PutRun(&Run{Task: "T-0002", State: Working}); err != nil {
				t.Fatal(err)
			}
			if _, err := s.db.Exec(`INSERT INTO hm_runs(task,state,data,updated) VALUES('T-0003','working',?,'broken')`, data); err != nil {
				t.Fatal(err)
			}
			if runs, err := s.Runs(); err == nil || runs != nil {
				t.Errorf("Runs accepted corrupt state: %v %v", runs, err)
			} else if strings.Contains(err.Error(), "secret-sentinel") {
				t.Errorf("error leaked payload: %v", err)
			}
			if run, err := s.Run("T-0003"); err == nil || run != nil {
				t.Errorf("Run accepted corrupt state: %v %v", run, err)
			}
			if why := r.runCapBlock(); !strings.Contains(why, "run state unreadable") {
				t.Errorf("capacity did not refuse: %q", why)
			}
			caps := r.ReadCaps(time.Now())
			if why := caps.DispatchBlock(s, "www"); !strings.Contains(why, "run state unreadable") || caps.Probe {
				t.Errorf("caps did not refuse: %q probe=%v", why, caps.Probe)
			}
			if err := r.Start("T-0001"); err == nil || !strings.Contains(err.Error(), "run state unreadable") {
				t.Errorf("direct Start did not refuse: %v", err)
			}
			var stored string
			if err := s.db.QueryRow(`SELECT data FROM hm_runs WHERE task='T-0003'`).Scan(&stored); err != nil || stored != data {
				t.Errorf("corrupt evidence was modified: %v", err)
			}
			if why := r.waitingBlock(); !strings.Contains(why, "run state unreadable") {
				t.Errorf("waiting did not refuse: %q", why)
			}
		})
	}
}
