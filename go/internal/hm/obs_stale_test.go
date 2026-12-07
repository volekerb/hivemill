package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// staleAgentsFixture is the machines v2 fixture with the runs' session names recorded (T-0001 working, T-0002 judging),
// plus a task session whose agents row still says live although its run failed 278 hours ago: the runner never got to
// mark that row exited. Every name is fictional.
func staleAgentsFixture(t *testing.T) (*obsServer, *SQLite) {
	t.Helper()
	srv, s := machinesV2Fixture(t)
	for task, set := range map[string]func(*Run){
		"T-0001": func(r *Run) { r.Agent = "claude-task-t-0001" },
		"T-0002": func(r *Run) {
			r.Agent, r.Judges, r.State = "claude-task-t-0002", []string{"claude-judge-t-0002"}, Judging
		},
	} {
		run, err := s.Run(task)
		if err != nil || run == nil {
			t.Fatalf("run %s: %v", task, err)
		}
		set(run)
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-278 * time.Hour)
	if err := s.PutRun(&Run{Task: "T-0007", Project: "www", State: Failed, Outcome: "failed", Agent: "claude-task-t-0007", Round: 1,
		Dispatched: old.Add(-time.Hour).Format(time.RFC3339), Ended: old.Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	if err := s.AgentLive("claude-task-t-0007", "task", "T-0007", "G-001", "", "claude-sonnet-4-6", "sid-t7", "/nonexistent", "{}"); err != nil {
		t.Fatal(err)
	}
	tallyExec(t, s, `UPDATE agents SET started=? WHERE name='claude-task-t-0007'`, old.Add(-time.Hour).Format(time.RFC3339))
	writeEvents(t, srv.r.Log.Path, ev(old.UTC().Format(time.RFC3339), "task.failed", "T-0007", "G-001", "www", "", "", nil))
	return srv, s
}

var tagsRe = regexp.MustCompile(`<[^>]+>`)

// agentRowText is the visible text of the Machines agents table row that names the agent.
func agentRowText(body, name string) string {
	for _, tr := range strings.Split(body, "<tr") {
		if strings.Contains(tr, ">"+name+"<") {
			return strings.Join(strings.Fields(tagsRe.ReplaceAllString("<tr"+tr, " ")), " ")
		}
	}
	return ""
}

// A persisted live row whose run has ended is not a working session: Home Activity leaves it out of "working or judging" and
// Machines neither counts it live nor shows it as Live; it shows as Stale, with why.
func TestObsStaleLiveAgentRowIsNotLive(t *testing.T) {
	srv, _ := staleAgentsFixture(t)

	activity := machinesGet(t, srv, "/?tab=activity")
	if !strings.Contains(activity, `<span class="n">2 working or judging</span>`) {
		t.Errorf("Home Activity counts the sessions of the working and judging runs only (T-0001's task, T-0002's judge): %s",
			regexp.MustCompile(`<span class="n">\d+ working or judging</span>`).FindString(activity))
	}
	if strings.Contains(activity, ">T-0007<") {
		t.Error("Home Activity lists the session of a run that failed 278h ago as working")
	}

	mach := machinesGet(t, srv, "/machines")
	if !strings.Contains(mach, `<h2 id="agents-h">Agents</h2><span class="n">4 live</span>`) {
		t.Errorf("machines counts the stale row live: %s", regexp.MustCompile(`<span class="n">\d+ live</span>`).FindString(mach))
	}
	row := agentRowText(mach, "T-0007")
	if row != "" && (strings.Contains(row, "Live") || !strings.Contains(row, "Stale")) {
		t.Errorf("the stale row says Live, or does not say Stale: %q", row)
	}
	if row := agentRowText(mach, "T-0001"); !strings.Contains(row, "Live") {
		t.Errorf("the session of a working run stays live: %q", row)
	}
	for _, name := range []string{PlannerName, BossName} { // long-lived: no run, no age cut
		if row := agentRowText(mach, name); !strings.Contains(row, "Live") {
			t.Errorf("%s stays live on its own row: %q", name, row)
		}
	}
}

// writeUsage writes the local usage reading, updated age ago.
func writeUsage(t *testing.T, srv *obsServer, five, seven int, age time.Duration) {
	t.Helper()
	p := filepath.Join(srv.r.Env.UserHome, ".claude", "usage-limits.json")
	body := `{"five_hour_pct":` + strconv.Itoa(five) + `,"seven_day_pct":` + strconv.Itoa(seven) + `,"updated_at":` +
		strconv.FormatInt(time.Now().Add(-age).Unix(), 10) + `}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// meterText is the visible text of the Home usage meter with the label.
func meterText(body, label string) string {
	for _, m := range strings.Split(body, `<div class="meter">`)[1:] {
		if strings.Contains(m, ">"+label+"<") {
			m, _, _ = strings.Cut(m, `</div>`)
			return strings.Join(strings.Fields(tagsRe.ReplaceAllString(m, " ")), " ")
		}
	}
	return ""
}

func usageHome(t *testing.T, five, seven int, age time.Duration, absent bool) string {
	t.Helper()
	srv, s := machinesV2Fixture(t)
	for k, v := range map[string]string{"usage_max_age_s": "3600", "max_seven_day_pct": "90", "max_five_hour_pct": "90"} {
		if err := s.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if absent {
		_ = os.Remove(filepath.Join(srv.r.Env.UserHome, ".claude", "usage-limits.json"))
	} else {
		writeUsage(t, srv, five, seven, age)
	}
	return machinesGet(t, srv, "/")
}

// A below-stop reading older than usage_max_age_s is stale, never a green OK; its last percent stays as context.
func TestHomeUsageStaleReadingIsNotOK(t *testing.T) {
	body := usageHome(t, 20, 30, 16*time.Hour+24*time.Minute, false)
	for _, label := range []string{"Weekly usage", "5-hour usage"} {
		m := meterText(body, label)
		if m == "" || strings.Contains(m, "OK") || !strings.Contains(m, "Stale") {
			t.Errorf("%s on a 16h-old reading: %q, want Stale and never OK", label, m)
		}
	}
	if m := meterText(body, "Weekly usage"); !strings.Contains(m, "30%") || !strings.Contains(m, "16h 24m") {
		t.Errorf("the stale meter keeps the last percent and its age: %q", m)
	}
	if strings.Contains(body, `<b class="ok">OK</b></span><span class="sub">stops new runs at 90%, read 16h`) {
		t.Error("a stale reading is green")
	}
}

func TestHomeUsageFreshBelowStopIsOK(t *testing.T) {
	m := meterText(usageHome(t, 20, 30, time.Minute, false), "Weekly usage")
	if !strings.Contains(m, "30%") || !strings.Contains(m, "OK") || strings.Contains(m, "Stale") {
		t.Errorf("a fresh below-stop reading is OK: %q", m)
	}
}

func TestHomeUsageAbsentIsUnknown(t *testing.T) {
	m := meterText(usageHome(t, 0, 0, 0, true), "Weekly usage")
	if !strings.Contains(m, "no reading") || strings.Contains(m, "OK") {
		t.Errorf("no reading is unknown, never OK: %q", m)
	}
}

// Reviewer probes: an ended run leaves Home Activity's working list; usage freshness decides OK.

func TestCodexReviewEndedRunIsNotWorking(t *testing.T) {
	srv, sq := machinesV2Fixture(t)
	for _, id := range []string{"T-0001", "T-0002"} {
		run, err := sq.Run(id)
		if err != nil {
			t.Fatal(err)
		}
		run.State = Failed
		if err := sq.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
	body := machinesGet(t, srv, "/?tab=activity")
	section := regexp.MustCompile(`(?s)<section[^>]*aria-labelledby="agents-h"[^>]*>.*?</section>`).FindString(body)
	if section == "" {
		t.Fatal("Home Activity agents section missing")
	}
	for _, id := range []string{"T-0001", "T-0002"} {
		if strings.Contains(section, id) {
			t.Errorf("ended run %s still appears in working/judging list", id)
		}
	}
}

func TestCodexReviewUsageFreshnessIsVisible(t *testing.T) {
	for _, tc := range []struct {
		name  string
		age   time.Duration
		stale bool
	}{
		{"stale", 16 * time.Hour, true}, {"fresh", time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, sq := machinesV2Fixture(t)
			if err := sq.SetCfg("usage_max_age_s", "3600"); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(srv.r.Env.UserHome, ".claude", "usage-limits.json")
			b := []byte(fmt.Sprintf(`{"five_hour_pct":20,"seven_day_pct":30,"updated_at":%d}`, time.Now().Add(-tc.age).Unix()))
			if err := os.WriteFile(p, b, 0600); err != nil {
				t.Fatal(err)
			}
			body := machinesGet(t, srv, "/")
			section := regexp.MustCompile(`(?s)<section[^>]*aria-labelledby="usage-h"[^>]*>.*?</section>`).FindString(body)
			if section == "" {
				t.Fatal("usage section missing")
			}
			ok := strings.Contains(section, `class="ok">OK</b>`)
			if tc.stale && ok {
				t.Fatal("16-hour-old usage is green OK despite one-hour freshness limit")
			}
			if !tc.stale && !ok {
				t.Fatal("fresh below-limit usage no longer reports OK")
			}
		})
	}
}
