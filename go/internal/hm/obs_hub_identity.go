package hm

import (
	"sort"
	"strings"
)

// HubAlias keeps the health of every configured address after identity grouping.
// A summary is counted once; an alternate address is connectivity metadata only.
type HubAlias struct {
	URL        string `json:"url"`
	FetchedAt  string `json:"fetched_at,omitempty"`
	AgeSec     int64  `json:"age_sec"`
	Stale      bool   `json:"stale"`
	Error      string `json:"error,omitempty"`
	Refreshing bool   `json:"refreshing,omitempty"`
}

func (a HubAlias) Note() string {
	var note string
	switch {
	case a.FetchedAt == "":
		note = "has not answered"
	case a.Error != "":
		note = "last answer " + dur(a.AgeSec) + " ago"
	case a.Stale:
		note = "stale: last answer " + dur(a.AgeSec) + " ago"
	default:
		note = "answered " + dur(a.AgeSec) + " ago"
	}
	if a.Error != "" {
		note += "; " + a.Error
	}
	if a.Refreshing {
		note += "; refreshing"
	}
	return note
}

// hubCoordinators returns named coordinator entries. Labels and worker-machine
// names are not factory identity evidence; duplicate coordinator entries are ambiguous.
func hubCoordinators(s *Summary) []string {
	var out []string
	if s != nil {
		for _, m := range s.Machines {
			if m.Coordinator && strings.TrimSpace(m.Name) != "" {
				out = append(out, strings.TrimSpace(m.Name))
			}
		}
	}
	sort.Strings(out)
	return out
}

func hubPeerFresh(p HubPeer) bool { return p.Summary != nil && !p.Stale && p.Error == "" }

// preferHubPeer preserves configured order among equally usable aliases. A
// verified fresh coordinator beats an incomplete one, so cached origin routing
// cannot lose a usable mapping merely because an earlier alias omitted it.
func preferHubPeer(candidate, current HubPeer) bool {
	if candidate.Self != current.Self {
		return candidate.Self
	}
	cf, of := hubPeerFresh(candidate), hubPeerFresh(current)
	if cf != of {
		return cf
	}
	if cf {
		return len(hubCoordinators(candidate.Summary)) == 1 && len(hubCoordinators(current.Summary)) != 1
	}
	if (candidate.Summary != nil) != (current.Summary != nil) {
		return candidate.Summary != nil
	}
	return candidate.AgeSec < current.AgeSec
}

// identifyHubPeers reconciles cached snapshots only. No summary, cache entry,
// request or refresh state is mutated. Unknown IDs never merge by label or URL.
// A conflict sets the existing Error/Stale fields: all cached-origin consumers
// already reject those entries, without needing to understand alias metadata.
func identifyHubPeers(peers []HubPeer) []HubPeer {
	groups := make([][]HubPeer, 0, len(peers))
	byID := map[string]int{}
	for _, peer := range peers {
		id := ""
		if peer.Summary != nil {
			id = strings.TrimSpace(peer.Summary.Runner.ID)
		}
		if index, ok := byID[id]; id != "" && ok {
			groups[index] = append(groups[index], peer)
			continue
		}
		if id != "" {
			byID[id] = len(groups)
		}
		groups = append(groups, []HubPeer{peer})
	}
	out := make([]HubPeer, 0, len(groups))
	for _, group := range groups {
		chosen := group[0]
		coordinators := map[string]bool{}
		multiple := false
		for _, peer := range group {
			if preferHubPeer(peer, chosen) {
				chosen = peer
			}
			names := hubCoordinators(peer.Summary)
			multiple = multiple || len(names) > 1
			for _, name := range names {
				coordinators[name] = true
			}
		}
		if len(group) > 1 {
			chosen.Aliases = make([]HubAlias, 0, len(group))
			for _, peer := range group {
				if peer.URL != "" {
					chosen.Aliases = append(chosen.Aliases, HubAlias{URL: peer.URL, FetchedAt: peer.FetchedAt, AgeSec: peer.AgeSec, Stale: peer.Stale, Error: peer.Error, Refreshing: peer.Refreshing})
				}
			}
		}
		problem := ""
		switch {
		case chosen.Summary != nil && strings.TrimSpace(chosen.Summary.Runner.ID) == "":
			problem = "factory identity unavailable: summary has no runner ID"
		case len(coordinators) > 1:
			names := make([]string, 0, len(coordinators))
			for name := range coordinators {
				names = append(names, name)
			}
			sort.Strings(names)
			problem = "identity conflict: one runner ID reports coordinators " + strings.Join(names, ", ")
		case multiple:
			problem = "identity conflict: a summary reports more than one coordinator"
		}
		if problem != "" {
			if chosen.Error != "" {
				problem += "; " + chosen.Error
			}
			chosen.Error = problem
			chosen.Stale = true
		}
		out = append(out, chosen)
	}
	return out
}

func (p *HubPage) FactoryCount() int { return len(p.Rows) - p.Unidentified }
func (n HubNeed) Cut() bool          { return NeedCut(n.Text) }
