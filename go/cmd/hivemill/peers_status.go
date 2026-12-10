package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"factory/go/internal/hm"
)

// `run status --peers [--json]`: what the other runners listed in obs_peers have open, read from their obs summary with
// the hub's client. It only sends GET requests and changes nothing on either side.

const noPeers = "no peer configured: obs_peers lists no other runner"

// peerKinds are the needs_you rows a peer's report lists.
var peerKinds = []string{"question", "held", "failed", "stuck"}

type peerStatus struct {
	Label     string             `json:"label"`
	Reachable bool               `json:"reachable"`
	Error     string             `json:"error,omitempty"`
	Counts    *hm.SummaryCounts  `json:"counts,omitempty"`
	MaxRuns   int                `json:"max_concurrent,omitempty"`
	NeedKinds map[string]int     `json:"needs_you_kinds,omitempty"` // every row per kind, before the peer's cut
	NeedsYou  []hm.Need          `json:"needs_you,omitempty"`
	Planner   *hm.SummaryPlanner `json:"planner,omitempty"`
	Build     string             `json:"build,omitempty"`  // the commit the peer reports, "dev" for none
	Behind    *int               `json:"behind,omitempty"` // origin/main commits it lacks; absent when this home cannot tell
	BuildNote string             `json:"build_note,omitempty"`
}

func peerStatuses(ctx context.Context, r *hm.Runner, peers []string) []peerStatus {
	out := []peerStatus{}
	now := time.Now()
	for _, row := range hm.BuildHubPage(hm.NewHub(peers).Factories(ctx, nil)).Rows {
		p := peerStatus{Label: row.Label, Reachable: row.Error == "" && row.Summary != nil, Error: row.Error}
		if s := row.Summary; s != nil {
			p.Counts, p.Planner, p.MaxRuns, p.NeedKinds = &s.Counts, &s.Planner, s.Cap, map[string]int{}
			b := r.PeerBuild(row.Label, s.Runner.Version, now)
			p.Build = b.Commit
			if b.Behind >= 0 {
				p.Behind = &b.Behind
			} else {
				p.BuildNote = b.Err
			}
			for _, k := range peerKinds {
				if n := s.NeedKinds[k]; n > 0 {
					p.NeedKinds[k] = n
				}
				for _, n := range s.NeedsYou {
					if n.Kind == k {
						p.NeedsYou = append(p.NeedsYou, n)
					}
				}
			}
		}
		out = append(out, p)
	}
	return out
}

// printPeer prints one peer. Its text comes from another machine: oneLine keeps control characters off the terminal.
func printPeer(w io.Writer, p peerStatus) {
	label := oneLine(p.Label, 80)
	if !p.Reachable {
		fmt.Fprintf(w, "%s: error: %s\n", label, p.Error)
		return
	}
	c := p.Counts
	fmt.Fprintf(w, "%s: reachable\n  counts: working %d, ci %d, merge %d, held %d (max_concurrent %d)\n", label, c.Working, c.CI, c.Merge, c.Held, p.MaxRuns)
	planner := "off"
	if p.Planner.On {
		planner = "on"
	}
	if at := p.Planner.LastWake; at != "" {
		planner += ", last wake " + oneLine(at, 40)
	}
	if at := p.Planner.LostSince; at != "" {
		planner += ", lost since " + oneLine(at, 40)
	}
	if q := p.Planner.Pending; q != "" {
		planner += ", pending: " + oneLine(q, 400)
	}
	fmt.Fprintf(w, "  planner: %s\n", planner)
	build := oneLine(p.Build, 40)
	switch {
	case p.Behind != nil && *p.Behind == 0:
		build += ", up to date with origin/main"
	case p.Behind != nil:
		build += fmt.Sprintf(", %d commits behind origin/main", *p.Behind)
	default:
		build += ", behind main unknown: " + oneLine(p.BuildNote, 200)
	}
	fmt.Fprintf(w, "  build: %s\n", build)
	total := 0
	for _, n := range p.NeedKinds {
		total += n
	}
	if total = max(total, len(p.NeedsYou)); total == 0 {
		fmt.Fprintln(w, "  needs you: nothing")
		return
	}
	fmt.Fprintf(w, "  needs you (%d):\n", total)
	for _, n := range p.NeedsYou {
		head := n.Kind
		if n.Ask > 0 {
			head += fmt.Sprintf(" #%d", n.Ask)
		}
		if where := strings.TrimSpace(n.Project + " " + n.Task); where != "" {
			head += " [" + oneLine(where, 80) + "]"
		}
		text := oneLine(n.Text, 600)
		if hm.NeedCut(n.Text) {
			text += " [cut by the peer]"
		}
		fmt.Fprintf(w, "    %s %s: %s\n", head, hm.Age(n.AgeSec), text)
	}
	if more := total - len(p.NeedsYou); more > 0 {
		fmt.Fprintf(w, "    %d more not listed by the peer\n", more)
	}
}

func cmdPeersStatus(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		fmt.Fprintln(stderr, "usage: hivemill run status --peers [--json]")
		return 2
	}
	peers, err := hm.ParsePeers(r.Store.Cfg("obs_peers"))
	if err != nil {
		return fail(stderr, err)
	}
	list := peerStatuses(context.Background(), r, peers)
	if asJSON {
		out := map[string]any{"peers": list}
		if len(peers) == 0 {
			out["note"] = noPeers
		}
		if err := json.NewEncoder(stdout).Encode(out); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	if len(peers) == 0 {
		fmt.Fprintln(stdout, noPeers)
	}
	for _, p := range list {
		printPeer(stdout, p)
	}
	return 0
}
