package hm

import (
	"fmt"
	"html/template"
	"net/http"
)

// The shell of every obs page (assets/obs/page.html): the rail with this factory's projects, the other factories and
// the machines, and the top bar's count of what waits for the owner. It reads the cached summary and the hub's last
// answers, so a page probes no machine and waits for no peer. Design: docs/design/obs-ui.md.

// railProject is one project of this factory in the rail.
type railProject struct {
	Name  string
	Open  int  // running and held runs
	Waits bool // a held run or an open question waits for the owner
}

// railPeer is another factory: a link to its own dashboard, its open runs and how old that answer is.
type railPeer struct {
	Label    string
	Projects []string // projects reported by this factory; used only to preserve a valid scope
	Href     template.URL
	Known    bool // it has answered at least once
	Open     int
	Waits    bool
	Age      string // "answered 12s ago", "stale: answered 3m ago", "failed: unreachable; answered 3m ago", "asking now"
	Tone     string // "" fresh, "warn" stale, "bad" failed
}

type obsRail struct {
	Open          int // this factory's open runs
	Needs         int // what waits for the owner (a hub with no factory: over all factories)
	Waits         bool
	Projects      []railProject
	KnownProjects []string // summary-reported projects; request values never prove membership
	Peers         []railPeer
	Machines      []SummaryMachine
	Cap           int // max_concurrent: one limit for all machines together
	Running       int // the sessions that count against it, over all machines
	// With a hub, the rail's numbers are this factory's while the hub's are over every factory: the shell says which is
	// which, so "3 machines" here and "6" on All factories do not read as a contradiction.
	Hub         bool
	AllNeeds    int    // what waits for the owner over all fresh factories (the hub's count)
	AllMachines int    // machines over all fresh factories, this one included
	Left        string // the factories the all-factories counts leave out ("" = none): HubPage.LeftOut
}

// MachinesScope labels the rail's machines and the hub's: "this factory: 3 machines · all factories: 6 machines",
// and names the factories the second count leaves out.
func (r *obsRail) MachinesScope() string {
	return "this factory: " + plural(len(r.Machines), "machine", "machines") + " · all factories: " +
		plural(r.AllMachines, "machine", "machines") + r.leftNote()
}

// NeedsScope labels the top bar's count against the hub's: "waiting in this factory: 3 · in all factories: 6".
func (r *obsRail) NeedsScope() string {
	return fmt.Sprintf("waiting in this factory: %d · in all factories: %d", r.Needs, r.AllNeeds) + r.leftNote()
}

func (r *obsRail) leftNote() string {
	if r.Left == "" {
		return ""
	}
	return " (" + r.Left + ")"
}

// railPeers are the page's other factories, in the hub's order.
func railPeers(rows []HubRow) []railPeer {
	var out []railPeer
	for _, row := range rows {
		if row.Self {
			continue
		}
		p := railPeer{Label: row.Label, Href: peerHref(row.URL, "/"), Known: row.Summary != nil}
		if s := row.Summary; s != nil {
			p.Projects = s.Runner.Projects
			p.Open = s.Counts.Working + s.Counts.CI + s.Counts.Merge + s.Counts.Held
			p.Waits = row.State == "" && s.NeedsCount > 0
		}
		switch {
		case row.Summary == nil && row.Refreshing:
			p.Age = "asking now"
		case row.Summary == nil:
			p.Age, p.Tone = "no answer"+or(prefixed(": ", row.Error), ""), "bad"
		case row.State == "unreachable":
			p.Age, p.Tone = "failed: "+row.Error+"; answered "+dur(row.AgeSec)+" ago", "bad"
		case row.State == "stale":
			p.Age, p.Tone = "stale: answered "+dur(row.AgeSec)+" ago", "warn"
		default:
			p.Age = "answered " + dur(row.AgeSec) + " ago"
		}
		if row.Refreshing && row.Summary != nil {
			p.Age += ", refreshing"
		}
		out = append(out, p)
	}
	return out
}

// prefixed is pre+s, or "" when s is empty.
func prefixed(pre, s string) string {
	if s == "" {
		return ""
	}
	return pre + s
}

// rail builds the page's rail. Without a summary it still lists the projects, with no counts.
func (s *obsServer) rail(p *obsPage) *obsRail {
	rl := &obsRail{}
	sum, err := s.summary()
	if err != nil {
		sum = nil
	}
	waits := map[string]bool{}
	if sum != nil {
		rl.KnownProjects = sum.Runner.Projects
		c := sum.Counts
		rl.Open, rl.Needs, rl.Machines, rl.Cap = c.Working+c.CI+c.Merge+c.Held, sum.NeedsCount, sum.Machines, sum.Cap
		for _, n := range sum.NeedsYou {
			if n.Act {
				waits[or(n.Project, NoProject)] = true
			}
		}
	}
	for _, name := range p.Projects {
		pr := railProject{Name: name, Waits: waits[name]}
		if sum != nil {
			pr.Open = sum.open[name]
		}
		rl.Projects = append(rl.Projects, pr)
	}
	if s.hub != nil {
		hp := p.HubPg // All factories: the same answers its table shows
		if hp == nil {
			hp = BuildHubPage(s.hub.Last(sum))
		}
		rl.Peers, rl.Hub, rl.AllNeeds, rl.Left = railPeers(hp.Rows), true, hp.NeedsCount, hp.LeftOut()
		for _, row := range hp.Rows {
			if row.Current() { // a stale or failed factory's old numbers are not summed; Left says so
				rl.AllMachines += len(row.Summary.Machines)
			}
		}
	}
	for _, m := range rl.Machines {
		rl.Running += m.Running
	}
	rl.Waits = rl.Needs > 0
	for _, x := range rl.Peers {
		rl.Waits = rl.Waits || x.Waits
	}
	return rl
}

// Scoped reports whether the page reads the project filter: the rail's project links keep such a page.
func (p *obsPage) Scoped() bool {
	return p.Top() && p.Kind != "machines" && p.Kind != "limits" && p.Kind != "hub" && p.Kind != "settings"
}

// ProjectQ is a rail project's link ("" = all projects): this screen narrowed to the project, or the board from a
// page that has no project filter.
func (p *obsPage) ProjectQ(project string) string {
	q := *p
	q.PFilter = project
	if !p.Scoped() {
		return q.Q("/board")
	}
	return q.Q(p.path, p.scopeView()...)
}

// Home is the first screen with no filter, keeping only the theme: the count in the top bar is the whole factory's.
func (p *obsPage) Home() string {
	path := "/"
	if p.HubOnly {
		path = "/all"
	}
	if p.Theme != "" {
		return path + "?theme=" + p.Theme
	}
	return path
}

// waitsLine is the top bar's link text.
func waitsLine(n int) string {
	if n == 1 {
		return "1 thing waits for you"
	}
	return fmt.Sprintf("%d things wait for you", n)
}

// memGB is an amount of memory for the rail.
func memGB(mb *int) string {
	if mb == nil {
		return ""
	}
	return fmt.Sprintf("%.1f GB", float64(*mb)/1024)
}

// Measured reports whether the rail has any reading of the machine to show.
func (m SummaryMachine) Measured() bool {
	return m.MemMB != nil || m.SwapMB != nil || m.DiskPct != nil || m.Load1 != nil
}

// LoadText is the 1-minute load average ("" = no reading).
func (m SummaryMachine) LoadText() string {
	if m.Load1 == nil {
		return ""
	}
	return fmt.Sprintf("%.2f", *m.Load1)
}

// Pressed is a memory reading of 0: macOS reports memory pressure (counted as no memory), or nothing is left.
func (m SummaryMachine) Pressed() bool { return m.MemMB != nil && *m.MemMB == 0 }

// obsThemeCookie keeps the theme a reader chose, so it holds on every page and the next visit.
const obsThemeCookie = "obs_theme"

// pageTheme is the theme of this request: ?theme=light or dark (saved in the cookie for a year), ?theme=auto (the
// cookie is cleared), else the saved choice. "" follows the system setting.
func pageTheme(w http.ResponseWriter, req *http.Request) string {
	c := &http.Cookie{Name: obsThemeCookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode}
	switch th := req.URL.Query().Get("theme"); th {
	case "light", "dark":
		c.Value, c.MaxAge = th, 365*24*3600
		http.SetCookie(w, c)
		return th
	case "auto":
		c.MaxAge = -1
		http.SetCookie(w, c)
		return ""
	}
	if saved, err := req.Cookie(obsThemeCookie); err == nil && (saved.Value == "light" || saved.Value == "dark") {
		return saved.Value
	}
	return ""
}

// SettingsTab reports whether this is the console page t (limits, projects, audit): its Settings entry is current.
func (p *obsPage) SettingsTab(t string) bool {
	return p.Kind == "settings" && p.Console != nil && p.Console.Tab == t
}
