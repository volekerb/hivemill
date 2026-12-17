package hm

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// `hivemill obs`: a dashboard, read-only without sign-in (the console under /settings and /act writes after
// `hivemill console login`, obs_console.go), on 127.0.0.1 unless --listen says otherwise. html/template pages and one embedded stylesheet, no script,
// nothing loaded from another origin. Rail: the factory's projects, the screens (Overview, Board, Spend, Flow, Machines, Limits) and the machines
// (obs_shell.go); the drill-down zoom (project -> goal -> task -> session) stays under Overview. Top bar: breadcrumb, what waits for the
// owner, the render time, the filters (project, time range, machine, harness), theme. JSON of every page: /api/obs/*.

//go:embed assets/obs
var obsFS embed.FS

// ObsAddr is the listen address of host and port.
func ObsAddr(host string, port int) string { return net.JoinHostPort(host, strconv.Itoa(port)) }

// ObsListen picks the bind host: --listen, else config obs_listen, else 127.0.0.1. It takes an IP literal or
// localhost, and warns on stderr when the host is not loopback.
func ObsListen(flagHost, cfgHost string, stderr io.Writer) (string, error) {
	host := strings.TrimSpace(or(strings.TrimSpace(flagHost), strings.TrimSpace(cfgHost)))
	if host == "" {
		host = "127.0.0.1"
	}
	if err := checkBindHost(host); err != nil {
		return "", err
	}
	if !loopbackHost(host) {
		fmt.Fprintf(stderr, "WARNING: hivemill obs listens on %s: anyone on that network can read the pages without sign-in; /settings and /act change settings only after 'hivemill console login'\n", host)
	}
	return host, nil
}

// checkBindHost refuses a host that is not an IP literal or localhost.
func checkBindHost(h string) error {
	if h != "localhost" && net.ParseIP(h) == nil {
		return fmt.Errorf("obs listens on an IP address or localhost, not %q", h)
	}
	return nil
}

// CheckLoopback refuses an address that is not a loopback address.
func CheckLoopback(addr string) error {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if h == "localhost" {
		return nil
	}
	if ip := net.ParseIP(h); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("obs binds loopback only, not %q", h)
	}
	return nil
}

type obsServer struct {
	r              *Runner
	tmpl           *template.Template
	mu             sync.Mutex
	priced         time.Time
	usage          map[string]SessUsage
	pricing        chan struct{}                                // the one background read, including cold startup
	readUsage      func([]string) (map[string]SessUsage, error) // nil uses local transcripts
	readTranscript func(string, string) *Transcript             // nil uses SessionTranscript
	priceAttempt   time.Time                                    // last attempt, including failures, for retry backoff
	priceFailed    bool
	usageGen       uint64 // bumped by every published scan, success or failure; a summary built before it is stale
	now            func() time.Time
	wide           bool // bound beyond loopback: an IP literal Host is answered too

	coreMu sync.Mutex
	coreAt time.Time // when hc was last asked
	core   string    // the last core name hc gave

	probeMu sync.Mutex
	probed  map[string]machineProbe // the Machines page's reading of each session machine
	self    MachineReadings         // this machine's swap, disk and load, and when they were read
	selfAt  time.Time

	terms termsCache // the owner terms of scrub_terms_file, by modification time (obs_redact.go)

	sumMu sync.Mutex
	sumAt time.Time
	sum   *Summary // the last /api/obs/v1/summary, served for summaryTTL
	// boards are the last boards per project filter, served for summaryTTL like the summary
	boardMu sync.Mutex
	boards  map[string]*Board
	capsWhy string // why dispatch is held, read at capsAt
	capsAt  time.Time
	mgate   gateCache // the Machines page's caps reading, kept a minute (obs_machines_v2.go)

	pollMu   sync.Mutex
	pollScan sync.Mutex           // one transcript scan at a time
	polls    map[string]*pollRead // the polling table per window and project

	hub *Hub // set when config obs_peers lists other factories
}

// coreTTL is how long one `hc server status` answer, a failure too, serves the page.
const coreTTL = 30 * time.Second

// coreName is Runner.knownCoreName asked at most once per coreTTL. A failed call keeps the last name hc gave, so this
// machine is not listed a second time under it.
func (s *obsServer) coreName() string {
	s.coreMu.Lock()
	defer s.coreMu.Unlock()
	if s.coreAt.IsZero() || s.now().Sub(s.coreAt) >= coreTTL {
		s.core = or(s.r.knownCoreName(), s.core)
		s.coreAt = s.now() // after the call: a hung hc can outlast coreTTL and must still be cached
	}
	return s.core
}

func (s *obsServer) load(f ObsFilter) (*Obs, []ObsSource, error) {
	o, _, srcs, err := s.loadModels(f, false)
	return o, srcs, err
}

// loadModels shares one event and usage read between a filtered page and its factory summary.
func (s *obsServer) loadModels(f ObsFilter, withSummary bool) (*Obs, *Obs, []ObsSource, error) {
	srcs := s.r.ObsSources(true)
	evs, sources, err := loadObs(srcs)
	if err != nil {
		return nil, nil, nil, err
	}
	me := s.r.Machine()
	usage, read := s.usages(obsUsageIDs(evs, me))
	o := BuildObs(evs, f, me, usage, s.now())
	o.UsageRead = read
	s.r.listMachines(o, sources, s.coreName)
	listed := srcs[:0]
	for i, src := range srcs {
		if src.Machine = sources[i]; src.Machine != "" { // "": the lines' own machines are listed instead
			listed = append(listed, src)
		}
	}
	full := o
	if withSummary && f != (ObsFilter{}) {
		full = BuildObs(evs, ObsFilter{}, me, usage, o.Now)
		full.UsageRead, full.Machines = read, o.Machines
	}
	if err := s.r.reconcileObs(o, full); err != nil {
		return nil, nil, nil, err
	}
	return o, full, listed, nil
}

// ObsHandler is the page. It answers GET and HEAD only, and only for a loopback Host (no DNS rebinding).
func (r *Runner) ObsHandler() (http.Handler, error) { return r.obsHandler(false) }

// obsHandler is ObsHandler; wide also answers a Host that is an IP literal (a DNS name stays refused).
func (r *Runner) obsHandler(wide bool) (http.Handler, error) {
	t, err := template.New("page.html").Funcs(obsFuncs).ParseFS(obsFS, "assets/obs/*.html")
	if err != nil {
		return nil, err
	}
	s := &obsServer{r: r, tmpl: t, now: time.Now, wide: wide}
	// A bad obs_peers entry is not fatal: the factory's own pages must still come up.
	if peers, err := ParsePeers(r.Store.Cfg("obs_peers")); err == nil && len(peers) > 0 {
		s.hub = NewHub(peers)
	}
	return s, nil
}

// obsSocket opens the listener for addr. An IPv4 literal gets "tcp4": on "tcp", Go turns 0.0.0.0 into a dual-stack
// socket that also accepts IPv6.
func obsSocket(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if err := checkBindHost(host); err != nil {
		return nil, err
	}
	network := "tcp"
	if net.ParseIP(host).To4() != nil {
		network = "tcp4"
	}
	return net.Listen(network, addr)
}

// ServeObs serves the page on addr (an IP address or localhost, with a port) until ctx ends.
func (r *Runner) ServeObs(ctx context.Context, addr string) error {
	return r.ServeObsReady(ctx, addr, nil)
}

// ServeObsReady reports the actual bound address before accepting requests.
// A reporting error closes the listener without leaving a background server.
func (r *Runner) ServeObsReady(ctx context.Context, addr string, ready func(string) error) error {
	h, err := r.obsHandler(CheckLoopback(addr) != nil)
	if err != nil {
		return err
	}
	t := &reqTracker{}
	t.watch = func(ctx context.Context) { r.restartOnNewBuild(ctx, time.Minute, t.idle) }
	return serveObsTracked(ctx, addr, h, ready, t)
}

// serveObs serves h on addr until ctx ends.
func serveObs(ctx context.Context, addr string, h http.Handler) error {
	return serveObsReady(ctx, addr, h, nil)
}

func serveObsReady(ctx context.Context, addr string, h http.Handler, ready func(string) error) error {
	return serveObsTracked(ctx, addr, h, ready, nil)
}

// serveObsTracked is serveObsReady that also counts the requests in flight and starts t.watch (nil t: neither).
func serveObsTracked(ctx context.Context, addr string, h http.Handler, ready func(string) error, t *reqTracker) error {
	l, err := obsSocket(addr)
	if err != nil {
		return err
	}
	defer l.Close()
	if ready != nil {
		if err := ready(l.Addr().String()); err != nil {
			return err
		}
	}
	if s, ok := h.(*obsServer); ok {
		s.warmUsages()
		go func() { _, _ = s.summary() }() // the first visitor usually finds it built
	}
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	if t != nil {
		srv.ConnState = t.connState
		go t.watch(ctx)
	}
	go func() {
		<-ctx.Done()
		sc, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sc)
	}()
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func loopbackHost(h string) bool {
	if x, _, err := net.SplitHostPort(h); err == nil {
		h = x
	}
	h = strings.Trim(h, "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ipHost reports whether a Host header names an IP literal, with or without a port.
func ipHost(h string) bool {
	if x, _, err := net.SplitHostPort(h); err == nil {
		h = x
	}
	return net.ParseIP(strings.Trim(h, "[]")) != nil
}

type crumb struct{ Label, Href string }

type sourceLine struct {
	ObsSource
	Last string
	// age of the newest event and of the pull, and whether each is past obsStaleAfter; empty when the row has no time
	LastAge, PulledAge     string `json:"-"`
	LastStale, PulledStale bool   `json:"-"`
	// the gate proofs the machine ran in the page's window, and their wall time (gate.proof_run)
	Proofs   int     `json:"proof_runs,omitempty"`
	ProofMin float64 `json:"proof_minutes,omitempty"`
}

type obsPage struct {
	Kind       string
	Section    string       // sidebar entry: now, spend, flow, machines, limits
	Theme      string       // light, dark or "" (follow the system); a choice is kept in a cookie (pageTheme)
	Console    *consoleView // a /settings page (obs_console.go)
	PFilter    string       // header project filter ("" = all)
	Projects   []string
	Sel        url.Values // the request query, for links that keep the page's selection
	UsageRead  ObsUsageRead
	NowPg      *NowPage
	SpendPg    *SpendPage
	FlowPg     *FlowPage
	MachPg     *MachinesPage
	BoardPg    *Board
	Waiting    int // /board: what waits for the owner under the page's project (ownerWaiting)
	LimitsPg   *Limits
	TasksPg    *TasksPage     // /tasks (obs_tasks.go)
	GoalsPg    *GoalsPage     // /goals (obs_goals.go)
	GoalPg     *GoalPage      // /goal?g= (obs_goals.go)
	QualityPg  *QualityPage   // /quality (obs_quality.go)
	ChangesPg  *ChangelogPage // /changelog (obs_changelog.go)
	Panel      *boardPanel    // the task opened beside the board (/board?t=<key>)
	HubPg      *HubPage
	HubOnly    bool   // a hub with no factory behind it: no factory pages to link
	HasHub     bool   // this server has the All factories page
	HubURL     string // another server's All factories page (config obs_hub_url)
	Label      string // this factory's display name (config obs_label)
	Title      string
	Crumbs     []crumb
	F          ObsFilter
	Range      obsDateRange
	RangeErr   string
	Days       int
	Machines   []string
	Harnesses  []string
	Now        string
	AsOf       time.Time // when the page's data was read: the shell's "As of" line
	Me         string
	Portfolio  []ProjectLine
	Sources    []sourceLine
	Project    string
	Goals      []GoalLine
	Goal       string
	GoalTitle  string
	Tasks      []*ObsTask
	Task       *ObsTask
	TaskTitle  string
	TermsNote  string // set when no terms file is configured: the pages say owner terms are not redacted
	Foreign    bool   // the task is from another machine's log: its title and prompt texts are not here
	OriginView *OriginEvidence
	Run        *RunView
	Head       *NowTop      // the Overview page's top, from the summary
	Decisions  *TaskActions // Task-local decisions and their recorded outcomes.
	HomePg     *HomePage    // Home's inbox, agents, usage and shipped (obs_home.go)
	Tab        string       // the Overview's open tab: needs, look, activity or results
	Rail       *obsRail     // the shell's rail and the top bar's count (obs_shell.go)
	Sessions   []*ObsSession
	Session    *ObsSession
	Transcript *Transcript // the session page's transcript
	Events     []Event
	AsksLocal  bool
	NotFound   string
	LoadErr    string // a failed load: the message the plain-text 500 used to carry

	Investigation *Investigation

	obs          *Obs
	snapshot     *Summary // one immutable summary shared by this page and its shell
	snapshotRead bool     // true also pins a failed/missing read from a special Settings loader
	reload       bool     // GET-only request to refresh an eligible cached snapshot
	path         string
}

// ResetQ is this page without the range, machine and harness filters. It keeps the project, the theme and the
// page's own selection (task, goal, session, grouping).
func (p *obsPage) ResetQ() string {
	v := url.Values{}
	for _, k := range append([]string{"project", "theme", "p", "g", "k", "s", "by", "tab", "status", "q", "show", "view", "stage", "step", "offset"}, insightKeys...) {
		if x := p.Sel.Get(k); x != "" {
			v.Set(k, x)
		}
	}
	if len(v) == 0 {
		return p.path
	}
	return p.path + "?" + v.Encode()
}

// Q is a link that keeps the filters: {{$.Q "/goal" "g" .Goal}}.
func (p *obsPage) Q(path string, kv ...string) string {
	v := url.Values{}
	if p.F.Machine != "" {
		v.Set("machine", p.F.Machine)
	}
	if p.F.Harness != "" {
		v.Set("harness", p.F.Harness)
	}
	if p.Range.From != "" {
		v.Set("from", p.Range.From)
	}
	if p.Range.To != "" {
		v.Set("to", p.Range.To)
	}
	if !p.Range.Custom() && (p.Days != 30 || p.Sel.Get("days") != "") {
		v.Set("days", strconv.Itoa(p.Days))
	}
	if p.PFilter != "" {
		v.Set("project", p.PFilter)
	}
	if p.Theme != "" {
		v.Set("theme", p.Theme)
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] == "days" {
			v.Del("from")
			v.Del("to")
		}
		v.Set(kv[i], kv[i+1])
	}
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

// ThemeQ is this page's own address with the theme switched, keeping the selection (p, g, k, s, by, t).
func (p *obsPage) ThemeQ(theme string) string {
	extra := []string{"theme", theme}
	for _, k := range append([]string{"p", "g", "k", "s", "by", "t", "tab", "status", "q", "show", "limit", "view", "stage", "step", "offset"}, insightKeys...) {
		if v := p.Sel.Get(k); v != "" {
			extra = append(extra, k, v)
		}
	}
	return p.Q(p.Path(), extra...)
}

// Ranges are the time ranges of the header (days), plus the current one.
func (p *obsPage) Ranges() []int {
	out := []int{7, 30, 90}
	if p.Range.Custom() || p.RangeErr != "" {
		return out
	}
	for _, d := range out {
		if d == p.Days {
			return out
		}
	}
	out = append(out, p.Days)
	sort.Ints(out)
	return out
}

// Path is the page's own path (the filter form's action).
func (p *obsPage) Path() string { return p.path }

// SessionsOf is the task's sessions (template helper).
func (p *obsPage) SessionsOf(t *ObsTask) []*ObsSession { return p.obs.TaskSessions(t) }

var obsFuncs = template.FuncMap{
	"usd":         usd,
	"dur":         dur,
	"spendGroups": func() []string { return SpendGroups },
	"fp":          fp,
	"short": func(s string) string {
		if len(s) > 8 {
			return s[:8]
		}
		return s
	},
	"tokens": func(n int64) string {
		switch {
		case n >= 1_000_000_000:
			return fmt.Sprintf("%.1fB", float64(n)/1e9)
		case n >= 1_000_000:
			return fmt.Sprintf("%.1fM", float64(n)/1e6)
		case n >= 1000:
			return fmt.Sprintf("%.0fk", float64(n)/1e3)
		}
		return strconv.FormatInt(n, 10)
	},
	"when": func(ts string) string {
		t := parseTS(ts)
		if t.IsZero() {
			return ts
		}
		return time.Unix(t.Unix(), 0).Format("2006-01-02 15:04") // local time
	},
	"summary":    eventSummary,
	"sub":        func(a, b int) int { return a - b },
	"boardLine":  boardLine,
	"needWord":   needWord,
	"waitsLine":  waitsLine,
	"memGB":      memGB,
	"boardShown": func() int { return boardShown },
	"doneLine":   doneLine,
	"emptyCol":   func(id string) string { return boardEmpty[id] },
	"causeName":  causeName,
	"groupName":  groupName,
	"holdsCard":  holdsCard,
	"prNum":      func(u string) string { return u[strings.LastIndex(u, "/")+1:] },
	"cardParts":  cardParts,
	"clock": func(ts string) string {
		t := parseTS(ts)
		if t.IsZero() {
			return ts
		}
		return time.Unix(t.Unix(), 0).Format("15:04") // local time
	},
	"traceID": TraceID,
	"plural":  plural,
	"took": func(start, end string) string { // how long a session ran; "" while it runs
		a, b := parseTS(start), parseTS(end)
		if a.IsZero() || b.IsZero() || b.Before(a) {
			return ""
		}
		return dur(int64(b.Sub(a).Seconds()))
	},
	"outcomeClass": func(o string) string {
		switch {
		case o == "merged":
			return "ok"
		case strings.HasPrefix(o, "FAIL"), o == "reverted":
			return "bad"
		case strings.HasPrefix(o, "held"):
			return "warn"
		}
		return ""
	},
	"peerHref": peerHref,
	"taskHref": taskHref,
	"needClass": func(kind string) string {
		switch kind {
		case "question", "held":
			return "warn"
		case "failed":
			return "bad"
		}
		return ""
	},
	"ago": func(ts string) string {
		t := parseTS(ts)
		if t.IsZero() || time.Since(t) < 0 {
			return "0s"
		}
		return dur(int64(time.Since(t).Seconds()))
	},
	"safeURL": func(s string) template.URL {
		if strings.HasPrefix(s, "https://") {
			return template.URL(s)
		}
		return ""
	},
}

// eventSummary is the event's data as k=v pairs, short.
func eventSummary(e Event) string {
	ks := make([]string, 0, len(e.Data))
	for k := range e.Data {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var parts []string
	for _, k := range ks {
		var v string
		switch x := e.Data[k].(type) {
		case string:
			v = x
		default:
			b, _ := json.Marshal(x)
			v = string(b)
		}
		parts = append(parts, k+"="+truncate(v, 120))
	}
	if e.CostUSD != nil {
		parts = append([]string{fmt.Sprintf("cost=$%.2f", *e.CostUSD)}, parts...)
	}
	return truncate(strings.Join(parts, " "), 400)
}

// obsRoutes is every path obs answers, whatever the method. A new route goes here too: TestObsEveryRouteServes GETs
// each entry, and TestObsRouteListComplete holds against this list the paths the handlers switch on or compare with
// (req.URL.Path, path, p.path); it does not see a path matched some other way.
func obsRoutes() []string {
	out := []string{
		"/", "/now", "/all", "/board", "/tasks", "/task", "/goals", "/goal", "/project", "/session", "/spend", "/flow",
		"/quality", "/changelog", "/limits", "/machines",
		"/api/portfolio", "/api/obs/now", "/api/obs/spend", "/api/obs/flow", "/api/obs/quality", "/api/obs/changelog",
		"/api/obs/machines", "/api/obs/task", "/api/obs/v1/summary", "/api/obs/v1/limits", "/api/obs/v1/board",
		"/api/obs/v1/task", "/api/obs/v1/factories",
		"/settings", "/settings/", "/settings/login", "/settings/limits", "/settings/projects", "/settings/agents",
		"/settings/agents/session", "/settings/models", "/settings/review", "/settings/machines", "/settings/skills",
		"/settings/mcp", "/settings/search", "/settings/audit", "/settings/guardrails", "/settings/keys",
		"/settings/notifications", "/settings/theme", "/settings/logout",
		"/act/answer", "/act/approve", "/act/hold",
		"/assets/obs/app.css",
	}
	for name := range obsFonts {
		out = append(out, "/assets/obs/fonts/"+name)
	}
	sort.Strings(out)
	return out
}

// obsGuard sets the headers of every answer and refuses what obs never serves: a method that is not GET or HEAD (a
// POST only on the console's /settings/* and /act/*), and a Host that is not loopback (or, bound wide, an IP literal).
// false: the answer is written.
func obsGuard(w http.ResponseWriter, req *http.Request, wide bool) bool {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; font-src 'self'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	// same-origin, not no-referrer: under no-referrer a browser sends "Origin: null" with a form POST, and the
	// console's origin check (obs_console_auth.go) needs the real one. Nothing is sent to another origin.
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	if req.URL.Path == "/api/obs/task" && req.Method != http.MethodGet {
		h.Set("Allow", "GET")
		http.Error(w, "read-only", http.StatusMethodNotAllowed)
		return false
	}
	if req.Method == http.MethodPost && isConsolePath(req.URL.Path) {
		// the console (obs_console.go) checks the origin, the session and the form token itself
	} else if req.Method != http.MethodGet && req.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "read-only", http.StatusMethodNotAllowed)
		return false
	}
	if !loopbackHost(req.Host) && !(wide && ipHost(req.Host)) {
		http.Error(w, "host refused", http.StatusForbidden)
		return false
	}
	return true
}

func serveObsCSS(w http.ResponseWriter, req *http.Request) {
	b, err := obsFS.ReadFile("assets/obs/app.css")
	if err != nil {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	if req.Method == http.MethodGet {
		_, _ = w.Write(b)
	}
}

// obsFonts are the bundled font files (assets/obs/fonts), by the name in their address.
var obsFonts = map[string]bool{"inter-latin-var.woff2": true, "jetbrains-mono-latin-400.woff2": true, "jetbrains-mono-latin-500.woff2": true}

// serveObsAsset answers the stylesheet and the bundled fonts; false: the path is not an asset. A font's address in
// app.css carries the start of the file's hash, so a font alone may be cached, for a year.
func serveObsAsset(w http.ResponseWriter, req *http.Request) bool {
	name, font := strings.CutPrefix(req.URL.Path, "/assets/obs/fonts/")
	switch {
	case req.URL.Path == "/assets/obs/app.css":
		serveObsCSS(w, req)
	case font && obsFonts[name]:
		b, err := obsFS.ReadFile("assets/obs/fonts/" + name)
		if err != nil {
			http.NotFound(w, req)
			return true
		}
		w.Header().Set("Content-Type", "font/woff2")
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		w.Header().Set("Cache-Control", "max-age=31536000, immutable")
		if req.Method == http.MethodGet {
			_, _ = w.Write(b)
		}
	default:
		return false
	}
	return true
}

// renderObs writes one page of the shell.
func renderObs(w http.ResponseWriter, req *http.Request, t *template.Template, p *obsPage, code int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if req.Method == http.MethodHead {
		return
	}
	p.includeRead(parseTS(p.UsageRead.At))
	if p.AsOf.IsZero() {
		p.AsOf = time.Now()
	}
	if err := t.Execute(w, p); err != nil {
		fmt.Fprintf(w, "<p>render: %s</p>", template.HTMLEscapeString(err.Error()))
	}
}

// loadFail answers a page whose data did not load: the shell with the status 500, the same "obs: <err>" text the
// plain answer had, and a way out. A JSON route keeps the plain text, and so does a shell that cannot render, so a
// render failure is never hidden behind a half page.
func (s *obsServer) loadFail(w http.ResponseWriter, req *http.Request, err error) {
	msg := "obs: " + err.Error()
	if strings.HasPrefix(req.URL.Path, "/api/") {
		http.Error(w, msg, http.StatusInternalServerError)
		return
	}
	q := req.URL.Query()
	p := &obsPage{Days: 30, Now: s.now().Format("2006-01-02 15:04 MST"), AsOf: s.now(), Me: s.r.Machine(), path: req.URL.Path,
		Section: "now", Kind: "error", Title: "Error", LoadErr: msg, Sel: q, HasHub: s.hub != nil,
		Label: strings.TrimSpace(s.r.Store.Cfg("obs_label"))}
	p.Theme = pageTheme(w, req)
	p.Crumbs = []crumb{{"now", p.Q("/")}}
	p.Rail = s.rail(p)
	var buf bytes.Buffer
	if xerr := s.tmpl.Execute(&buf, p); xerr != nil {
		http.Error(w, msg, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	if req.Method != http.MethodHead {
		_, _ = w.Write(buf.Bytes())
	}
}

// redactSources drops what another machine has no use for: where the logs lie on disk and where they were pulled
// from. A pulled source keeps the word "pulled", so the page still tells it from a session machine.
func redactSources(srcs []ObsSource) {
	for i := range srcs {
		if srcs[i].Path != "" && !srcs[i].Own {
			srcs[i].Path = "pulled"
		} else {
			srcs[i].Path = ""
		}
		srcs[i].From = ""
	}
}

func (s *obsServer) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if !obsGuard(w, req, s.wide) {
		return
	}
	if serveObsAsset(w, req) {
		return
	}
	if isConsolePath(req.URL.Path) {
		s.console(w, req)
		return
	}
	jsonOut := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch req.URL.Path { // answers that need no page model
	case "/api/obs/v1/summary":
		sum, err := s.summary()
		if err != nil {
			http.Error(w, "obs: "+err.Error(), http.StatusInternalServerError)
			return
		}
		jsonOut(sum)
		return
	case "/api/obs/v1/limits":
		sum, _ := s.summary() // without it the limits still list; only the "now" readings are missing
		jsonOut(s.limits(sum))
		return
	case "/api/obs/v1/board", "/api/obs/v1/task":
		o, _, err := s.load(ObsFilter{})
		if err != nil {
			http.Error(w, "obs: "+err.Error(), http.StatusInternalServerError)
			return
		}
		if req.URL.Path == "/api/obs/v1/board" {
			jsonOut(s.board(o, req.URL.Query().Get("project")))
			return
		}
		t := o.Tasks[req.URL.Query().Get("k")]
		if t == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "no task " + req.URL.Query().Get("k")})
			return
		}
		jsonOut(s.redactor().trace(s.traceV1(o, t)))
		return
	case "/api/obs/v1/factories":
		if s.hub == nil {
			break
		}
		sum, err := s.summary()
		if err != nil {
			http.Error(w, "obs: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeFactories(w, s.hub.Factories(req.Context(), sum), s.now())
		return
	}
	q := obsReadingQuery(req)
	f := ObsFilter{Machine: q.Get("machine"), Harness: q.Get("harness")}
	days, _ := strconv.Atoi(q.Get("days"))
	if days <= 0 || days > 3650 {
		days = 30
	}
	rng, rangeErr := parseObsRange(q)
	if rangePage(req.URL.Path) && rangeErr == nil && rng.Custom() {
		days = rng.days()
	}
	o, full, srcs, err := s.loadModels(f, !strings.HasPrefix(req.URL.Path, "/api/"))
	if err != nil {
		s.loadFail(w, req, err)
		return
	}
	if s.wide {
		redactSources(srcs)
	}
	p := &obsPage{F: f, Days: days, Machines: o.Machines, Harnesses: o.Harnesses, Now: o.Now.Format("2006-01-02 15:04 MST"), AsOf: o.Now,
		Me: s.r.Machine(), obs: o, UsageRead: o.UsageRead, path: req.URL.Path, Section: "now", PFilter: q.Get("project"), Sel: q,
		HasHub: s.hub != nil, Label: strings.TrimSpace(s.r.Store.Cfg("obs_label"))}
	if hu := strings.TrimSpace(s.r.Store.Cfg("obs_hub_url")); !p.HasHub && (strings.HasPrefix(hu, "http://") || strings.HasPrefix(hu, "https://")) {
		p.HubURL = strings.TrimRight(hu, "/") + "/all"
	}
	if !strings.HasPrefix(req.URL.Path, "/api/") {
		p.snapshot = s.summaryFromReload(full, srcs, obsReloadRequested(req))
	}
	p.Range = rng
	if rangePage(req.URL.Path) {
		o.dateRange = rng
		if rangeErr != nil {
			p.RangeErr = rangeErr.Error()
			if strings.HasPrefix(req.URL.Path, "/api/") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": p.RangeErr})
				return
			}
		}
	}
	p.Theme = pageTheme(w, req)
	pset := map[string]bool{}
	for _, t := range o.Tasks {
		pset[or(t.Project, NoProject)] = true
	}
	p.Projects = setKeys(pset)
	if p.PFilter != "" && !pset[p.PFilter] {
		p.Projects = append(p.Projects, p.PFilter)
	}
	p.Crumbs = []crumb{{"now", p.Q("/")}}
	code := http.StatusOK
	if p.RangeErr != "" {
		p.Kind, p.Section, p.Title = "range-error", strings.TrimPrefix(p.path, "/"), map[string]string{"/spend": "Spend & tokens", "/flow": "Flow", "/quality": "Quality", "/changelog": "Changelog", "/tasks": "Tasks"}[p.path]
		p.Rail = s.rail(p)
		renderObs(w, req, s.tmpl, p, http.StatusBadRequest)
		return
	}
	switch req.URL.Path {
	case "/all":
		if s.hub == nil {
			p.Kind, p.NotFound, code = "missing", "no page /all (set obs_peers to list other factories)", http.StatusNotFound
			break
		}
		sum, err := s.pageSummary(p)
		if err != nil {
			s.loadFail(w, req, err)
			return
		}
		p.Kind, p.Section, p.Title = "hub", "hub", "All factories"
		p.HubPg = BuildHubPage(s.hub.Current(sum)) // never waits for a peer: the last answers, with their age
	case "/spend", "/api/obs/spend":
		p.Kind, p.Section, p.Title = "spend", "spend", "Spend & tokens"
		p.SpendPg = o.BuildSpend(days, p.PFilter, q.Get("by"))
		if !o.UsageRead.Pending() {
			p.SpendPg.Banners = p.SpendPg.pollingBanners(cfgInt(s.r.Store, "obs_banner_polling_pct"))
		}
		p.SpendPg.Limits, p.SpendPg.Waste = s.r.spendLimits(o, p.PFilter), s.r.spendWaste(o.Now)
		s.spendTitles(p.SpendPg)
		if f.onMachine(s.r.Machine()) && (f.Harness == "" || f.Harness == Harness) {
			since := o.rangeStart(days)
			if o.dateRange.Custom() {
				since = o.dateRange.start
			}
			p.SpendPg.Polling, p.SpendPg.PollingNote = s.pollingByToolRange(since, o.dateRange.end, p.PFilter)
		} else {
			p.SpendPg.PollingNote = "Only this machine's Claude Code transcripts are read: not shown for this filter."
		}
		if req.URL.Path == "/api/obs/spend" {
			jsonOut(map[string]any{"now": o.Now, "filter": f, "project": p.PFilter, "range": p.Range, "spend": p.SpendPg, "usage_read": o.UsageRead})
			return
		}
	case "/flow", "/api/obs/flow":
		p.Kind, p.Section, p.Title = "flow", "flow", "Flow"
		p.FlowPg = o.BuildFlowLimits(days, p.PFilter, StuckLimits(s.r.Store))
		p.FlowPg.Banners = p.FlowPg.roundsBanners(cfgInt(s.r.Store, "obs_banner_rounds_pct"))
		p.FlowPg.Banners = append(p.FlowPg.Banners, p.FlowPg.stageBanners(cfgInt(s.r.Store, "obs_banner_stage_pct"))...)
		if req.URL.Path == "/api/obs/flow" {
			jsonOut(map[string]any{"now": o.Now, "filter": f, "project": p.PFilter, "range": p.Range, "flow": p.FlowPg})
			return
		}
	case "/quality", "/changelog", "/api/obs/quality", "/api/obs/changelog":
		if v := s.insightsPage(p, o, req.URL.Path); v != nil {
			jsonOut(v)
			return
		}
	case "/board":
		p.Kind, p.Section, p.Title = "board", "board", "Board"
		p.BoardPg = s.boardReload(o, p.PFilter, obsReloadRequested(req))
		p.includeRead(p.BoardPg.Now, p.BoardPg.readAt)
		if sum, err := s.pageSummary(p); err == nil { // the same reading the header counts
			p.Waiting = sum.waiting(p.PFilter)
		}
		if key := q.Get("t"); key != "" {
			p.Panel = s.boardPanel(o, key)
		}
	case "/limits":
		p.Kind, p.Section, p.Title = "limits", "limits", "Limits"
		sum, _ := s.pageSummary(p) // without it the settings still list; only the readings are missing
		p.LimitsPg = s.limits(sum)
	case "/machines", "/api/obs/machines":
		p.Kind, p.Section, p.Title = "machines", "machines", "Machines"
		p.MachPg = s.machinesView(o, p)
		if req.URL.Path == "/api/obs/machines" {
			jsonOut(map[string]any{"now": o.Now, "cap": p.MachPg.Cap, "machines": p.MachPg.Cards})
			return
		}
	case "/", "/now", "/api/obs/now", "/api/portfolio":
		p.Kind, p.Title, p.Tab = "now", "Home", overviewTab(q.Get("tab"))
		asks, ok := s.r.OpenAsks()
		p.AsksLocal = ok
		p.NowPg = o.BuildNow(days, p.PFilter, p.Me, o.OpenAsks(p.Me, asks, ok), ok, srcs)
		p.Portfolio = p.NowPg.Portfolio
		for i, x := range p.NowPg.Running {
			if t := o.Tasks[x.Key]; t != nil && t.Origin == p.Me {
				if row, err := s.r.Store.Task(x.Task); err == nil && row != nil {
					p.NowPg.Running[i].Title = row.Title
				}
			}
		}
		if (req.URL.Path == "/" || req.URL.Path == "/now") && f == (ObsFilter{}) {
			p.Head = nowTop(p.snapshot, p.PFilter) // the page's own load: home and the rail then find it cached
		}
		for _, src := range srcs {
			p.Sources = append(p.Sources, sourceLine{ObsSource: src, Last: o.LastSeen[src.Machine]})
		}
		if req.URL.Path == "/api/obs/now" {
			jsonOut(map[string]any{"now": o.Now, "filter": f, "project": p.PFilter, "days": days, "page": p.NowPg, "usage_read": o.UsageRead})
			return
		}
		if req.URL.Path == "/api/portfolio" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"now": o.Now, "filter": f, "days": days, "projects": p.Portfolio,
				"machines": o.Machines, "harnesses": o.Harnesses, "sources": p.Sources, "open_asks_local_only": true, "usage_read": o.UsageRead})
			return
		}
		s.home(w, req, p, o)
	case "/project":
		p.Kind, p.Project = "project", q.Get("p")
		p.Title = "Project " + p.Project
		p.Crumbs = append(p.Crumbs, crumb{p.Project, ""})
		for _, g := range o.Goals(projectKey(p.Project)) {
			if g.origins[p.Me] { // goal ids are per factory DB: only a goal this machine ran has its title here
				g.Title = s.goalTitle(g.Goal)
			}
			p.Goals = append(p.Goals, g)
		}
	case "/tasks":
		p.Kind, p.Section, p.Title = "tasks", "tasks", "Tasks"
		p.TasksPg = s.tasksPage(o, p, q)
	case "/goals":
		p.Kind, p.Section, p.Title = "goals", "goals", "Goals"
		p.GoalsPg = s.goalsPage(o, p, q)
	case "/goal":
		p.Kind, p.Section = "goals", "goals"
		var ok bool
		if code, ok = s.goalPage(w, req, o, p, q); !ok {
			return
		}
	case "/task":
		p.Kind, p.Section = "task", "tasks"
		p.Task = o.Tasks[q.Get("k")]
		if p.Task == nil {
			p.NotFound, code = "no task "+q.Get("k")+" (with these filters)", http.StatusNotFound
			break
		}
		t := p.Task
		p.Title = "Task " + t.Task
		p.Foreign = t.Origin != s.r.Machine()
		if !p.Foreign {
			if x, err := s.r.Store.Task(t.Task); err == nil && x != nil {
				p.TaskTitle = s.redactor().title(x.Title)
			}
			p.GoalTitle = s.goalTitle(t.Goal)
		}
		p.Sessions, p.Events = o.TaskSessions(t), t.Events
		rd := s.redactor()
		p.TermsNote = rd.notice()
		trace := rd.trace(s.traceV1(o, t))
		p.Run = runViewLimits(trace, o.Now, StuckLimits(s.r.Store))
		p.Run.Facts = taskFacts(t, p.Run, p.Sessions)
		s.taskActions(w, req, p)
		s.originEvidence(req, p)
		// Investigate is a task's default view; the long page is view=history.
		if !p.TaskHistory() {
			p.Investigation = buildInvestigation(p, trace, o.Now)
		}
		p.Crumbs = append(p.Crumbs, crumb{or(t.Project, NoProject), p.Q("/project", "p", or(t.Project, NoProject))},
			crumb{or(t.Goal, "(no goal)"), p.Q("/goal", "g", t.Goal, "p", or(t.Project, NoProject))}, crumb{t.Task + " @" + t.Machine, ""})
	case "/api/obs/task":
		t := o.Tasks[q.Get("k")]
		if t == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "no task " + q.Get("k") + " (with these filters)"})
			return
		}
		trace := buildTrace(t)
		trace.UsageRead = o.UsageRead
		jsonOut(trace)
		return
	case "/session":
		p.Kind, p.Section = "session", "tasks"
		p.Session = o.Sessions[q.Get("s")]
		if p.Session == nil {
			p.NotFound, code = "no session "+q.Get("s")+" (with these filters)", http.StatusNotFound
			break
		}
		x := p.Session
		if x.OriginConflict {
			p.Title = "Session " + x.ID
			p.Session = nil
			p.NotFound, code = "This session ID exists on two factories; open it from its own factory", http.StatusConflict
			break
		}
		p.Title, p.Events = "Session "+x.ID, x.Events
		rd := s.redactor()
		p.TermsNote = rd.notice()
		p.Foreign = x.Origin != s.r.Machine()
		if p.Foreign {
			p.Transcript = &Transcript{Missing: foreignTranscriptNote}
		} else {
			read := s.readTranscript
			if read == nil {
				read = SessionTranscript
			}
			p.Transcript = rd.transcript(read(s.r.Env.UserHome, x.ID))
		}
		if t := o.Tasks[x.TaskKey]; t != nil {
			p.Task = t
			p.Crumbs = append(p.Crumbs, crumb{or(t.Project, NoProject), p.Q("/project", "p", or(t.Project, NoProject))},
				crumb{or(t.Goal, "(no goal)"), p.Q("/goal", "g", t.Goal, "p", or(t.Project, NoProject))},
				crumb{t.Task + " @" + t.Machine, p.Q("/task", "k", t.Key)})
		}
		p.Crumbs = append(p.Crumbs, crumb{"session " + x.ID, ""})
		s.originEvidence(req, p)
	default:
		p.Kind, p.NotFound, code = "missing", "no page "+req.URL.Path, http.StatusNotFound
	}
	p.Rail = s.rail(p)
	renderObs(w, req, s.tmpl, p, code)
}

// projectKey maps the page's label for tasks without a project back to "".
func projectKey(p string) string {
	if p == NoProject {
		return ""
	}
	return p
}

// OpenAsks counts this machine's open owner questions per project from its DB (pulled machines: Obs.OpenAsks).
func (r *Runner) OpenAsks() (map[string]int, bool) {
	sq, err := r.sq()
	if err != nil {
		return nil, false
	}
	asks, err := sq.Asks("open")
	if err != nil {
		return nil, false
	}
	out := map[string]int{}
	for _, a := range asks {
		out[a.Project]++
	}
	return out, true
}

func (s *obsServer) goalTitle(id string) string {
	if id == "" {
		return ""
	}
	sq, err := s.r.sq()
	if err != nil {
		return ""
	}
	if g, err := sq.Goal(id); err == nil && g != nil {
		return g.Title
	}
	return ""
}

// spendTitles gives the Spend rows their goal or task titles with one query. Goal and task ids are per factory DB, so
// only a row whose tasks this machine logged gets a title.
func (s *obsServer) spendTitles(p *SpendPage) {
	sq, err := s.r.sq()
	if err != nil || p.By != "goal" && p.By != "task" {
		return
	}
	titles, me := map[string]string{}, s.r.Machine()
	if p.By == "goal" {
		goals, _ := sq.Goals("")
		for _, g := range goals {
			titles[g.ID] = g.Title
		}
	} else {
		tasks, _ := sq.Tasks("", "")
		for _, t := range tasks {
			titles[t.ID] = t.Title
		}
	}
	for i, r := range p.Rows {
		if r.origins[me] {
			p.Rows[i].Title = titles[or(r.GoalID, r.taskID)]
		}
	}
}
