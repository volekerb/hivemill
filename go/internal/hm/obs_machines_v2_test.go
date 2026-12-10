package hm

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// machinesV2Fixture is the machines fixture (coordinator box-a, session machines box-b up and box-c down, four working
// runs on a cap of 3) plus the agents table: a live task session, a live judge, the planner and the boss, and one task
// session that ended an hour ago. Every name is fictional.
func machinesV2Fixture(t *testing.T) (*obsServer, *SQLite) {
	t.Helper()
	h, _ := machinesFixture(t)
	srv := h.(*obsServer)
	s := srv.r.Store.(*SQLite)
	for _, a := range []struct{ name, role, task, model string }{
		{"claude-task-t-0001", "task", "T-0001", "claude-sonnet-4-6"},
		{"claude-judge-t-0002", "task-judge", "T-0002", "claude-opus-5-5"},
		{PlannerName, "planner", "", "claude-opus-5-5"},
		{BossName, "boss", "", "claude-opus-5-5"},
		{"claude-task-t-0009", "task", "T-0009", "claude-sonnet-4-6"},
	} {
		if err := s.AgentLive(a.name, a.role, a.task, "G-001", "", a.model, "sid-"+a.name, "/nonexistent", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	ago := func(d time.Duration) string { return time.Now().Add(-d).Format(time.RFC3339) }
	tallyExec(t, s, `UPDATE agents SET status='exited', started=?, ended=? WHERE name='claude-task-t-0009'`, ago(3*time.Hour), ago(time.Hour))
	for name, d := range map[string]time.Duration{"claude-task-t-0001": 42 * time.Minute, "claude-judge-t-0002": 6 * time.Minute,
		PlannerName: 5 * time.Hour, BossName: 26 * time.Hour} {
		tallyExec(t, s, `UPDATE agents SET started=? WHERE name=?`, ago(d), name)
	}
	// this machine's swap, disk and load are pinned, so no reading of the host running the test shows
	srv.self, srv.selfAt = readings(1604, 31, Load{6.45, 8}), time.Now()
	// a fresh usage reading under the caps: the gate is closed by max_concurrent alone
	usage := filepath.Join(srv.r.Env.UserHome, ".claude", "usage-limits.json")
	if err := os.MkdirAll(filepath.Dir(usage), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(usage, []byte(`{"five_hour_pct":41,"seven_day_pct":63,"updated_at":`+strconv.FormatInt(time.Now().Unix(), 10)+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, s
}

func machinesGet(t *testing.T, srv *obsServer, target string) string {
	t.Helper()
	code, body := obsGet(t, srv, target)
	if code != 200 {
		t.Fatalf("GET %s: %d", target, code)
	}
	return body
}

func TestObsMachinesV2Page(t *testing.T) {
	srv, s := machinesV2Fixture(t)
	if err := s.SetCfg("obs_machine_labels", "box-b=Bench 2"); err != nil {
		t.Fatal(err)
	}
	body := machinesGet(t, srv, "/machines")
	for _, want := range []string{
		`<span class="k">Session slots</span><span class="v">3</span>`,
		`<span class="k">In use</span><span class="v">4</span>`,
		`<span class="k">Free slots</span><span class="v">0</span>`,
		`<h2 id="gate-h">Spawn gate</h2><span class="chip bad"><i class="dot"></i>Closed</span>`,
		`No session starts now: max_concurrent=3 runs are working`, `>41%<`,
		`Sessions working<span class="help">`, `max_concurrent 3`, `>At cap<`, `Usage reading`, `5-hour usage`, `Weekly usage`,
		// one card per machine with its role, its state and a word for each gauge
		`<h2 class="msec">Machines <span class="n">3</span></h2>`,
		`>box-a<`, `>Coordinator<`, `Bench 2 <span class="nm">box-b</span>`, `>Session machine<`, `shared home`,
		`<i class="dot"></i>Offline</span>`, `No readings: the machine is offline.`,
		`<meter min="0" max="10000" value="4000" low="2500" high="5000"`, `3.9 GB free · <b class="warn">Tight</b>`, `6.5 on 8 CPUs · <b class="ok">OK</b>`,
		`href="/task?k=box-a%2fT-0001"`,
		// G-092: a running run and a task session's row link to the run in Investigate, second to the task page
		`<a href="/task?k=box-a%2fT-0001">T-0001</a> <a href="/task?k=box-a%2fT-0001&amp;view=investigate" aria-label="Investigate T-0001">Investigate</a>`,
		`<span class="trace-link"><a href="/task?k=box-a%2fT-0001&amp;view=investigate">Investigate</a></span></td>`,
		// agents: live, queued (none here: nothing is ready) and recently ended, with role, model, machine and activity
		`<h2 id="agents-h">Agents</h2><span class="n">4 live</span>`,
		`<td>judge</td>`, `<td>planner</td>`, `<td>boss</td>`, `<code>claude-opus-5-5</code>`,
		`working; last: task dispatched`, `>42m<`, `>Ended<`, `ended 1h 00m ago`, `>2h 00m<`, `Memory per agent: later`,
	} {
		if !strings.Contains(strings.ReplaceAll(body, "%2F", "%2f"), want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "This machine") || strings.Contains(body, "banner is-trouble") {
		t.Error("a factory with session machines shows a grid and, with no free slot, no warning")
	}
	if strings.Count(body, `aria-current="page"`) != 1 || !strings.Contains(body, `href="/machines" class="on" aria-current="page"`) {
		t.Error("aria-current marks the Machines entry once")
	}
	if strings.Contains(body, "<script") || strings.Contains(body, "style=") {
		t.Error("the page has a script or an inline style")
	}
	// the API keeps its shape
	if code, raw := obsGet(t, srv, "/api/obs/machines"); code != 200 || !strings.Contains(raw, `"machines":[`) || strings.Contains(raw, "Spawn gate") {
		t.Errorf("api: %d %.200s", code, raw)
	}
}

func TestObsMachinesV2AgentsFilterAndSort(t *testing.T) {
	srv, _ := machinesV2Fixture(t)
	body := machinesGet(t, srv, "/machines")
	for _, want := range []string{
		`<a class="chip" href="/machines#agents" aria-current="true">All 5</a>`,
		`<a class="chip" href="/machines?agents=live#agents">Live 4</a>`,
		`<a class="chip" href="/machines?agents=ended#agents">Ended 1</a>`,
		`<a class="sort" href="/machines?dir=desc&amp;sort=elapsed#agents">Elapsed</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("all agents: lacks %q", want)
		}
	}
	ended := machinesGet(t, srv, "/machines?agents=ended")
	if !strings.Contains(ended, `aria-current="true">Ended 1</a>`) || strings.Contains(ended, "<td>planner</td>") || !strings.Contains(ended, "T-0009") {
		t.Error("the ended filter shows only the ended session")
	}
	// sorted by agent, ascending: the heads keep the filter, the sorted head has aria-sort and flips on the next click
	sorted := machinesGet(t, srv, "/machines?agents=live&sort=agent&dir=asc")
	if !strings.Contains(sorted, `<th scope="col" aria-sort="ascending"><a class="sort" href="/machines?agents=live&amp;dir=desc&amp;sort=agent#agents">Agent</a></th>`) {
		t.Error("the sorted head")
	}
	rows := regexp.MustCompile(`<tr><td>(?:<a [^>]*>|<code>)([^<]+)<`).FindAllStringSubmatch(sorted, -1)
	var names []string
	for _, r := range rows {
		names = append(names, r[1])
	}
	if got := strings.Join(names, ","); got != "T-0001,T-0002,boss,planner" {
		t.Errorf("live agents by name: %s", got)
	}
	// a filter with no row says so and links back to every agent
	queued := machinesGet(t, srv, "/machines?agents=queued")
	if !strings.Contains(queued, `No queued agent right now. <a href="/machines#agents">Show all agents</a>`) {
		t.Error("the empty queued filter")
	}
}

// A single machine with ready tasks and free slots: one "This machine" card and the warning.
func TestObsMachinesV2SoloAndReadyWarning(t *testing.T) {
	r, s := testRunner(t, "")
	r.Log.Machine = "box-a"
	for k, v := range map[string]string{"max_concurrent": "3", "projects": "www"} {
		if err := s.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	tallyExec(t, s, `INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0002','G-001','zz-test ready','spec','1. x - cmd:true => 0','todo')`)
	body := pageBody(t, r, "/machines")
	for _, want := range []string{
		`<p class="banner is-trouble" role="status">Warning: 3 slots are free while 1 task is ready.`,
		`<div class="stat warn"><span class="k">Ready tasks waiting</span><span class="v">1</span>`,
		`<div class="mgrid solo">`, `<h2 id="m0-h">This machine <span class="nm">box-a</span></h2>`, `>Standalone<`,
		`To add one, list it in <code>session_machines</code>`,
		`<td>T-0002</td>`, `>Queued<`, `ready; held: usage unknown`,
	} {
		if !strings.Contains(strings.ReplaceAll(body, "<code>T-0002</code>", "T-0002"), want) && !strings.Contains(body, want) {
			t.Errorf("solo page lacks %q", want)
		}
	}
	if strings.Contains(body, `class="msec"`) || strings.Contains(body, ">Coordinator<") {
		t.Error("a single machine has no grid heading and no hub language")
	}
}

// hc's state picks the word: a machine hc lists as sleeping is Asleep, not Offline.
func TestObsMachinesV2Asleep(t *testing.T) {
	h, _ := machinesFixture(t)
	srv := h.(*obsServer)
	old := srv.r.Tools.HC
	srv.r.Tools.HC = func(args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "ls" {
			return 0, `{"terminals":[],"machines":[{"name":"box-b","state":"connected"},{"name":"box-c","state":"sleeping"}]}`, ""
		}
		return old(args...)
	}
	body := machinesGet(t, srv, "/machines")
	if !strings.Contains(body, `<span class="chip warn"><i class="dot"></i>Asleep</span>`) || !strings.Contains(body, "the machine is asleep") {
		t.Error("the sleeping machine")
	}
}

// TestObsMachinesV2Screens writes the page's screenshots from the fixtures when OBS_SHOTS names a directory and
// CHROME a chrome-headless-shell (light and dark at 1440px, phone at 390px). Demo data only.
func TestObsMachinesV2Screens(t *testing.T) {
	dir, chrome := os.Getenv("OBS_SHOTS"), os.Getenv("CHROME")
	if dir == "" || chrome == "" {
		t.Skip("OBS_SHOTS and CHROME are not set")
	}
	srv, _ := machinesV2Fixture(t)
	ready, s := testRunner(t, "")
	ready.Log.Machine = "box-a"
	for k, v := range map[string]string{"max_concurrent": "3", "projects": "www"} {
		if err := s.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	tallyExec(t, s, `INSERT INTO tasks(id,goal_id,title,spec,acceptance,status) VALUES('T-0002','G-001','zz-test ready','spec','1. x - cmd:true => 0','todo')`)
	solo, err := ready.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	for name, h := range map[string]*obsServer{"machines": srv, "machines-solo": solo.(*obsServer)} {
		ts := httptest.NewServer(h)
		for _, shot := range []struct{ suffix, theme, size string }{
			{"light", "light", "1440,2000"}, {"dark", "dark", "1440,2000"}, {"phone", "light", "390,2400"},
		} {
			out := filepath.Join(dir, name+"-"+shot.suffix+".png")
			cmd := exec.Command(chrome, "--headless", "--no-sandbox", "--hide-scrollbars", "--window-size="+shot.size,
				"--screenshot="+out, ts.URL+"/machines?theme="+shot.theme)
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v %s", out, err, b)
			}
		}
		ts.Close()
	}
}
