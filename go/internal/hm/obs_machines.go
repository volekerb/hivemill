package hm

import (
	"encoding/json"
	"sync"
	"time"

	"factory/go/internal/shlex"
)

// The Machines page of `hivemill obs`: this machine (the coordinator) and every session_machines entry, with the runs
// whose session counts there (the count placement uses), the free slots under max_concurrent, MemAvailable and the time
// of the machine's newest event. The cards also carry swap, disk and load for the rail, from the same probe. It only reads: the memory probe is placement's, with a marker that never matches, so it
// writes nothing and runs no hivemill on the machine.

// MachineCard is one machine of the page.
type MachineCard struct {
	Name        string       `json:"name"`
	Coordinator bool         `json:"coordinator"`
	Down        bool         `json:"down"`
	Running     []RunningRun `json:"running"`
	FreeSlots   int          `json:"free_slots"`       // cap minus running, never below 0
	MemMB       *int         `json:"mem_available_mb"` // null: unknown
	LastSeen    string       `json:"last_seen"`        // the machine's newest event ("" = none)
	MachineReadings
	hcState string // the machine's state in `hc ls` ("" = not listed or hc did not answer)
}

// MachineReadings are the resource readings a machine's probe already takes. A reading that could not be taken is
// left out of the JSON, never 0.
type MachineReadings struct {
	SwapMB  *int     `json:"swap_used_mb,omitempty"`
	DiskPct *int     `json:"disk_used_pct,omitempty"` // of the disk of the home
	Load1   *float64 `json:"load_1m,omitempty"`
	CPUs    int      `json:"cpus,omitempty"` // set with load_1m
}

// readings keeps what was read: swap and disk are -1, and the load has no CPUs, when unreadable.
func readings(swap, disk int, l Load) MachineReadings {
	var m MachineReadings
	if swap >= 0 {
		m.SwapMB = &swap
	}
	if disk >= 0 {
		m.DiskPct = &disk
	}
	if l.known() {
		m.Load1, m.CPUs = &l.Avg, l.CPUs
	}
	return m
}

// RunningRun is a run whose session counts on a machine.
type RunningRun struct {
	Task string `json:"task"`
	Key  string `json:"-"` // the task page's key ("" = no page: no event under these filters)
}

// MachinesPage is the page's model; Cap is max_concurrent, one limit for all machines together. View is the v2 page
// built on the cards (obs_machines_v2.go); the summary and the rail use the cards only.
type MachinesPage struct {
	Cap   int           `json:"cap"`
	Cards []MachineCard `json:"machines"`
	View  *MachinesView `json:"-"`
}

// AnySeen is true when some listed machine has sent an event.
func (p *MachinesPage) AnySeen() bool {
	for _, c := range p.Cards {
		if c.LastSeen != "" {
			return true
		}
	}
	return false
}

type machineProbe struct {
	down bool
	hc   string // the state hc lists for it
	mem  int    // MB, -1 unknown
	res  MachineReadings
	at   time.Time
}

// probeMachine reads one session machine: hc's connection state, then MemAvailable and the probe's other readings
// (swap, disk, load) when it is not down.
func (r *Runner) probeMachine(m string) machineProbe {
	p := machineProbe{mem: -1}
	if !validMachine(m) {
		return p
	}
	var listed bool
	if p.hc, listed = machineHCState(r.Tools, m); listed && p.hc != "connected" {
		p.down = true
		return p
	}
	var rc int
	var out string
	if r.cloneMode(m) {
		rc, out, _ = r.rsh(m, "", 10*time.Second, "sh -c "+shlex.Quote(probeScript)+" sh /nonexistent -")
	} else {
		rc, out, _ = r.Tools.HC("exec", "--on", m, "sh", "-c", probeScript, "sh", "/nonexistent", "-")
	}
	if rc == 0 {
		pr := ParseProbe(out)
		p.mem, p.res = pr.MemMB, readings(pr.SwapMB, pr.DiskPct, pr.Load)
	}
	return p
}

// localReadings are this machine's swap, disk and load, read at most once per coreTTL: a reload reads nothing again.
func (s *obsServer) localReadings() MachineReadings {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.selfAt.IsZero() || s.now().Sub(s.selfAt) >= coreTTL {
		disk := -1
		if total, free, err := s.r.diskUse(s.r.Env.Home); err == nil && total > 0 {
			disk = usedPct(total, free)
		}
		s.self, s.selfAt = readings(LocalSwapMB(), disk, LocalLoad()), s.now()
	}
	return s.self
}

// probes reads the machines at once; one answer serves the page for coreTTL, so a reload does not probe again.
func (s *obsServer) probes(names []string) map[string]machineProbe {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.probed == nil {
		s.probed = map[string]machineProbe{}
	}
	fresh := make([]machineProbe, len(names))
	var wg sync.WaitGroup
	for i, m := range names {
		if c, ok := s.probed[m]; ok && s.now().Sub(c.at) < coreTTL {
			fresh[i] = c
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			fresh[i] = s.r.probeMachine(m)
		}()
	}
	wg.Wait()
	out := map[string]machineProbe{}
	for i, m := range names {
		if fresh[i].at.IsZero() {
			fresh[i].at = s.now()
		}
		s.probed[m], out[m] = fresh[i], fresh[i]
	}
	return out
}

// machinesPage builds the cards: the coordinator first, then session_machines in order.
func (s *obsServer) machinesPage(o *Obs) *MachinesPage {
	r, me, core := s.r, s.r.Machine(), ""
	entries := csv(r.Store.Cfg("session_machines"))
	if len(entries) > 0 {
		core = s.coreName()
	}
	var others []string
	seen := map[string]bool{}
	for _, m := range entries {
		if m != localMachine && m != core && m != me && !seen[m] {
			others, seen[m] = append(others, m), true
		}
	}
	probed := s.probes(others)
	active := r.activeRuns(core)

	p := &MachinesPage{Cap: cfgInt(r.Store, "max_concurrent")}
	card := func(name string, tasks []string, mem int) MachineCard {
		c := MachineCard{Name: name, Running: []RunningRun{}, LastSeen: o.LastSeen[name]}
		for _, task := range tasks {
			run := RunningRun{Task: task}
			if k := TaskKey(me, task); o.Tasks[k] != nil {
				run.Key = k
			}
			c.Running = append(c.Running, run)
		}
		c.FreeSlots = max(0, p.Cap-len(c.Running))
		if mem >= 0 {
			c.MemMB = &mem
		}
		return c
	}
	// the coordinator's runs: those under "" (local or the core) and those placed under its own name
	mine := active[""]
	if me != core {
		mine = append(mine, active[me]...)
	}
	local := card(me, mine, MemAvailableMB())
	local.Coordinator, local.MachineReadings = true, s.localReadings()
	p.Cards = []MachineCard{local}
	for _, m := range others {
		c := card(m, active[m], probed[m].mem)
		c.Down, c.MachineReadings, c.hcState = probed[m].down, probed[m].res, probed[m].hc
		p.Cards = append(p.Cards, c)
	}
	return p
}

// machineHCState is machine m's state in `hc ls --json` and whether hc listed it; machineDown is this state not being
// "connected". hc names only connected and disconnected today, so the page shows Asleep only when hc reports it.
func machineHCState(t Tools, m string) (string, bool) {
	rc, out, _ := t.HC("ls", "--json")
	if rc != 0 {
		return "", false
	}
	var doc struct {
		Machines []struct{ Name, State string } `json:"machines"`
	}
	if json.Unmarshal([]byte(out), &doc) != nil {
		return "", false
	}
	for _, x := range doc.Machines {
		if x.Name == m {
			return x.State, true
		}
	}
	return "", false
}
