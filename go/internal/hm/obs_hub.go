package hm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// The hub: one page and one JSON answer over several factories. It asks each peer's /api/obs/v1/summary, keeps the last
// good answer of each, and links into the peers' own pages. It has no database and no event log. A factory whose config
// lists obs_peers serves it at /all, itself first; `hivemill obs --hub --peers ...` serves it on a machine with no
// factory. Peer URLs come only from local config, never from a request. Design: docs/design/multi-factory.md.
//
// A page never waits for a peer: /all and every page's rail render the last answers with their age, and start a
// refresh in the background. Each peer has at most one ask in flight (single flight), cut off after hubTimeout. Only
// the JSON answer (/api/obs/v1/factories) waits, and it joins an ask already in flight instead of starting another.

const (
	hubTimeout  = 3 * time.Second  // one peer's answer
	hubTTL      = 15 * time.Second // a peer is asked at most this often
	hubStale    = 60 * time.Second // an answer older than this is marked stale
	hubMaxBytes = 2 << 20
)

// HubPeer is one factory as the hub sees it: its last good summary, and how the last ask went.
type HubPeer struct {
	URL        string     `json:"url"` // "" for the factory that serves the hub
	Self       bool       `json:"self,omitempty"`
	FetchedAt  string     `json:"fetched_at,omitempty"` // when the summary was fetched
	AgeSec     int64      `json:"age_sec"`              // the summary's age now (not when it was fetched)
	Stale      bool       `json:"stale"`
	Error      string     `json:"error,omitempty"`
	Refreshing bool       `json:"refreshing,omitempty"` // an ask is in flight; the summary is the last one
	Aliases    []HubAlias `json:"aliases,omitempty"`    // configured addresses for this runner, with individual health
	Summary    *Summary   `json:"summary"`              // null: never answered
}

// hubPeerState is one peer's last answer and its ask in flight. Hub.mu guards every field; no lock is held while a
// peer is asked.
type hubPeerState struct {
	sum     *Summary
	okAt    time.Time
	triedAt time.Time
	err     string
	flight  chan struct{} // non-nil while an ask runs; closed when it ends
}

// Hub asks the peers and caches their answers.
type Hub struct {
	Peers   []string
	client  *http.Client
	timeout time.Duration
	now     func() time.Time
	mu      sync.Mutex
	state   map[string]*hubPeerState
	quiet   bool // the rail starts no ask (tests); /all and the JSON answer still do
}

// ParsePeers reads obs_peers: comma-separated http(s) URLs of other factories' obs servers, each a bare origin.
func ParsePeers(cfg string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, raw := range csv(cfg) {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			(u.Path != "" && u.Path != "/") {
			return nil, fmt.Errorf("obs peer %q: use http://HOST:PORT", raw)
		}
		p := u.Scheme + "://" + u.Host
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

// Age is a row's age as the pages write it.
func Age(sec int64) string { return dur(sec) }

// NeedCut says a row's text fills the summary's limit, so the peer may have cut it.
func NeedCut(text string) bool { return len(text) >= needTextMax }

// NewHub is a hub over peers.
func NewHub(peers []string) *Hub {
	return &Hub{Peers: peers, now: time.Now, state: map[string]*hubPeerState{}, timeout: hubTimeout,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// peerLocked is u's state; h.mu is held.
func (h *Hub) peerLocked(u string) *hubPeerState {
	st := h.state[u]
	if st == nil {
		st = &hubPeerState{}
		h.state[u] = st
	}
	return st
}

// refresh starts one ask of u in the background, unless one is in flight (single flight) or the last one ended within
// hubTTL. It returns the ask in flight, to wait on (nil: none). The ask ends after h.timeout at most and never takes
// a request's context: a reader who leaves does not cut an ask other readers share. A failure keeps the last good
// answer.
func (h *Hub) refresh(u string) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.peerLocked(u)
	if st.flight != nil {
		return st.flight
	}
	if !st.triedAt.IsZero() && h.now().Sub(st.triedAt) < hubTTL {
		return nil
	}
	done := make(chan struct{})
	st.flight = done
	go func() {
		defer close(done)
		sum, err := h.fetch(context.Background(), u)
		h.mu.Lock()
		defer h.mu.Unlock()
		st.triedAt, st.flight = h.now(), nil
		if err != nil {
			st.err = err.Error()
		} else {
			st.sum, st.okAt, st.err = sum, st.triedAt, ""
		}
	}()
	return done
}

// snapshot is u's last answer as of now: its age is counted at this moment, never when it was fetched.
func (h *Hub) snapshot(u string) HubPeer {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, now := h.peerLocked(u), h.now()
	p := HubPeer{URL: u, Error: st.err, Summary: st.sum, Stale: st.err != "", Refreshing: st.flight != nil}
	if !st.okAt.IsZero() {
		p.FetchedAt = st.okAt.UTC().Format(time.RFC3339)
		p.AgeSec = int64(max(0, now.Sub(st.okAt).Seconds()))
		p.Stale = p.Stale || now.Sub(st.okAt) > hubStale
	}
	return p
}

// wait blocks until every ask in flight now has ended (tests, and nothing a page calls).
func (h *Hub) wait() {
	h.mu.Lock()
	var flights []chan struct{}
	for _, st := range h.state {
		if st.flight != nil {
			flights = append(flights, st.flight)
		}
	}
	h.mu.Unlock()
	for _, f := range flights {
		<-f
	}
}

// selfPeer is the serving factory's own summary, first in every list, with its age.
func (h *Hub) selfPeer(self *Summary) HubPeer {
	p := HubPeer{Self: true, Summary: self}
	if !self.Now.IsZero() {
		p.FetchedAt = self.Now.UTC().Format(time.RFC3339)
		p.AgeSec = int64(max(0, h.now().Sub(self.Now).Seconds()))
	}
	return p
}

// fetch errors are short and say nothing a page should not show.
func (h *Hub) fetch(ctx context.Context, u string) (*Summary, error) {
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u+"/api/obs/v1/summary", nil)
	if err != nil {
		return nil, errors.New("bad address")
	}
	res, err := h.client.Do(req)
	if err != nil {
		var ne net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
			return nil, errors.New("no answer in time")
		}
		return nil, errors.New("unreachable")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, errors.New("no API v1: update this factory")
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	var sum Summary
	if err := json.NewDecoder(io.LimitReader(res.Body, hubMaxBytes)).Decode(&sum); err != nil || sum.API < 1 {
		return nil, errors.New("not a summary")
	}
	if sum.NeedsYou == nil {
		sum.NeedsYou = []Need{}
	}
	return &sum, nil
}

// Factories is the JSON answer: it asks every peer whose answer is older than hubTTL at once and waits for the asks
// (each cut off after h.timeout), joining an ask already in flight. self, when given, is the serving factory's own
// summary and comes first.
func (h *Hub) Factories(ctx context.Context, self *Summary) []HubPeer {
	flights := make([]<-chan struct{}, len(h.Peers))
	for i, u := range h.Peers {
		flights[i] = h.refresh(u)
	}
	for _, f := range flights {
		if f == nil {
			continue
		}
		select {
		case <-f:
		case <-ctx.Done():
		}
	}
	return h.list(self)
}

// Current is /all: the peers' last answers with their age, without waiting for any peer. A peer whose answer is older
// than hubTTL gets one ask in the background, and its row says it is refreshing.
func (h *Hub) Current(self *Summary) []HubPeer {
	for _, u := range h.Peers {
		h.refresh(u)
	}
	return h.list(self)
}

// Last is the rail's view: the same as Current, and the hub's quiet switch keeps it from asking (tests).
func (h *Hub) Last(self *Summary) []HubPeer {
	h.mu.Lock()
	quiet := h.quiet
	h.mu.Unlock()
	if !quiet {
		for _, u := range h.Peers {
			h.refresh(u)
		}
	}
	return h.list(self)
}

// list is every peer's snapshot, self first.
func (h *Hub) list(self *Summary) []HubPeer {
	var out []HubPeer
	if self != nil {
		out = append(out, h.selfPeer(self))
	}
	for _, u := range h.Peers {
		out = append(out, h.snapshot(u))
	}
	return identifyHubPeers(out)
}

// ---- the page ---------------------------------------------------------------------------------------------------

// HubRow is one factory's row of the page.
type HubRow struct {
	HubPeer
	Label string
	State string // "" (fresh) | stale | unreachable | never
	Note  string // the state in words, with its age; a fresh row says its age too
	Down  int    // machines down
}

// Current reports whether the row's numbers are counted in the page's totals: a fresh answer.
func (r HubRow) Current() bool { return r.State == "" && r.Summary != nil }

// HubNeed is one row of the page's Needs you, with the factory it came from.
type HubNeed struct {
	Need
	Factory  string
	Base     string
	DataNote string // the selected factory snapshot’s freshness, separate from the decision age
}

// HubPage is the model of /all.
type HubPage struct {
	Rows         []HubRow
	Needs        []HubNeed
	NeedsCount   int // act rows over all fresh factories
	Unidentified int // connections without a discovered runner identity
	Left         int // factories whose numbers are not in the totals: stale, unreachable or never answered
}

// LeftOut says which factories the page's totals leave out, and why ("" when every factory is counted).
func (p *HubPage) LeftOut() string {
	if p == nil || p.Left == 0 {
		return ""
	}
	return fmt.Sprintf("%s not counted: no current answer", plural(p.Left, "factory", "factories"))
}

// BuildHubPage lays the peers side by side. Rows of a stale or unreachable factory keep their last numbers; its needs
// are not listed, since nobody can tell whether they still hold.
func BuildHubPage(peers []HubPeer) *HubPage {
	p := &HubPage{}
	for i, f := range peers {
		if f.Summary == nil || strings.TrimSpace(f.Summary.Runner.ID) == "" {
			p.Unidentified++
		}
		row := HubRow{HubPeer: f, Label: fmt.Sprintf("Factory %d", i+1)}
		if f.Summary != nil && f.Summary.Runner.Label != "" {
			row.Label = f.Summary.Runner.Label
		}
		switch {
		case f.Summary == nil && f.Error != "":
			row.State, row.Note = "never", "has not answered: "+f.Error
		case f.Summary == nil && f.Refreshing:
			row.State, row.Note = "never", "has not answered yet: asking now"
		case f.Summary == nil:
			row.State, row.Note = "never", "has not answered"
		case f.Error != "":
			row.State, row.Note = "unreachable", fmt.Sprintf("failed: %s; last answer %s ago", f.Error, dur(f.AgeSec))
		case f.Stale:
			row.State, row.Note = "stale", "stale: last answer "+dur(f.AgeSec)+" ago"
		case f.Self:
			row.Note = "this factory, read " + dur(f.AgeSec) + " ago"
		default:
			row.Note = "fresh: answered " + dur(f.AgeSec) + " ago"
		}
		if f.Refreshing && f.Summary != nil {
			row.Note += "; refreshing"
		}
		if !row.Current() {
			p.Left++
		}
		if f.Summary != nil {
			for _, m := range f.Summary.Machines {
				if m.Down {
					row.Down++
				}
			}
			if row.State == "" {
				for _, n := range foldHeldAsks(f.Summary.NeedsYou) {
					p.Needs = append(p.Needs, HubNeed{Need: n, Factory: row.Label, Base: f.URL, DataNote: row.Note})
				}
				p.NeedsCount += f.Summary.NeedsCount
			}
		}
		if row.State == "unreachable" || row.State == "never" {
			p.Needs = append(p.Needs, HubNeed{Need: Need{Kind: "system", Text: row.Note, AgeSec: f.AgeSec, Href: "/"}, Factory: row.Label, Base: f.URL})
		}
		p.Rows = append(p.Rows, row)
	}
	sort.SliceStable(p.Needs, func(i, j int) bool {
		if a, b := needOrder[p.Needs[i].Kind], needOrder[p.Needs[j].Kind]; a != b {
			return a < b
		}
		return p.Needs[i].AgeSec > p.Needs[j].AgeSec
	})
	return p
}

// peerHref is a link into a factory's own pages: base is a peer URL from local config ("" = this server), href a path
// on it or an https URL (a PR).
func peerHref(base, href string) template.URL {
	if strings.HasPrefix(href, "https://") {
		return template.URL(href)
	}
	if !strings.HasPrefix(href, "/") || strings.HasPrefix(href, "//") {
		href = "/"
	}
	if base == "" {
		return template.URL(href)
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return template.URL(strings.TrimRight(base, "/") + href)
}

// ---- a hub with no factory behind it ---------------------------------------------------------------------------------

type hubServer struct {
	hub  *Hub
	tmpl *template.Template
	wide bool
}

// HubHandler serves only the hub: /, /all, /api/obs/v1/factories and the stylesheet.
func HubHandler(hub *Hub, wide bool) (http.Handler, error) {
	t, err := template.New("page.html").Funcs(obsFuncs).ParseFS(obsFS, "assets/obs/*.html")
	if err != nil {
		return nil, err
	}
	return &hubServer{hub: hub, tmpl: t, wide: wide}, nil
}

func (s *hubServer) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if !obsGuard(w, req, s.wide) {
		return
	}
	if req.Method != http.MethodGet && req.Method != http.MethodHead { // a hub has no console: it never writes
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "read-only", http.StatusMethodNotAllowed)
		return
	}
	if serveObsAsset(w, req) {
		return
	}
	switch req.URL.Path {
	case "/api/obs/v1/factories":
		writeFactories(w, s.hub.Factories(req.Context(), nil), s.hub.now())
	case "/", "/all":
		p := &obsPage{Kind: "hub", Section: "hub", Title: "All factories", HubOnly: true, HasHub: true, Days: 30, path: "/all", Sel: obsReadingQuery(req),
			Now: s.hub.now().Format("2006-01-02 15:04 MST"), AsOf: s.hub.now(), HubPg: BuildHubPage(s.hub.Current(nil))}
		for _, row := range p.HubPg.Rows {
			if row.Summary != nil {
				p.includeRead(row.Summary.Now, parseTS(row.Summary.Spend.UsageRead.At))
			}
		}
		p.Rail = &obsRail{Peers: railPeers(p.HubPg.Rows), Needs: p.HubPg.NeedsCount, Waits: p.HubPg.NeedsCount > 0, Left: p.HubPg.LeftOut()}
		p.Theme = pageTheme(w, req)
		p.setNavigationContext(req.URL.Query())
		renderObs(w, req, s.tmpl, p, http.StatusOK)
	default:
		p := &obsPage{Kind: "missing", HubOnly: true, HasHub: true, Days: 30, path: req.URL.Path, Sel: url.Values{}, NotFound: "no page " + req.URL.Path,
			Now: s.hub.now().Format("2006-01-02 15:04 MST"), AsOf: s.hub.now()}
		renderObs(w, req, s.tmpl, p, http.StatusNotFound)
	}
}

func writeFactories(w http.ResponseWriter, peers []HubPeer, now time.Time) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"api": ObsAPI, "now": now, "factories": peers})
}

// ServeHub serves a hub with no factory behind it on addr until ctx ends.
func ServeHub(ctx context.Context, addr string, peers []string) error {
	return ServeHubReady(ctx, addr, peers, nil)
}

// ServeHubReady reports the actual bound address before accepting requests.
func ServeHubReady(ctx context.Context, addr string, peers []string, ready func(string) error) error {
	h, err := HubHandler(NewHub(peers), CheckLoopback(addr) != nil)
	if err != nil {
		return err
	}
	return serveObsReady(ctx, addr, h, ready)
}
