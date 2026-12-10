package hm

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	bbSelf  = "aaaa111111111111111111111111111111111111"
	bbW1    = "bbbb222222222222222222222222222222222222"
	bbW3    = "cccc333333333333333333333333333333333333"
	bbPeer  = "dddd444444444444444444444444444444444444"
	bbFresh = "eeee555555555555555555555555555555555555"
)

// bbFix is a runner with fake git data: missing[c] are the commit times of the origin/main commits c lacks.
type bbFix struct {
	r       *Runner
	s       *SQLite
	missing map[string][]int64
	git     []string
	ssh     map[string]string // machine -> what the build read prints
}

func newBBFix(t *testing.T, now time.Time, self string) *bbFix {
	t.Helper()
	r, s := testRunner(t, "")
	f := &bbFix{r: r, s: s, missing: map[string][]int64{}, ssh: map[string]string{}}
	hours := func(n int, h float64) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = now.Add(-time.Duration(h*float64(time.Hour)) + time.Duration(i)*time.Minute).Unix()
		}
		return out
	}
	f.missing[bbSelf] = hours(3, 2)    // 3 behind, oldest 2h
	f.missing[bbW1] = hours(25, 5)     // 25 behind, oldest 5h
	f.missing[bbW3] = nil              // up to date
	f.missing[bbPeer] = hours(4, 30)   // 4 behind, oldest 30h
	f.missing[bbFresh] = hours(1, 0.5) // 1 behind, 30m
	find := func(ref string) (string, bool) {
		for c := range f.missing {
			if strings.HasPrefix(c, ref) {
				return c, true
			}
		}
		return "", false
	}
	r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		f.git = append(f.git, strings.Join(args, " "))
		switch args[0] {
		case "remote":
			if len(args) == 1 {
				return 0, "origin\n", ""
			}
			return 0, "https://github.com/zz-test/hivemill.git\n", ""
		case "rev-parse":
			ref := strings.TrimSuffix(args[len(args)-1], "^{commit}")
			if _, ok := find(ref); ok || ref == "origin/main" {
				return 0, "", ""
			}
			return 1, "", ""
		case "log":
			from, to, _ := strings.Cut(args[len(args)-1], "..")
			c, ok := find(from)
			if !ok || to != "origin/main" {
				return 128, "", "bad revision"
			}
			var lines []string
			for _, ct := range f.missing[c] {
				lines = append(lines, strconv.FormatInt(ct, 10))
			}
			return 0, strings.Join(lines, "\n"), ""
		}
		return 1, "", "unexpected"
	}
	r.SSH = func(machine, _ string, _ time.Duration, _ string) (int, string, string) {
		out, ok := f.ssh[machine]
		if !ok {
			return 255, "", "ssh: connect to host " + machine + ": refused"
		}
		return 0, out, ""
	}
	old := selfVersion
	selfVersion = func() string { return self[:8] }
	t.Cleanup(func() { selfVersion = old })
	_ = os.MkdirAll(r.Env.StateDir(), 0o755)
	if err := os.WriteFile(filepath.Join(r.Env.StateDir(), "build.json"), []byte(`{"installed":"`+self+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = s.SetCfg("obs_label", "Core")
	return f
}

// machines sets w1 (clone, build.json), w2 (shared: not listed), w3 (clone, no build.json) and w4 (clone, ssh down).
func (f *bbFix) machines(t *testing.T) {
	for k, v := range map[string]string{"session_machines": "w1,w2,w3,w4", "machine_w1_mode": "clone", "machine_w2_mode": "shared",
		"machine_w3_mode": "clone", "machine_w4_mode": "clone", "obs_machine_labels": "w1=Studio"} {
		if err := f.s.SetCfg(k, v); err != nil {
			t.Fatal(err)
		}
	}
	f.ssh["w1"] = `{"installed":"` + bbW1 + `","pending_restart":false}` + "\n---hivemill-version---\nhivemill dev (git " + bbW1[:12] + ")\n"
	f.ssh["w3"] = "\n---hivemill-version---\nhivemill dev (git " + bbW3[:12] + ")\n"
}

func peerSummary(t *testing.T, label, version string) string {
	sum := Summary{API: ObsAPI, Runner: RunnerInfo{ID: "r-" + strings.ToLower(label), Label: label, Version: version}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(sum) }))
	t.Cleanup(s.Close)
	return s.URL
}

func TestHealthBuildBehind(t *testing.T) {
	now := time.Now()
	f := newBBFix(t, now, bbSelf)
	f.machines(t)
	lines := f.r.HealthBuildLines(now)
	want := []string{
		"build: runner Core at " + bbSelf[:12] + ", 3 commits behind origin/main, oldest not installed 2h0m0s old",
		"build: machine Studio at " + bbW1[:12] + ", 25 commits behind origin/main, oldest not installed 5h0m0s old",
		"build: machine w3 at " + bbW3[:12] + ", up to date with origin/main",
		"build: machine w4 at unknown, behind main unknown: ssh w4: exit 255",
	}
	if len(lines) != len(want) {
		t.Fatalf("lines:\n%s", strings.Join(lines, "\n"))
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w) {
			t.Errorf("line %d = %q, want prefix %q", i, lines[i], w)
		}
	}
	for _, g := range f.git {
		if strings.HasPrefix(g, "fetch") || strings.HasPrefix(g, "ls-remote") {
			t.Errorf("health reached the network: git %s", g)
		}
	}
	// a home that never fetched origin/main says so, and a dev build has no commit to compare
	gitOK := f.r.Tools.Git
	f.r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if args[0] == "remote" {
			return gitOK(repo, args...)
		}
		return 1, "", ""
	}
	if b := f.r.SelfBuild(now); b.Behind != -1 || !strings.Contains(b.Line(), "no origin/main (run hivemill update --check)") {
		t.Errorf("no origin/main: %q", b.Line())
	}
	os.Remove(filepath.Join(f.r.Env.StateDir(), "build.json"))
	selfVersion = func() string { return "dev" }
	if b := f.r.SelfBuild(now); !b.Dev() || b.HasRecord || !strings.Contains(b.Line(), "dev build") {
		t.Errorf("dev build: %+v", b)
	}
	// a modified build of this runner does not run its build.json's commit
	if err := os.WriteFile(filepath.Join(f.r.Env.StateDir(), "build.json"), []byte(`{"installed":"`+bbSelf+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	selfVersion = func() string { return versionModified }
	if b := f.r.SelfBuild(now); b.Commit != "" || !strings.Contains(b.Line(), "modified build") {
		t.Errorf("modified self build: %+v %q", b, b.Line())
	}
	selfVersion = func() string { return "dev" }
	if l := f.r.PeerBuild("P", "\x1b]0;x\x07\nproblem: x", now).Line(); strings.ContainsAny(l, "\x1b\x07\n") {
		t.Errorf("peer version not cleaned: %q", l)
	}
	if versionCommit("hivemill dev (git 0123456789ab) modified") != versionModified || versionCommit("hivemill dev (git 0123456789ab)") != "0123456789ab" {
		t.Error("versionCommit: a modified build must not count as its commit")
	}
}

func buildAlert(checks []OwnerAlert) *OwnerAlert {
	for i := range checks {
		if checks[i].Kind == "build_behind" {
			return &checks[i]
		}
	}
	return nil
}

func TestBuildBehindAlert(t *testing.T) {
	now := time.Now()
	f := newBBFix(t, now, bbSelf)
	f.machines(t)
	delete(f.ssh, "w4")
	f.ssh["w1"] = "\n---hivemill-version---\nhivemill dev (git " + bbW1[:12] + ")\n" // w1 never ran hivemill update
	peers := []string{peerSummary(t, "Workshop", bbPeer[:8]), peerSummary(t, "Laptop", "dev"), peerSummary(t, "Lab", bbFresh[:8])}
	if err := f.s.SetCfg("obs_peers", strings.Join(peers, ",")); err != nil {
		t.Fatal(err)
	}
	a := buildAlert(f.r.OwnerChecks(now))
	if a == nil {
		t.Fatal("no build_behind check")
	}
	for _, w := range []string{
		"machine Studio at " + bbW1[:12] + ": 25 commits behind (update_behind_max 20); on machine w1 run hivemill update once by hand if its build predates the update command, otherwise read its update log (hivemill update --check)",
		"peer Workshop at " + bbPeer[:8] + ": oldest main commit not installed is 30h0m0s old (update_behind_hours 24); on that runner run hivemill update once by hand if its build predates the update command, otherwise read its update log",
		"dev build, not checked: Laptop",
	} {
		if !strings.Contains(a.Text, w) {
			t.Errorf("no %q in:\n%s", w, a.Text)
		}
	}
	for _, no := range []string{"runner Core", "Lab", "w3"} {
		if strings.Contains(a.Text, no+" at") {
			t.Errorf("%s is within both limits but alerted:\n%s", no, a.Text)
		}
	}
	if !strings.HasPrefix(a.Ref, "build behind main: ") || strings.Contains(a.Ref, "Laptop") {
		t.Errorf("ref %q", a.Ref)
	}
	// this runner past the commit limit, installed by update: the step is its update log
	_ = f.s.SetCfg("update_behind_max", "2")
	_ = f.s.SetCfg("obs_peers", "")
	_ = f.s.SetCfg("session_machines", "")
	a = buildAlert(f.r.OwnerChecks(now.Add(time.Second)))
	if a == nil || !strings.Contains(a.Text, "runner Core at "+bbSelf[:12]+": 3 commits behind (update_behind_max 2); on that runner run hivemill update once by hand if its build predates the update command, otherwise read its update log") {
		t.Fatalf("self alert: %+v", a)
	}
	// within both limits, or only a dev peer: no check
	_ = f.s.SetCfg("update_behind_max", "20")
	_ = f.s.SetCfg("obs_peers", peerSummary(t, "Laptop", "dev"))
	if a := buildAlert(f.r.OwnerChecks(now.Add(2 * time.Second))); a != nil {
		t.Fatalf("alert within limits or for a dev peer: %+v", a)
	}
	// 0 turns a limit off
	_ = f.s.SetCfg("update_behind_hours", "0")
	_ = f.s.SetCfg("update_behind_max", "0")
	f.missing[bbSelf] = f.missing[bbW1]
	if a := buildAlert(f.r.OwnerChecks(now.Add(3 * time.Second))); a != nil {
		t.Fatalf("alert with both limits off: %+v", a)
	}
	// the alert is raised once and closed when it clears
	if _, err := f.s.db.Exec(`CREATE TABLE owner_alert_feed (id INTEGER PRIMARY KEY AUTOINCREMENT, org TEXT NOT NULL, kind TEXT NOT NULL,
		ref TEXT, since TEXT NOT NULL, link TEXT, first_seen TEXT NOT NULL, closed TEXT)`); err != nil {
		t.Fatal(err)
	}
	open := func() (n int) {
		if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM owner_alert_feed WHERE kind='build_behind' AND closed IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	_ = f.s.SetCfg("update_behind_max", "2")
	for i, want := range []bool{true, false} {
		sent, err := f.r.RaiseOwnerAlerts(now, f.r.OwnerChecks(now.Add(time.Duration(4+i)*time.Second)))
		if err != nil || strings.Contains(strings.Join(sent, ","), "build_behind") != want || open() != 1 {
			t.Fatalf("raise %d: sent %v, err %v, open %d", i, sent, err, open())
		}
	}
	// main moves on: the runner is further behind, the alert is not sent again
	f.missing[bbSelf] = append(f.missing[bbSelf], now.Unix())
	if sent, err := f.r.RaiseOwnerAlerts(now, f.r.OwnerChecks(now.Add(10*time.Second))); err != nil || len(sent) != 0 || open() != 1 {
		t.Fatalf("main moved: sent %v, err %v, open %d", sent, err, open())
	}
	// a machine past the limit, then ssh to it fails once: the alert holds it, is not closed and not sent again
	f.machines(t)
	delete(f.ssh, "w4")
	if sent, err := f.r.RaiseOwnerAlerts(now, f.r.OwnerChecks(now.Add(11*time.Second))); err != nil || len(sent) != 1 || open() != 1 {
		t.Fatalf("machine alert: sent %v, err %v, open %d", sent, err, open())
	}
	delete(f.ssh, "w1")
	a = buildAlert(f.r.OwnerChecks(now.Add(12 * time.Second)))
	if a == nil || !strings.Contains(a.Text, "machine w1 at "+bbW1[:8]+": cannot be read now (ssh w1: exit 255") {
		t.Fatalf("blip: %+v", a)
	}
	if sent, err := f.r.RaiseOwnerAlerts(now, []OwnerAlert{*a}); err != nil || len(sent) != 0 || open() != 1 {
		t.Fatalf("blip raise: sent %v, err %v, open %d", sent, err, open())
	}
	// w4 was never in the alert: its ssh failure adds nothing
	if strings.Contains(a.Text, "w4") {
		t.Errorf("w4 held without having been alerted:\n%s", a.Text)
	}
	// this runner catches up while w1 is still held: fewer runners, same alert, not sent again
	f.missing[bbSelf] = nil
	if sent, err := f.r.RaiseOwnerAlerts(now, f.r.OwnerChecks(now.Add(13*time.Second))); err != nil || len(sent) != 0 || open() != 1 {
		t.Fatalf("runner caught up: sent %v, err %v, open %d", sent, err, open())
	}
	var ref string
	if err := f.s.db.QueryRow(`SELECT ref FROM owner_alert_feed WHERE kind='build_behind' AND closed IS NULL`).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	if ref != "build behind main: machine w1 at "+bbW1[:8] {
		t.Fatalf("narrowed ref %q", ref)
	}
	// a peer past the hours limit joins (sent), then stops answering: held by its address, not sent, not closed
	_ = f.s.SetCfg("update_behind_hours", "24")
	var down atomic.Bool
	sum := Summary{API: ObsAPI, Runner: RunnerInfo{ID: "r-workshop", Label: "Workshop", Version: bbPeer[:8]}}
	ps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(sum)
	}))
	t.Cleanup(ps.Close)
	_ = f.s.SetCfg("obs_peers", ps.URL)
	if sent, err := f.r.RaiseOwnerAlerts(now, f.r.OwnerChecks(now.Add(14*time.Second))); err != nil || len(sent) != 1 || open() != 1 {
		t.Fatalf("peer joins: sent %v, err %v, open %d", sent, err, open())
	}
	down.Store(true)
	a = buildAlert(f.r.OwnerChecks(now.Add(15 * time.Second)))
	if a == nil || !strings.Contains(a.Text, "peer "+ps.URL+" at "+bbPeer[:8]+": cannot be read now (unreachable)") {
		t.Fatalf("peer down: %+v", a)
	}
	if sent, err := f.r.RaiseOwnerAlerts(now, []OwnerAlert{*a}); err != nil || len(sent) != 0 || open() != 1 {
		t.Fatalf("peer down raise: sent %v, err %v, open %d", sent, err, open())
	}
	_ = f.s.SetCfg("obs_peers", "")
	_ = f.s.SetCfg("session_machines", "")
	_ = f.s.SetCfg("update_behind_max", "0")
	if _, err := f.r.RaiseOwnerAlerts(now, f.r.OwnerChecks(now.Add(6*time.Second))); err != nil || open() != 0 {
		t.Fatalf("cleared: err %v, open %d", err, open())
	}
}

func TestBuildBehindAlertStaleFetch(t *testing.T) {
	now := time.Now()
	f := newBBFix(t, now, bbFresh)
	fetchHead := filepath.Join(t.TempDir(), "FETCH_HEAD")
	if err := os.WriteFile(fetchHead, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	git := f.r.Tools.Git
	f.r.Tools.Git = func(repo string, args ...string) (int, string, string) {
		if args[len(args)-1] == "FETCH_HEAD" {
			return 0, fetchHead + "\n", ""
		}
		return git(repo, args...)
	}
	if a := buildAlert(f.r.OwnerChecks(now)); a != nil {
		t.Fatalf("fresh fetch alerted: %+v", a)
	}
	_ = os.Chtimes(fetchHead, now.Add(-50*time.Hour), now.Add(-50*time.Hour))
	// a stale fetch is a health line, never an alert: nothing runs update on a schedule to clear it
	if a := buildAlert(f.r.OwnerChecks(now.Add(time.Second))); a != nil {
		t.Fatalf("stale fetch alerted: %+v", a)
	}
	if l := strings.Join(f.r.HealthBuildLines(now.Add(time.Second)), "\n"); !strings.Contains(l, "build: this home last fetched origin/main 50h0m0s ago (update_behind_hours 24)") {
		t.Fatalf("stale fetch line:\n%s", l)
	}
	// build.json from an update, then another binary put in place: the binary's commit counts, restart pending or not
	if c := installedCommit(BuildRecord{Installed: bbW1, PendingRestart: true}, true, bbSelf[:12]); c != bbSelf[:12] {
		t.Errorf("installedCommit trusted a stale build.json: %s", c)
	}
	// a machine whose hivemill --version prints no commit, or a modified build, does not run its build.json's commit
	f.machines(t)
	step := 0
	for ver, why := range map[string]string{"": "printed no commit", "hivemill dev (git " + bbW1[:12] + ") modified": "modified build"} {
		f.ssh["w1"] = `{"installed":"` + bbW1 + `"}` + "\n---hivemill-version---\n" + ver
		for _, b := range f.r.MachineBuilds(now) {
			if b.Machine == "w1" && (b.Commit != "" || b.Behind != -1 || !strings.Contains(b.Err, why) || !b.Broken) {
				t.Errorf("w1 with --version %q: %+v", ver, b)
			}
		}
		step++ // a new time: the build states are memoized per check time
		if a := buildAlert(f.r.OwnerChecks(now.Add(time.Duration(step) * time.Minute))); a == nil || !strings.Contains(a.Ref, "machine w1 at none") || !strings.Contains(a.Text, "machine Studio: ") || !strings.Contains(a.Text, why) {
			t.Errorf("broken w1 not alerted: %+v", a)
		}
	}
	// held entries: only a runner that cannot be read now, matched by machine name, never by a shared label
	held := []string{"machine w1 at " + bbW1[:8]}
	notInHome := BuildState{Kind: "machine", Machine: "w1", Label: "Studio", Behind: -1, Err: "commit is not in this home"}
	if a := f.r.buildBehindAlert([]BuildState{notInHome}, "", held); a != nil {
		t.Errorf("a runner read at a commit this home lacks was held: %+v", a)
	}
	sameLabel := BuildState{Kind: "machine", Machine: "w2", Label: "Studio", Behind: -1, Unread: true, Err: "ssh w2: exit 255"}
	if a := f.r.buildBehindAlert([]BuildState{sameLabel}, "", held); a != nil {
		t.Errorf("w2 held w1's entry through a shared label: %+v", a)
	}
	if k := (BuildState{Kind: "peer", URL: "http://x/a;b"}).key(); strings.Contains(k, ";") {
		t.Errorf("key kept a ref separator: %q", k)
	}
}
