package hm

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// OriginEvidence routes a copied record to a configured, recently verified
// factory. It does not assert that a prompt or transcript still exists there.
type OriginEvidence struct{ Href, Factory, Note, BackHref, BackLabel string }

const foreignTranscriptNote = "This is a copied event record. Transcript files are not read from this factory for a foreign session; check the origin task for available evidence."

// originEvidence only reads cached peer summaries. The existing rail refresh is
// responsible for discovery; rendering this section never asks a remote server.
func (s *obsServer) originEvidence(req *http.Request, p *obsPage) {
	if !p.Foreign {
		if p.Task != nil {
			if back := originEvidenceReturn(req.URL.Query().Get("origin_return"), s.r.Store.Cfg("obs_hub_url"), p.Task); back != "" {
				label := "Back to copied task"
				if u, _ := url.Parse(back); u.Path == "/session" {
					label = "Back to copied session"
				}
				p.OriginView = &OriginEvidence{BackHref: back, BackLabel: label}
			}
		}
		return
	}
	v := &OriginEvidence{Note: "No verified origin route is available. The copied event record remains available here."}
	p.OriginView = v
	if p.Task == nil {
		v.Note = "No verified origin route is available for this session: its copied record has no linked task."
		return
	}
	if s.hub == nil {
		return
	}
	peer, note := resolveEvidenceOrigin(s.hub.list(nil), p.Task.Origin, s.r.RunnerID())
	if peer == nil {
		v.Note = note
		return
	}
	q := url.Values{"k": {p.Task.Key}}
	if p.Task.Project != "" {
		q.Set("project", p.Task.Project)
	}
	q.Set("theme", or(p.Theme, "auto"))
	fragment := "steps"
	if p.Session != nil {
		fragment = "sessions"
	}
	// Only advertise a return when the destination already names this server as
	// its hub. The destination independently validates it against its own config.
	scheme := "http"
	if req.TLS != nil {
		scheme = "https"
	}
	here := evidenceOrigin(scheme + "://" + req.Host)
	if here != "" && evidenceOrigin(peer.Summary.Runner.Hub) == here {
		retQ := url.Values{"k": {p.Task.Key}}
		retPath, retFragment := "/task", "steps"
		if p.Session != nil {
			retQ = url.Values{"s": {p.Session.ID}}
			retPath, retFragment = "/session", "transcript"
			if req.URL.Query().Get("view") == "tools" {
				retQ.Set("view", "tools")
			}
		}
		if p.Task.Project != "" {
			retQ.Set("project", p.Task.Project)
		}
		retQ.Set("theme", or(p.Theme, "auto"))
		q.Set("origin_return", here+retPath+"?"+retQ.Encode()+"#"+retFragment)
	}
	v.Href = evidenceOrigin(peer.URL) + "/task?" + q.Encode() + "#" + fragment
	v.Factory = or(peer.Summary.Runner.Label, "Origin factory")
	v.Note = "The configured factory reports this origin as its coordinator. Prompt and transcript availability is checked on its task page."
}

// resolveEvidenceOrigin requires one stable factory identity claiming the log's
// writer as coordinator. A worker name, label or guessed host is never a match.
func resolveEvidenceOrigin(peers []HubPeer, origin, selfID string) (*HubPeer, string) {
	unavailable := "No verified origin route is available. No current configured factory identifies this task's origin."
	ids := map[string]bool{}
	owners := map[string]string{}
	conflicts := map[string]bool{}
	var selected *HubPeer
	uncertain := false
	for i := range peers {
		p := &peers[i]
		if p.Self || p.Summary == nil {
			continue
		}
		id := p.Summary.Runner.ID
		coordinator := ""
		count := 0
		claims := false
		for _, m := range p.Summary.Machines {
			if m.Coordinator {
				coordinator = m.Name
				count++
				claims = claims || m.Name == origin
			}
		}
		if count != 1 || coordinator == "" {
			if claims {
				uncertain = true
			}
			if id != "" && count > 1 {
				conflicts[id] = true
			}
			continue
		}
		if id != "" {
			if old, ok := owners[id]; ok && old != coordinator {
				conflicts[id] = true
			}
			owners[id] = coordinator
		}
		if coordinator != origin {
			continue
		}
		if id == "" || id == selfID || evidenceOrigin(p.URL) == "" {
			uncertain = true
			continue
		}
		ids[id] = true
		if selected == nil && !p.Stale && p.Error == "" && p.FetchedAt != "" {
			selected = p
		}
	}
	if uncertain || len(ids) > 1 {
		return nil, "No verified origin route: factory identities for this origin are missing or conflicting. No destination is selected."
	}
	for id := range ids {
		if conflicts[id] {
			return nil, "No verified origin route: one factory identity claims different coordinators. No destination is selected."
		}
	}
	if selected == nil {
		if len(ids) > 0 {
			unavailable = "No verified origin route: the matching factory's last response is stale or unreachable. Reload after its connection recovers."
		}
		return nil, unavailable
	}
	return selected, ""
}

// evidenceOrigin accepts configured bare HTTP(S) origins only, never credentials,
// paths, query strings or fragments supplied by a peer or request.
func evidenceOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(raw, "\\\r\n") {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// originEvidenceReturn is an ordinary link, not a redirect. It permits only a
// task/session from this task on the explicitly configured hub, with view state.
func originEvidenceReturn(raw, hub string, t *ObsTask) string {
	if raw == "" || len(raw) > 2048 || t == nil || evidenceOrigin(hub) == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || evidenceOrigin(u.Scheme+"://"+u.Host) != evidenceOrigin(hub) || strings.ContainsAny(raw, "\\\r\n") {
		return ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	for k, values := range q {
		if len(values) != 1 || !slices.Contains([]string{"k", "s", "project", "theme", "view"}, k) {
			return ""
		}
	}
	if project := q.Get("project"); project != "" && project != t.Project {
		return ""
	}
	if theme := q.Get("theme"); theme != "" && theme != "light" && theme != "dark" && theme != "auto" {
		return ""
	}
	switch u.Path {
	case "/task":
		if q.Get("k") != t.Key || q.Has("s") || q.Has("view") || !slices.Contains([]string{"", "steps", "sessions", "decisions"}, u.Fragment) {
			return ""
		}
	case "/session":
		if !slices.Contains(t.Sessions, q.Get("s")) || q.Has("k") || (q.Get("view") != "" && q.Get("view") != "tools") || !slices.Contains([]string{"", "transcript", "events"}, u.Fragment) {
			return ""
		}
	default:
		return ""
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// EvidenceQ carries an already-vetted hub return through the task's own session
// links. Every destination validates it again; ordinary page links are unchanged.
func (p *obsPage) EvidenceQ(path string, kv ...string) string {
	if (path == "/task" || path == "/session") && p.OriginView != nil && p.OriginView.BackHref != "" {
		kv = append(kv, "origin_return", p.OriginView.BackHref)
	}
	return p.Q(path, kv...)
}
