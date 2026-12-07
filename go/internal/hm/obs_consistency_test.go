package hm

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The first-try merge rate is one number: Home and Quality call FirstTryRate, so the same fixture shows the same value
// on both pages and in the Quality API. The fixture splits the old definitions apart: Home used to show 100 minus the
// report's "2+ rounds" share, where a MERGE verdict plus one red CI round already counts as two rounds (6 of 8 here,
// 75%), while Quality counts PRs the judge never answered REJECT (7 of 8, 87.5%, shown as 88%).
func TestObsFirstTryRateIsOneNumberOnHomeAndQuality(t *testing.T) {
	day := time.Now().UTC().Format("2006-01-02")
	var evs []Event
	for _, id := range []string{"T-1", "T-2", "T-3", "T-4", "T-5", "T-6"} {
		evs = append(evs, qualityTask(day, id, "alpha", true)...)
	}
	evs = append(evs, qualityTask(day, "T-7", "alpha", true, "ci.red")...)        // first try: CI is not the judge
	evs = append(evs, qualityTask(day, "T-8", "alpha", true, "judge.verdict")...) // a REJECT: not first try
	evs = append(evs, qualityTask(day, "T-9", "alpha", false)...)                 // open: not merged, not counted
	_, _, h := insightHandler(t, evs...)

	o := h.(*obsServer)
	ob, _, err := o.load(ObsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	ft := ob.FirstTryRate(30, "")
	if ft.First != 7 || ft.Merged != 8 || ft.Text() != "88%" {
		t.Fatalf("shared rate %+v %s, want 7 of 8, 88%%", ft, ft.Text())
	}

	_, api := obsGet(t, h, "/api/obs/quality")
	var v struct {
		Quality QualityPage `json:"quality"`
	}
	if err := json.Unmarshal([]byte(api), &v); err != nil {
		t.Fatal(err)
	}
	if got := v.Quality.Tiles[0]; got.Label != "Merged without judge rejection" || got.Value != ft.Text() || !strings.Contains(got.Sub, "7 of 8 merged PRs") {
		t.Errorf("Quality API tile %+v, want %s", got, ft.Text())
	}
	_, quality := obsGet(t, h, "/quality")
	if !strings.Contains(quality, `aria-label="Merged without judge rejection 88%"`) || !strings.Contains(quality, ">88%</text>") {
		t.Errorf("Quality gauge does not show 88%%:\n%s", quality)
	}
	_, home := obsGet(t, h, "/?tab=results")
	if !strings.Contains(home, `<span class="k">Merged without judge rejection</span><span class="v">88%</span>`) {
		t.Errorf("Home does not show the shared 88%%:\n%s", home)
	}
	if !strings.Contains(home, "7 of 8 merged PRs") {
		t.Error("Home must show the shared numerator and denominator")
	}
	// both pages state the one definition in plain text
	for name, body := range map[string]string{"Home": home, "Quality": quality} {
		if !strings.Contains(body, FirstTryDefinition) {
			t.Errorf("%s does not state the definition %q", name, FirstTryDefinition)
		}
	}
	// the same days on both: a range of 7 days still agrees
	ft7 := ob.FirstTryRate(7, "")
	_, home7 := obsGet(t, h, "/?days=7&tab=results")
	_, api7 := obsGet(t, h, "/api/obs/quality?days=7")
	if err := json.Unmarshal([]byte(api7), &v); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(home7, `<span class="v">`+ft7.Text()+`</span>`) || v.Quality.Tiles[0].Value != ft7.Text() {
		t.Errorf("7 days: Home and Quality disagree with %s", ft7.Text())
	}
}

// One rounding for both pages: half a percent rounds up (87.5 is 88, 12.5 is 13), where Quality's %.0f used to round
// half to even.
func TestObsFirstTryRounding(t *testing.T) {
	for _, c := range []struct {
		f    FirstTry
		want string
	}{{FirstTry{7, 8}, "88%"}, {FirstTry{1, 8}, "13%"}, {FirstTry{0, 0}, "-"}, {FirstTry{2, 3}, "67%"}, {FirstTry{3, 3}, "100%"}} {
		if got := c.f.Text(); got != c.want {
			t.Errorf("%+v: %s, want %s", c.f, got, c.want)
		}
	}
}

// Flow's "Stuck now" reads the configured per-stage limits (obs_stuck_<stage>_min), like the Board and the summary,
// not a fixed hour.
func TestObsFlowStuckUsesStageLimits(t *testing.T) {
	now := time.Now().UTC()
	at := func(minAgo int) string { return now.Add(-time.Duration(minAgo) * time.Minute).Format(time.RFC3339) }
	_, s, h := insightHandler(t,
		ev(at(40), "task.dispatched", "T-31", "G-1", "alpha", "", "", nil),
		ev(at(30), "gate.blocked", "T-31", "G-1", "alpha", "", "", nil),    // 30 min in gate
		ev(at(50), "task.dispatched", "T-32", "G-1", "alpha", "", "", nil), // 50 min building
	)
	stuck := func() (string, FlowPage) {
		t.Helper()
		_, body := obsGet(t, h, "/flow")
		_, api := obsGet(t, h, "/api/obs/flow")
		var v struct {
			Flow FlowPage `json:"flow"`
		}
		if err := json.Unmarshal([]byte(api), &v); err != nil {
			t.Fatal(err)
		}
		return obsFlowSection(t, body, "Stuck now"), v.Flow
	}
	// defaults: gate 15 min, dispatched 120 min. The old fixed hour listed neither run.
	sec, f := stuck()
	if !strings.Contains(sec, ">T-31</a>") || strings.Contains(sec, ">T-32</a>") || len(f.Stuck) != 1 || f.Stuck[0].Task != "T-31" {
		t.Errorf("default limits: want T-31 only:\n%s", sec)
	}
	if f.StuckMin["gate"] != 15 || f.StuckMin["dispatched"] != 120 || !strings.Contains(sec, "gate 15m") {
		t.Errorf("default limits shown: %v\n%s", f.StuckMin, sec)
	}
	// a longer gate limit and a shorter building one swap the classification
	_ = s.SetCfg("obs_stuck_gate_min", "60")
	_ = s.SetCfg("obs_stuck_dispatched_min", "45")
	sec, f = stuck()
	if strings.Contains(sec, ">T-31</a>") || !strings.Contains(sec, ">T-32</a>") || len(f.Stuck) != 1 || f.Stuck[0].Task != "T-32" {
		t.Errorf("configured limits: want T-32 only:\n%s", sec)
	}
	if f.StuckMin["gate"] != 60 || f.StuckMin["dispatched"] != 45 || !strings.Contains(sec, "gate 1h 00m") || !strings.Contains(sec, "dispatched 45m") {
		t.Errorf("configured limits shown: %v\n%s", f.StuckMin, sec)
	}
	if strings.Contains(sec, "1h0m0s") {
		t.Error("the fixed hour is still named")
	}
}

// On a factory that also serves All factories, the shell's counts are this factory's and the hub's are over every
// factory. The shell labels both scopes, so the two numbers do not read as a contradiction.
func TestObsAllFactoriesLabelsScope(t *testing.T) {
	t.Parallel()
	r, s := summaryRunner(t)
	peer := peerServer(t, "Pilot", nil, func(sum *Summary) {
		sum.Machines = append(sum.Machines, SummaryMachine{Name: "n", Label: "Bench 2"}, SummaryMachine{Name: "o", Label: "Bench 3"})
		sum.NeedsCount = 4
	})
	_ = s.SetCfg("obs_peers", peer.URL)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	h.(*obsServer).hub.quiet = true // the rail starts no ask in this test
	sum, _ := getSummary(t, r)
	local, localNeeds := len(sum.Machines), sum.NeedsCount
	if local == 0 || localNeeds == 0 {
		t.Fatalf("fixture: %d machines, %d needs", local, localNeeds)
	}
	_, _ = obsGet(t, h, "/all") // the page never waits for a peer: it asks in the background
	h.(*obsServer).hub.wait()
	_, body := obsGet(t, h, "/all")
	all := local + 3
	mach := shellSection(t, body, `<section class="mach"`, "</section>")
	want := `<p class="legend">this factory: ` + plural(local, "machine", "machines") + ` · all factories: ` + plural(all, "machine", "machines") + `</p>`
	if !strings.Contains(mach, want) {
		t.Errorf("the rail's machines do not say their scope, want %s:\n%s", want, mach)
	}
	top := shellSection(t, body, `<header class="top">`, "</header>")
	if strings.Contains(top, `class="you"`) || strings.Contains(top, "waiting in this factory") {
		t.Error("fleet attention must appear once in the overview, not repeat in the header")
	}
	_, board := obsGet(t, h, "/board?project=www")
	top = shellSection(t, board, `<header class="top">`, "</header>")
	if strings.Count(top, `class="you"`) != 1 || !strings.Contains(top, waitsLine(localNeeds)+" in all projects</a>") || strings.Contains(top, "waiting in this factory") {
		t.Errorf("the secondary header needs one factory-wide attention link: %s", top)
	}
	if !strings.Contains(body, fmt.Sprintf(`<p class="summary">%d need you, over 2 factories.`, localNeeds+4)) {
		t.Error("fleet attention total must stay in the fleet overview with its scope")
	}
	// the hub table's per-factory machine counts add up to the labelled total
	sumRows := 0
	for _, m := range regexp.MustCompile(`/machines">(\d+)</a>`).FindAllStringSubmatch(body, -1) {
		n := 0
		for _, c := range m[1] {
			n = n*10 + int(c-'0')
		}
		sumRows += n
	}
	if sumRows != all {
		t.Errorf("hub rows add up to %d machines, the rail says %d", sumRows, all)
	}
	// a factory with no hub says nothing about scope
	quiet, _ := summaryRunner(t)
	hq, err := quiet.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	if _, b := obsGet(t, hq, "/machines"); strings.Contains(b, "all factories:") || strings.Contains(b, "in all factories") {
		t.Error("a factory without a hub labels a hub scope")
	}
}

// The key store keeps saving secrets, but no runner reads them yet: the page says so on every stored row, in a line
// that shows whether or not anything is stored, and in the flash after a save.
func TestSettingsKeysSayNothingReadsStoredSecrets(t *testing.T) {
	useFileStore(t)
	c := newConsoleRig(t)
	sess := c.login()
	csrf := csrfToken(sess)
	g := c.do("GET", "/settings/keys", nil, sess, nil)
	if !strings.Contains(g.Body.String(), "No runner reads stored secrets yet, so saving one here has no effect until a feature uses it.") {
		t.Errorf("the empty store does not say nothing reads it:\n%s", g.Body.String())
	}
	w := c.post("/settings/keys", url.Values{"csrf": {csrf}, "op": {"set"}, "name": {"GH_TOKEN"}, "value": {"x-test-value"}}, sess)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("set: %d", w.Code)
	}
	body := c.do("GET", "/settings/keys", nil, sess, nil).Body.String()
	for _, want := range []string{
		`<p class="note" id="k-readers">No runner reads stored secrets yet, so saving one here has no effect until a feature uses it.`,
		"A name such as GH_TOKEN does not set that variable",
		`<th scope="col">Read by</th>`,
		`<th scope="row"><code>GH_TOKEN</code></th><td>nothing reads it yet: saving it has no effect</td>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the keys page lacks %s", want)
		}
	}
	// the flash the save set says it too
	req := httptest.NewRequest("GET", "/settings/keys", nil)
	for _, ck := range w.Result().Cookies() {
		req.AddCookie(ck)
	}
	if msg, bad := takeMoreFlash(httptest.NewRecorder(), req); bad || !strings.Contains(msg, "Nothing reads it yet, so it has no effect") {
		t.Errorf("the saved flash: %q", msg)
	}
}

// The page's "nothing reads it" is true only while no runtime code calls SecretGet. A feature that starts reading a
// stored secret must name itself in secretReaders, and this test then wants that list non-empty.
func TestSecretReadersMatchesSecretGetCallers(t *testing.T) {
	t.Parallel()
	var callers []string
	fset := token.NewFileSet()
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		af, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Name.Name == "SecretGet" {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					name := ""
					switch fn := call.Fun.(type) {
					case *ast.Ident:
						name = fn.Name
					case *ast.SelectorExpr:
						name = fn.Sel.Name
					}
					if name == "SecretGet" {
						callers = append(callers, f+":"+fd.Name.Name)
					}
				}
				return true
			})
		}
	}
	if len(callers) > 0 && len(secretReaders) == 0 {
		t.Errorf("SecretGet is called by %v, but the keys page still says nothing reads stored secrets: add the reader to secretReaders", callers)
	}
	if len(callers) == 0 && len(secretReaders) > 0 {
		t.Errorf("secretReaders names %v, but no code calls SecretGet", secretReaders)
	}
}
