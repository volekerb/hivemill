package hm

// SpendEstimateScope names the filters used by the session-start estimate.
// The separately cached ended-run estimate reads local Claude transcripts only.
func (p *obsPage) SpendEstimateScope() string {
	project := "all projects"
	if p.PFilter != "" {
		project = "project " + p.PFilter
	}
	machine := "all recorded machines"
	if p.F.Machine != "" {
		machine = "machine " + p.F.Machine
	}
	harness := "all harnesses"
	if p.F.Harness != "" {
		harness = "harness " + p.F.Harness
	}
	return project + " · " + machine + " · " + harness
}

// SpendSessionQ offers inspection only when the loaded event record identifies
// this local session unambiguously. Cached report IDs alone do not prove that.
// The session handler remains responsible for redaction and missing transcripts.
func (p *obsPage) SpendSessionQ(id string) string {
	if p.obs == nil {
		return ""
	}
	s := p.obs.Sessions[id]
	if s == nil || s.OriginConflict || s.Origin != p.Me || !projectMatches(p.PFilter, s.Project) {
		return ""
	}
	return p.Q("/session", "s", id, "view", "tools") + "#transcript"
}

// LocalTaskKey is the key of a task this factory has loaded, or "" when id names no such task. A waste finding's
// subject can also be a machine, a session or the planner, so Spend and Quality link a row to Investigate only through it.
func (p *obsPage) LocalTaskKey(id string) string {
	if p.obs == nil || id == "" {
		return ""
	}
	if k := TaskKey(p.Me, id); p.obs.Tasks[k] != nil {
		return k
	}
	return ""
}
