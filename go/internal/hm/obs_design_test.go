package hm

import (
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tokens of docs/design/obs-ui.md, each set in the light and the dark theme.
var obsDocTokens = []string{"--bg", "--panel", "--head", "--rail", "--col", "--card", "--sel", "--line2", "--honey-bg", "--fg", "--muted", "--line", "--edge",
	"--honey", "--honey-fg", "--ok", "--warn", "--bad", "--ok-bg", "--warn-bg", "--bad-bg", "--s0", "--s1", "--s2", "--lift", "--blue", "--blue-fg"}

const obsCSP = "default-src 'none'; style-src 'self'; font-src 'self'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

// obsShellPages are the pages the shell tests walk: the top sections, a drill-down and a not-found page.
var obsShellPages = []string{"/", "/board", "/spend", "/flow", "/machines", "/limits", "/project?p=demo-app", "/nope"}

// obsFixtureHandler serves testdata/obs_fixture: box-a's log and the log pulled from box-b, with the dates moved so
// the newest day is yesterday and the fixture falls in the page's window (as ci/obs_screens.sh does).
func obsFixtureHandler(t *testing.T) http.Handler {
	t.Helper()
	h, _ := obsFixture(t)
	return h
}

// obsFixture is obsFixtureHandler and its runner, for a test that adds files beside the logs (usage, waste.json).
func obsFixture(t *testing.T) (http.Handler, *Runner) {
	t.Helper()
	r, _ := testRunner(t, "")
	emptyObsTranscripts(t, r)
	r.Log.Machine = "box-a"
	day := regexp.MustCompile(`("ts":")(\d{4}-\d\d-\d\d)`)
	texts := map[string]string{}
	var newest time.Time
	for _, name := range []string{"events.jsonl", filepath.Join("box-b", "events.jsonl")} {
		b, err := os.ReadFile(filepath.Join("testdata", "obs_fixture", name))
		if err != nil {
			t.Fatal(err)
		}
		texts[name] = string(b)
		for _, m := range day.FindAllStringSubmatch(string(b), -1) {
			if d, _ := time.Parse("2006-01-02", m[2]); d.After(newest) {
				newest = d
			}
		}
	}
	shift := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -1).Sub(newest)
	dst := map[string]string{"events.jsonl": r.Log.Path, filepath.Join("box-b", "events.jsonl"): filepath.Join(r.Env.ObsDir(), "box-b", "events.jsonl")}
	for name, text := range texts {
		moved := day.ReplaceAllStringFunc(text, func(s string) string {
			m := day.FindStringSubmatch(s)
			d, _ := time.Parse("2006-01-02", m[2])
			return m[1] + d.Add(shift).Format("2006-01-02")
		})
		if err := os.MkdirAll(filepath.Dir(dst[name]), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst[name], []byte(moved), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	return h, r
}

// obsThemes parses the stylesheet's light set (the first :root block) and its forced dark set ([data-theme="dark"]),
// and checks the system dark set (inside prefers-color-scheme: dark) equals the forced one.
func obsThemes(t *testing.T, css string) (light, dark map[string]string) {
	t.Helper()
	decl := regexp.MustCompile(`(--[a-z0-9-]+)\s*:\s*(#[0-9a-fA-F]{6})`)
	block := func(re string) map[string]string {
		m := regexp.MustCompile(re).FindStringSubmatch(css)
		if m == nil {
			t.Fatalf("stylesheet has no block %s", re)
		}
		set := map[string]string{}
		for _, d := range decl.FindAllStringSubmatch(m[1], -1) {
			set[d[1]] = strings.ToLower(d[2])
		}
		return set
	}
	light = block(`(?s):root\s*\{([^}]*)\}`)
	dark = block(`(?s):root\[data-theme="dark"\]\s*\{([^}]*)\}`)
	system := block(`(?s)@media \(prefers-color-scheme: dark\)\s*\{\s*:root:not\(\[data-theme="light"\]\)\s*\{([^}]*)\}`)
	for k, v := range dark {
		if system[k] != v {
			t.Errorf("system dark %s = %q, forced dark %q", k, system[k], v)
		}
	}
	return light, dark
}

func TestObsShellTokensBothThemes(t *testing.T) {
	h := obsFixtureHandler(t)
	_, css := obsGet(t, h, "/assets/obs/app.css")
	light, dark := obsThemes(t, css)
	for _, tok := range obsDocTokens {
		if light[tok] == "" || dark[tok] == "" {
			t.Errorf("token %s: light %q, dark %q", tok, light[tok], dark[tok])
		}
	}
	// The first series is honey. On graphite the accent is too light for a filled bar, so dark has its own deeper step.
	if light["--s0"] != light["--honey"] || dark["--s0"] == dark["--honey"] || dark["--s0"] == light["--s0"] {
		t.Error("--s0 is --honey in light and a step of its own in dark")
	}
	// The approved type scale starts at 11px (labels, table heads, mono), so the floor is 0.6875rem; the size tokens count.
	sizes := regexp.MustCompile(`(?:font-size|--t-[a-z]+|--mono-s)\s*:\s*([0-9.]+)(rem|px|em)?`).FindAllStringSubmatch(css, -1)
	if len(sizes) < 6 {
		t.Fatal("no font sizes in the stylesheet")
	}
	for _, m := range sizes {
		v, _ := strconv.ParseFloat(m[1], 64)
		if m[2] == "px" && v < 11 || m[2] != "px" && v < 0.6875 {
			t.Errorf("font size %s%s is below 0.6875rem / 11px", m[1], m[2])
		}
	}
	if regexp.MustCompile(`font\s*:\s*[0-9]`).MatchString(css) {
		t.Error("a font shorthand sets a size; use font-size")
	}
	// The bundled family leads each stack and the system faces stay behind it (the files: obs_fonts_test.go).
	for _, stack := range []string{`--sans:"Inter",-apple-system,BlinkMacSystemFont,"Segoe UI",system-ui,sans-serif;`,
		`--mono:"JetBrains Mono",ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;`} {
		if !strings.Contains(css, stack) {
			t.Errorf("the stack %s, with its system fallbacks", stack)
		}
	}
	// All motion sits inside prefers-reduced-motion: no-preference, and nothing that moves causes layout.
	still, moving, ok := strings.Cut(css, "@media (prefers-reduced-motion: no-preference) {")
	if !ok || strings.Count(css, "transition:") != 1 || !strings.Contains(moving, "@view-transition { navigation:auto; }") {
		t.Error("one transition and the view transition, inside prefers-reduced-motion: no-preference")
	}
	if regexp.MustCompile(`transition:|animation:|@view-transition`).MatchString(still) {
		t.Error("motion outside prefers-reduced-motion: no-preference")
	}
	layout := regexp.MustCompile(`\b(width|height|margin|padding|top|left|right|bottom|inset|all|font-size|gap)\b`)
	for _, m := range regexp.MustCompile(`transition:[^;]*|@keyframes[^@]*`).FindAllString(css, -1) {
		if bad := layout.FindString(m); bad != "" {
			t.Errorf("a transition or keyframe moves %s, which causes layout: %s", bad, m)
		}
	}
	if !strings.Contains(css, "outline:2px solid var(--honey-fg)") || !strings.Contains(css, "min-height:24px") {
		t.Error("2px honey focus outline and 24px targets")
	}
}

// obsLum is the WCAG relative luminance of a #rrggbb colour.
func obsLum(t *testing.T, hex string) float64 {
	t.Helper()
	if len(hex) != 7 {
		t.Fatalf("colour %q", hex)
	}
	l := 0.0
	for i, w := range []float64{0.2126, 0.7152, 0.0722} {
		n, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatalf("colour %q", hex)
		}
		c := float64(n) / 255
		if c <= 0.04045 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		l += w * c
	}
	return l
}

func obsContrast(t *testing.T, a, b string) float64 {
	x, y := obsLum(t, a), obsLum(t, b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

func TestObsShellContrastAA(t *testing.T) {
	h := obsFixtureHandler(t)
	_, css := obsGet(t, h, "/assets/obs/app.css")
	light, dark := obsThemes(t, css)
	for name, set := range map[string]map[string]string{"light": light, "dark": dark} {
		for _, fg := range []string{"--fg", "--muted", "--honey-fg", "--ok", "--warn", "--bad", "--blue-fg"} {
			// The state tints (--ok-bg, --warn-bg, --bad-bg) are the backgrounds of chips, flashes and the trouble banner.
			for _, bg := range []string{"--bg", "--panel", "--head", "--rail", "--col", "--card", "--sel", "--lift", "--honey-bg", "--ok-bg", "--warn-bg", "--bad-bg"} {
				if r := obsContrast(t, set[fg], set[bg]); r < 4.5 {
					t.Errorf("%s: %s on %s is %.2f:1, below 4.5", name, fg, bg, r)
				}
			}
		}
		if r := obsContrast(t, set["--edge"], set["--bg"]); r < 3 {
			t.Errorf("%s: --edge on --bg is %.2f:1, below 3", name, r)
		}
		// Blue marks what is on (the current tab, a focused field, a value set here): a non-text mark, 3:1 where it sits.
		// --lift and --head: the current option of a segmented control is a blue edge on --lift inside a --head track.
		for _, bg := range []string{"--bg", "--panel", "--head", "--sel", "--lift"} {
			if r := obsContrast(t, set["--blue"], set[bg]); r < 3 {
				t.Errorf("%s: --blue on %s is %.2f:1, below 3", name, bg, r)
			}
		}
	}
}

// The current option of a segmented control (theme, group by, settings tabs) is marked by more than its fill: a
// --raised fill is only about 1.2:1 on the track, so the option carries the --on (blue) edge, measured above.
func TestObsSegmentCurrentHasAVisibleEdge(t *testing.T) {
	h := obsFixtureHandler(t)
	_, css := obsGet(t, h, "/assets/obs/app.css")
	rule := regexp.MustCompile(`\.seg a\[aria-current\][^{]*\{([^}]*)\}`).FindStringSubmatch(css)
	if rule == nil || !strings.Contains(rule[1], "border-color:var(--on)") || !strings.Contains(rule[1], "background:var(--raised)") {
		t.Errorf("the current segment rule: %q, want a --raised fill with a var(--on) border", rule)
	}
}

// Every page has one look: the gutter and the page colours are set only in the base :root blocks (the palette, the
// scales and the width steps), never under a page class, so a class cannot outrank the 1200px and 900px steps or give
// one page its own background.
func TestObsOneLookOnlyBaseRootSetsGutterAndPage(t *testing.T) {
	h := obsFixtureHandler(t)
	_, css := obsGet(t, h, "/assets/obs/app.css")
	light, dark := obsThemes(t, css)
	if light["--bg"] != "#f6f7f8" || dark["--bg"] != "#18191c" {
		t.Errorf("--bg light %q, dark %q; want #f6f7f8 and #18191c", light["--bg"], dark["--bg"])
	}
	css = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
	base := map[string]bool{`:root`: true, `:root[data-theme="dark"]`: true, `:root:not([data-theme="light"])`: true}
	gut := 0
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		sel := strings.TrimSpace(m[1])
		for _, tok := range []string{"--gut", "--bg", "--rail", "--panel"} {
			if !regexp.MustCompile(regexp.QuoteMeta(tok) + `\s*:`).MatchString(m[2]) {
				continue
			}
			if tok == "--gut" {
				gut++
			}
			if !base[sel] {
				t.Errorf("%s is set under %q; only the base :root blocks may set it", tok, sel)
			}
		}
	}
	if gut < 3 {
		t.Errorf("--gut is set in %d :root blocks; want the base and the 1200px and 900px steps", gut)
	}
}

func TestObsShellNavCurrentAndSkipLink(t *testing.T) {
	h := obsFixtureHandler(t)
	current := regexp.MustCompile(`<a [^>]*aria-current="page"[^>]*>([^<]*)</a>`)
	freshness := regexp.MustCompile(`As of \d\d:\d\d:\d\d \(local\)`)
	crumb := regexp.MustCompile(`(?s)<div class="crumb">\s*<nav aria-label="Breadcrumb"><a href="/">This factory</a>.*?</nav>\s*<h1>[^<]+</h1>`)
	own := map[string]string{"/": "Home", "/board": "Board", "/spend": "Spend &amp; tokens", "/flow": "Flow", "/machines": "Machines", "/limits": "Settings"}
	for _, path := range obsShellPages {
		name := strings.Trim(strings.SplitN(path, "?", 2)[0], "/")
		if name == "" {
			name = "now"
		}
		t.Run(name, func(t *testing.T) {
			code, body := obsGet(t, h, path)
			if want := own[path]; want != "" {
				got := current.FindAllStringSubmatch(body, -1)
				if code != 200 || len(got) != 1 || got[0][1] != want || strings.Count(body, `aria-current="page"`) != 1 {
					t.Errorf("%s: %d, aria-current on %v, want only %s", path, code, got, want)
				}
			} else if strings.HasPrefix(path, "/project?") {
				if !strings.Contains(body, `class="on" aria-current="true">Work</a>`) || strings.Contains(body, `aria-current="page"`) {
					t.Errorf("%s: a project drill-down belongs to Work without claiming a top-level page", path)
				}
			} else if strings.Contains(body, "aria-current") {
				t.Errorf("%s: a not-found page has no current entry", path)
			}
			if !strings.Contains(body, `<a class="skip" href="#main">`) || !strings.Contains(body, `<main id="main"`) {
				t.Errorf("%s: no skip link to main", path)
			}
			if !crumb.MatchString(body) || strings.Count(body, "<main") != 1 {
				t.Errorf("%s: the top bar has the breadcrumb from the factory to the page's h1, in the one main", path)
			}
			if !freshness.MatchString(body) {
				t.Errorf("%s: no timestamp beside the reload action", path)
			}
			if strings.Contains(body, "loopback") {
				t.Errorf("%s: the footer still says loopback", path)
			}
		})
	}
	// Work: Investigate is the one current entry in investigate mode and on a
	// task by default; a task's long view is Full history.
	for path, want := range map[string]string{"/tasks": "Tasks", "/tasks?view=investigate": "Investigate",
		"/task?k=box-a%2FT-101": "Investigate", "/task?k=box-a%2FT-101&view=investigate": "Investigate",
		"/task?k=box-a%2FT-101&view=history": "Full history"} {
		code, body := obsGet(t, h, path)
		got := current.FindAllStringSubmatch(body, -1)
		if code != 200 || len(got) != 1 || got[0][1] != want || strings.Count(body, `aria-current="page"`) != 1 {
			t.Errorf("%s: %d, aria-current on %v, want only %s", path, code, got, want)
		}
	}
	code, body := obsGet(t, h, "/nope")
	if code != 404 || !strings.Contains(body, `<aside class="side">`) || !strings.Contains(body, `<p class="bad notfound">`) ||
		!strings.Contains(body, ">Back to Home</a>") {
		t.Errorf("/nope: %d, want the full shell with a --bad message and a link to Home\n%s", code, body)
	}
}

func TestObsShellReadOnlyNoScript(t *testing.T) {
	t.Parallel()
	h := obsFixtureHandler(t)
	for _, path := range obsShellPages {
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "127.0.0.1:7461"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		body := w.Body.String()
		if w.Code != 200 && w.Code != 404 || !strings.Contains(body, "<!doctype html>") {
			t.Errorf("GET %s: %d", path, w.Code)
		}
		if strings.Contains(strings.ToLower(body), "<script") || regexp.MustCompile(`\sstyle=`).MatchString(body) {
			t.Errorf("%s: a script tag or a style attribute", path)
		}
		if got := w.Header().Get("Content-Security-Policy"); got != obsCSP {
			t.Errorf("%s: CSP %q", path, got)
		}
		for _, method := range []string{"POST", "PUT", "DELETE"} {
			req := httptest.NewRequest(method, path, strings.NewReader("x=1"))
			req.Host = "127.0.0.1:7461"
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: %d, want 405", method, path, w.Code)
			}
		}
	}
}

// The console is the only write surface (docs/adr/0010-obs-console-writes.md): a POST is let through to its own checks
// only on /settings/* and /act/*, and every other route answers 405 for anything but GET and HEAD.
func TestObsWritesOnlyOnConsolePrefixes(t *testing.T) {
	h := obsFixtureHandler(t)
	post := func(method, path string) int {
		req := httptest.NewRequest(method, path, strings.NewReader("x=1"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://127.0.0.1:7461")
		req.Host = "127.0.0.1:7461"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	for _, path := range []string{"/settings/limits", "/settings/projects", "/act/x"} {
		if code := post("POST", path); code != http.StatusUnauthorized {
			t.Errorf("POST %s without a session: %d, want 401", path, code)
		}
		for _, m := range []string{"PUT", "DELETE", "PATCH"} {
			if code := post(m, path); code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s: %d, want 405", m, path, code)
			}
		}
	}
	for _, path := range append(obsShellPages, "/settingsx", "/actx", "/api/obs/v1/summary", "/api/settings/x", "/assets/obs/app.css") {
		if code := post("POST", path); code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d, want 405", path, code)
		}
	}
}

// obsRuleBodies is every declaration block whose selector list names sel exactly, inside a media block or not. The
// stylesheet repeats some selectors, so a rule is checked against all of them, not the first.
func obsRuleBodies(css, sel string) []string {
	css = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
	var out []string
	for _, m := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(css, -1) {
		for _, s := range obsSplitSelectors(m[1]) {
			if s == sel {
				out = append(out, m[2])
				break
			}
		}
	}
	return out
}

// obsSplitSelectors splits a selector list at its top-level commas, so :is(a, b) and :where(a, b) stay whole.
func obsSplitSelectors(list string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range list {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(list[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(list[start:]))
}

func obsRuleHas(css, sel, decl string) bool {
	for _, b := range obsRuleBodies(css, sel) {
		if strings.Contains(b, decl) {
			return true
		}
	}
	return false
}

// The selected item (current nav entry, target row, nav hover) has a fill of its own: equal to --head it could not be
// told from a button or a header band. Its contrast is held by TestObsShellContrastAA.
func TestObsSelectionHasItsOwnFill(t *testing.T) {
	h := obsFixtureHandler(t)
	_, css := obsGet(t, h, "/assets/obs/app.css")
	light, dark := obsThemes(t, css)
	for name, set := range map[string]map[string]string{"light": light, "dark": dark} {
		if set["--sel"] == set["--head"] {
			t.Errorf("%s: --sel is --head (%s); a selected item looks like a header surface", name, set["--sel"])
		}
	}
}

// At a phone's 390px nothing pushes the page wider than the screen: rows of actions wrap, a button and its label stay
// inside the row, data text (names, paths, URLs) breaks inside its box, value columns may shrink, and every table
// scrolls inside its own region.
func TestObsPhoneWidthRules(t *testing.T) {
	h := obsFixtureHandler(t)
	_, css := obsGet(t, h, "/assets/obs/app.css")
	for _, sel := range []string{".phead .acts", ".tpanel .pbar", ".hconfirm .acts", ".rows .foot", ".panel > .ph", ".frow .ctl",
		".fbar form", ".iact", ".hship .shh", ".home-work .shh", ".task .act", ".decision-controls", ".investigation-paging"} {
		if !obsRuleHas(css, sel, "flex-wrap:wrap") {
			t.Errorf("%s: a row of actions or a head must wrap (flex-wrap:wrap)", sel)
		}
	}
	for _, sel := range []string{"main", ".ibx > li", ".qtext", ".btn", ".side nav a", ".task"} {
		if !obsRuleHas(css, sel, "overflow-wrap:anywhere") {
			t.Errorf("%s: long data text must break inside its box (overflow-wrap:anywhere)", sel)
		}
	}
	for _, c := range [][2]string{
		{".btn", "max-width:100%"},
		{"pre", "overflow-x:auto"},
		{".scroll", "overflow-x:auto"},
		{"main", "min-width:0"},
		{".crumb h1", "min-width:0"},
		{".meter", "minmax(0,max-content)"},
		{".machine .meter", "minmax(0,max-content)"},
		{".mgrid.solo .meters", "minmax(min(100%,300px),1fr)"},
		{"dl.kv", "max-content minmax(0,1fr)"},
		{"html", "text-size-adjust:100%"},
	} {
		if !obsRuleHas(css, c[0], c[1]) {
			t.Errorf("%s: want %s", c[0], c[1])
		}
	}
	// Every table in a page template sits in a .scroll region, so a wide table scrolls in its box, not the page.
	files, err := filepath.Glob(filepath.Join("assets", "obs", "*.html"))
	if err != nil || len(files) == 0 {
		t.Fatalf("templates: %v", err)
	}
	wrapped := regexp.MustCompile(`class="[^"]*\bscroll\b[^"]*"[^>]*>\s*<table`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if n, w := strings.Count(string(b), "<table"), len(wrapped.FindAllString(string(b), -1)); n != w {
			t.Errorf("%s: %d tables, %d inside a .scroll region", f, n, w)
		}
	}
}

// Cards: stacked cards keep 16px between them without the .task class (at zero specificity, so .task's 24px still
// wins), and an h2 that opens a card is drawn exactly as the card's h3 head, so a template can raise the heading level
// without a visual change.
func TestObsCardStackAndH2Head(t *testing.T) {
	h := obsFixtureHandler(t)
	_, css := obsGet(t, h, "/assets/obs/app.css")
	for _, sel := range []string{":where(.card) + :where(.card)", ":where(.view) > :where(.card)"} {
		if !obsRuleHas(css, sel, "margin-top:var(--sp4)") {
			t.Errorf("stacked cards: want %s { margin-top:var(--sp4) }", sel)
		}
	}
	// The card head row (Insights): an h2 drawn as the card h3 head, a muted count and a link on the right.
	for _, c := range [][2]string{
		{".card-head", "flex-wrap:wrap"},
		{".card-head", "align-items:baseline"},
		{".card-head", "margin-bottom:var(--sp3)"},
		{".card-head h2", "margin:0"},
		{".card-head h2", "font-size:var(--t-m)"},
		{".card-head h2", "font-weight:600"},
		{".card-head .n", "color:var(--text-2)"},
		{".card-head .n", "font-variant-numeric:tabular-nums"},
		{".card-head a", "margin-left:auto"},
		{".card .scroll", "margin-inline:-8px"},
		{".scroll", "position:relative"},
		{":is(.card.sp-estimates, .card .sp-estimates) details.poll", "margin-inline:-24px"},
		{":is(.card.sp-estimates, .card .sp-estimates) details.poll", "margin-inline:-16px"},
	} {
		if !obsRuleHas(css, c[0], c[1]) {
			t.Errorf("%s: want %s", c[0], c[1])
		}
	}
	for _, d := range []string{"margin:0 0 16px", "font-size:var(--t-m)", "font-weight:600", "line-height:1.4"} {
		if !obsRuleHas(css, ".card > h2:first-child", d) {
			t.Errorf(".card > h2:first-child: want %s, as the card h3 head", d)
		}
	}
	if !obsRuleHas(css, ".card h3", "margin:0 0 16px") || !obsRuleHas(css, ".card h3", "font-size:var(--t-m)") {
		t.Error(".card h3: the head the h2 rule copies changed; update both")
	}
	if !obsRuleHas(css, ".side nav a", "overflow-wrap:anywhere") || !strings.Contains(css, "--nav-w:205px") {
		t.Error("the 205px sidebar wraps a long project name inside its entry")
	}
}
