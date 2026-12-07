package hm

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const originPeer = "http://192.0.2.10:7461"

func originEvidenceRig(t *testing.T) (*Runner, *SQLite, *obsServer) {
	t.Helper()
	r, sq := summaryRunner(t)
	at := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	events := []Event{
		ev(at, "task.dispatched", "T-7", "G-9", "api", "", "", map[string]any{"machine": "worker-c"}),
		ev(at, "prompt.sent", "T-7", "G-9", "api", "", "task", map[string]any{"kind": "first", "path": "prompts/T-7/001-first.txt"}),
		ev(at, "session.started", "T-7", "G-9", "api", "foreign-session", "task", nil),
	}
	for i := range events {
		events[i].Machine = "box-b"
	}
	writeEvents(t, filepath.Join(r.Env.ObsDir(), "remote-alias", "events.jsonl"), events...)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	s := h.(*obsServer)
	s.hub = NewHub([]string{originPeer})
	s.hub.quiet = true
	s.hub.state[originPeer] = &hubPeerState{sum: originEvidenceSummary("r-source", "box-b"), okAt: s.now(), triedAt: s.now()}
	return r, sq, s
}

func originEvidenceSummary(id, coordinator string) *Summary {
	return &Summary{API: ObsAPI, Runner: RunnerInfo{ID: id, Label: "Pilot", Hub: consoleOrigin}, Machines: []SummaryMachine{{Name: coordinator, Coordinator: true}, {Name: "worker-c"}}}
}

func originLink(t *testing.T, body string) *url.URL {
	t.Helper()
	match := regexp.MustCompile(`<a[^>]*href="([^"]+)"[^>]*>Open on origin factory</a>`).FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatal("verified origin task link missing")
	}
	u, err := url.Parse(html.UnescapeString(match[1]))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestOriginEvidenceKnownFactoryPreservesTaskContext(t *testing.T) {
	_, _, s := originEvidenceRig(t)
	code, body := obsGet(t, s, "/task?k=box-b%2FT-7&project=api&theme=dark")
	if code != 200 {
		t.Fatalf("task: %d", code)
	}
	u := originLink(t, body)
	if u.Scheme+"://"+u.Host != originPeer || u.Path != "/task" || u.Query().Get("k") != "box-b/T-7" || u.Query().Get("project") != "api" || u.Query().Get("theme") != "dark" || u.Fragment != "steps" {
		t.Fatalf("origin context lost: %s", u)
	}
	if !strings.Contains(body, "Pilot") || !strings.Contains(body, "View session events") || strings.Contains(body, ">Read transcript</a>") || strings.Contains(body, ">Read transcript &amp; tool calls</a>") {
		t.Fatal("foreign task promises a local transcript or loses factory context")
	}
	if strings.Contains(body, `action="/act/`) {
		t.Fatal("origin link grants local write controls")
	}
	for _, theme := range []string{"light", "auto"} {
		_, themed := obsGet(t, s, "/task?k=box-b%2FT-7&theme="+theme)
		if got := originLink(t, themed).Query().Get("theme"); got != theme {
			t.Errorf("theme %s became %s on origin", theme, got)
		}
	}

}

func TestOriginEvidenceForeignSessionNeverReadsLocalCollision(t *testing.T) {
	r, _, s := originEvidenceRig(t)
	s.readTranscript = func(string, string) *Transcript {
		t.Error("foreign session invoked local transcript reader")
		return &Transcript{}
	}
	dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "collision")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const sentinel = "LOCAL-TRANSCRIPT-MUST-NOT-BE-READ-FOR-FOREIGN-SESSION"
	if err := os.WriteFile(filepath.Join(dir, "foreign-session.jsonl"), []byte(`{"type":"user","message":{"content":"`+sentinel+`"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/session?s=foreign-session", "/session?s=foreign-session&view=tools"} {
		code, body := obsGet(t, s, path)
		if code != 200 || strings.Contains(body, sentinel) {
			t.Fatalf("foreign session read local collision: %d", code)
		}
		u := originLink(t, body)
		if u.Path != "/task" || u.Fragment != "sessions" || strings.Contains(body, originPeer+"/session") {
			t.Fatal("foreign session fabricates transcript availability")
		}
		if !strings.Contains(body, "copied event record") || !strings.Contains(body, "session.started") {
			t.Fatal("foreign session loses its local event evidence")
		}
	}
}

func TestOriginEvidenceUnknownStaleConflictingAndAliases(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"unknown", "stale", "failed", "missing-id", "worker-only", "conflicting", "alias", "identity-conflict", "multiple-coordinators"} {
		t.Run(state, func(t *testing.T) {
			_, _, s := originEvidenceRig(t)
			st := s.hub.state[originPeer]
			switch state {
			case "unknown":
				st.sum = nil
			case "stale":
				st.okAt = s.now().Add(-2 * hubStale)
			case "failed":
				st.err = "unreachable"
			case "missing-id":
				st.sum.Runner.ID = ""
			case "worker-only":
				st.sum.Machines = []SummaryMachine{{Name: "elsewhere", Coordinator: true}, {Name: "box-b"}}
			case "conflicting", "alias", "identity-conflict", "multiple-coordinators":
				other := "http://192.0.2.11:7461"
				s.hub.Peers = append(s.hub.Peers, other)
				id, coord := "r-other", "box-b"
				if state != "conflicting" {
					id = "r-source"
				}
				if state == "identity-conflict" {
					coord = "another-origin"
				}
				s.hub.state[other] = &hubPeerState{sum: originEvidenceSummary(id, coord), okAt: s.now(), triedAt: s.now()}
				if state == "multiple-coordinators" {
					s.hub.state[other].sum.Machines = []SummaryMachine{{Name: "elsewhere-a", Coordinator: true}, {Name: "elsewhere-b", Coordinator: true}}
				}
			}
			code, body := obsGet(t, s, "/task?k=box-b%2FT-7")
			if code != 200 {
				t.Fatalf("task: %d", code)
			}
			if state == "alias" {
				if u := originLink(t, body); u.Scheme+"://"+u.Host != originPeer {
					t.Fatalf("alias selection not deterministic: %s", u)
				}
			} else if strings.Contains(body, ">Open on origin factory</a>") || !strings.Contains(body, "No verified origin route") {
				t.Fatalf("%s advertised an unverified origin", state)
			}
		})
	}
}

func TestOriginEvidenceVettedReturnToCopiedTask(t *testing.T) {
	t.Parallel()
	_, _, source := originEvidenceRig(t)
	_, body := obsGet(t, source, "/task?k=box-b%2FT-7&project=api&theme=dark")
	u := originLink(t, body)
	back, err := url.Parse(u.Query().Get("origin_return"))
	if err != nil {
		t.Fatal(err)
	}
	if back.Scheme+"://"+back.Host != consoleOrigin || back.Query().Get("k") != "box-b/T-7" {
		t.Fatalf("copied task return lost: %s", back)
	}
	target, store := summaryRunner(t)
	target.Log.Machine = "box-b"
	writeEvents(t, target.Log.Path, ev(time.Now().UTC().Format(time.RFC3339), "task.dispatched", "T-7", "G-9", "api", "", "", nil))
	writeEvents(t, target.Log.Path, ev(time.Now().UTC().Format(time.RFC3339), "session.started", "T-7", "G-9", "api", "origin-session", "task", nil))
	if err := store.SetCfg("obs_hub_url", consoleOrigin); err != nil {
		t.Fatal(err)
	}
	h, err := target.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	_, atOrigin := obsGet(t, h, u.RequestURI())
	if !strings.Contains(atOrigin, `href="`+html.EscapeString(back.String())+`"`) || !strings.Contains(atOrigin, "Back to copied task") {
		t.Fatal("origin drops vetted hub/task return")
	}
	foundSession := false
	for _, m := range regexp.MustCompile(`href="([^"]+)"`).FindAllStringSubmatch(atOrigin, -1) {
		link, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil || link.Path != "/session" || link.Query().Get("s") != "origin-session" {
			continue
		}
		foundSession = true
		if link.Query().Get("origin_return") != back.String() {
			t.Fatal("session navigation drops vetted task return")
		}
		_, sessionBody := obsGet(t, h, link.RequestURI())
		if !strings.Contains(sessionBody, "Back to copied task") {
			t.Fatal("origin session cannot return to copied task")
		}
	}
	if !foundSession {
		t.Fatal("origin session evidence link missing")
	}

	for _, bad := range []string{"https://other.invalid/task?k=box-b%2FT-7", consoleOrigin + "/settings/limits", consoleOrigin + "/task?k=box-b%2FT-9", consoleOrigin + "/task?k=box-b%2FT-7&k=box-b%2FT-9", consoleOrigin + "/session?s=not-this-task"} {
		q := u.Query()
		q.Set("origin_return", bad)
		_, got := obsGet(t, h, "/task?"+q.Encode())
		if strings.Contains(got, "Back to copied") {
			t.Errorf("unvetted return accepted: %s", bad)
		}
	}
}

func TestOriginEvidenceDoesNotFetchOnTaskOrSessionRequest(t *testing.T) {
	_, _, s := originEvidenceRig(t)
	s.hub.state[originPeer].sum = nil
	s.hub.client = &http.Client{Transport: originNoFetch{t}}
	for _, path := range []string{"/task?k=box-b%2FT-7", "/session?s=foreign-session"} {
		if code, _ := obsGet(t, s, path); code != 200 {
			t.Fatalf("page: %d", code)
		}
	}
	s.hub.wait()
}

type originNoFetch struct{ t *testing.T }

func (f originNoFetch) RoundTrip(*http.Request) (*http.Response, error) {
	f.t.Error("origin resolver fetched remotely during a page request")
	return nil, os.ErrPermission
}

func TestOriginEvidenceWithoutMutualHubDoesNotInventReturn(t *testing.T) {
	t.Parallel()
	_, _, s := originEvidenceRig(t)
	s.hub.state[originPeer].sum.Runner.Hub = "http://192.0.2.88:7461"
	_, body := obsGet(t, s, "/task?k=box-b%2FT-7")
	if u := originLink(t, body); u.Query().Get("origin_return") != "" {
		t.Fatal("unconfigured hub return was invented")
	}
}

func TestOriginEvidenceAmbiguousSessionRefusesLocalTranscript(t *testing.T) {
	t.Parallel()
	for _, localFirst := range []bool{true, false} {
		name := "foreign-first"
		if localFirst {
			name = "local-first"
		}
		t.Run(name, func(t *testing.T) {
			r, _, s := originEvidenceRig(t)
			s.readTranscript = func(string, string) *Transcript {
				t.Error("ambiguous session invoked local transcript reader")
				return &Transcript{}
			}
			localAt := time.Now().UTC().Add(-2 * time.Minute)
			if !localFirst {
				localAt = time.Now().UTC()
			}
			local := ev(localAt.Format(time.RFC3339), "session.started", "T-8", "G-9", "api", "foreign-session", "task", nil)
			local.Harness = "codex"
			writeEvents(t, r.Log.Path, local)
			dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "collision")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			const sentinel = "LOCAL-TRANSCRIPT-MUST-NOT-BE-READ-FOR-AMBIGUOUS-SESSION"
			if err := os.WriteFile(filepath.Join(dir, "foreign-session.jsonl"), []byte(`{"type":"user","message":{"content":"`+sentinel+`"}}`), 0600); err != nil {
				t.Fatal(err)
			}
			paths := []string{"/session?s=foreign-session", "/session?s=foreign-session&view=tools"}
			for _, filter := range []string{"machine=box-a", "machine=worker-c", "harness=codex", "harness=" + Harness} {
				paths = append(paths, "/session?s=foreign-session&"+filter)
			}
			_, taskBody := obsGet(t, s, "/task?k=box-b%2FT-7")
			linked := false
			for _, m := range regexp.MustCompile(`href="([^"]+)"`).FindAllStringSubmatch(taskBody, -1) {
				link, err := url.Parse(html.UnescapeString(m[1]))
				if err == nil && link.Path == "/session" && link.Query().Get("s") == "foreign-session" {
					paths = append(paths, link.RequestURI())
					linked = true
					break
				}
			}
			if !linked {
				t.Fatal("copied task session link missing")
			}
			_, apiBody := obsGet(t, s, "/api/obs/task?k=box-b%2FT-7")
			var trace Trace
			if err := json.Unmarshal([]byte(apiBody), &trace); err != nil {
				t.Fatal(err)
			}
			linked = false
			for _, step := range trace.Steps {
				if step.Links.Session != "" {
					paths = append(paths, step.Links.Session)
					linked = true
				}
			}
			if !linked {
				t.Fatal("task JSON session link missing")
			}
			for _, path := range paths {
				code, body := obsGet(t, s, path)
				if code != http.StatusConflict || strings.Contains(body, sentinel) || !strings.Contains(body, "This session ID exists on two factories; open it from its own factory.") || strings.Contains(body, "own factory..") {
					t.Fatalf("ambiguous session must fail closed, got status %d, transcript exposed %t", code, strings.Contains(body, sentinel))
				}
			}
		})
	}
}

func TestOriginEvidenceProvenanceDoesNotChangeAccounting(t *testing.T) {
	for _, localFirst := range []bool{true, false} {
		local := []Event{ev("", "task.dispatched", "T-1", "G-1", "api", "", "", map[string]any{"machine": "worker-a"}), cost(ev("", "session.ended", "T-1", "G-1", "api", "shared", "task", nil), 2, 11, 12)}
		remote := []Event{ev("", "task.dispatched", "T-7", "G-1", "api", "", "", map[string]any{"machine": "worker-c"}), cost(ev("", "session.ended", "T-7", "G-1", "api", "shared", "task", nil), 3, 21, 22)}
		for i := range local {
			local[i].Machine = "box-a"
			remote[i].Machine = "box-b"
		}
		events := append(append([]Event{}, local...), remote...)
		firstMachine, wantUSD, wantInput := "worker-a", 5.0, int64(50)
		if !localFirst {
			events = append(append([]Event{}, remote...), local...)
			firstMachine, wantUSD, wantInput = "worker-c", 2.0, 11
		}
		now := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
		for i := range events {
			events[i].TS = now.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		}
		o := BuildObs(events, ObsFilter{}, "box-a", map[string]SessUsage{"shared": {USD: 5, Input: 50, Output: 60}}, now)
		x := o.Sessions["shared"]
		if len(o.Tasks) != 2 || len(o.Sessions) != 1 || x.Machine != firstMachine || x.Usage.USD != wantUSD || x.Usage.Input != wantInput {
			t.Fatalf("local-first=%t accounting/placement changed: %+v", localFirst, x)
		}
		for key, machine := range map[string]string{"box-a/T-1": "worker-a", "box-b/T-7": "worker-c"} {
			task := o.Tasks[key]
			if task.Machine != machine || len(task.Sessions) != 1 || task.Row.USD != wantUSD {
				t.Fatalf("local-first=%t task accounting/placement changed: %+v", localFirst, task)
			}
		}
		if !x.OriginConflict {
			t.Fatal("mixed writer provenance was lost")
		}
		data, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "OriginConflict") || strings.Contains(string(data), "origin_conflict") {
			t.Fatal("internal provenance leaked into public session JSON")
		}
	}
}
