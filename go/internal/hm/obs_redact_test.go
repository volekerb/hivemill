package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// redactFixture writes a prompt for T-4 and a transcript for s-task-1 that both carry the term "Acme Corp" in
// different cases, and returns a getter for the pages and their JSON.
func redactFixture(t *testing.T, termsFile func(dir string) string) (*SQLite, func(string) string) {
	t.Helper()
	r, s := summaryRunner(t)
	dir := filepath.Join(r.Env.StateDir(), "prompts", "T-4")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "001-first.txt"), []byte("Build it for ACME corp, then tell acme CORP."), 0o600)
	at := time.Now().UTC().Add(-80 * time.Minute).Format(time.RFC3339)
	writeEvents(t, r.Log.Path,
		ev(at, "prompt.sent", "T-4", "G-1", "www", "", "task", map[string]any{"kind": "first", "path": "prompts/T-4/001-first.txt"}),
		ev(at, "session.started", "T-4", "G-1", "www", "s-task-1", "task", nil))
	tdir := filepath.Join(r.Env.UserHome, ".claude", "projects", "proj")
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	tx := `{"type":"user","message":{"role":"user","content":"Call Acme Corp about it"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Writing to acme corp."},{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"echo ACME CORP"}}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"acme corp"}]}}
`
	if err := os.WriteFile(filepath.Join(tdir, "s-task-1.jsonl"), []byte(tx), 0o644); err != nil {
		t.Fatal(err)
	}
	if f := termsFile(t.TempDir()); f != "" {
		if err := s.SetFactoryCfg("scrub_terms_file", f); err != nil {
			t.Fatal(err)
		}
	}
	return s, func(target string) string { return pageBody(t, r, target) }
}

func TestObsRedactOwnerTerms(t *testing.T) {
	var file string
	_, get := redactFixture(t, func(dir string) string {
		file = filepath.Join(dir, "terms.txt")
		if err := os.WriteFile(file, []byte("  Acme Corp  \n\nAcme\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	})
	for _, target := range []string{"/task?k=box-a%2FT-4&view=history", "/api/obs/v1/task?k=box-a%2FT-4", "/session?s=s-task-1", "/session?s=s-task-1&view=tools"} {
		body := get(target)
		if strings.Contains(strings.ToLower(body), "acme") {
			t.Errorf("%s shows a term:\n%s", target, body)
		}
		if !strings.Contains(body, "[redacted]") {
			t.Errorf("%s lacks [redacted]", target)
		}
		if strings.Contains(body, "not redacted") {
			t.Errorf("%s says terms are not redacted though they are", target)
		}
	}
	// the cache follows the file: a new term shows on the next request
	if err := os.WriteFile(file, []byte("Acme Corp\nbuild\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(file, later, later)
	if body := get("/api/obs/v1/task?k=box-a%2FT-4"); strings.Contains(body, "Build it") || !strings.Contains(body, "[redacted] it for") {
		t.Errorf("a changed terms file is not picked up: %s", body)
	}
}

func TestObsRedactUnreadableWithholds(t *testing.T) {
	_, get := redactFixture(t, func(dir string) string { return filepath.Join(dir, "missing.txt") })
	for _, target := range []string{"/task?k=box-a%2FT-4&view=history", "/api/obs/v1/task?k=box-a%2FT-4", "/session?s=s-task-1", "/session?s=s-task-1&view=tools"} {
		body := get(target)
		if strings.Contains(strings.ToLower(body), "acme") || strings.Contains(body, "Build it") || strings.Contains(body, "Writing to") {
			t.Errorf("%s shows a text though the terms file is unreadable:\n%s", target, body)
		}
		if !strings.Contains(body, "Withheld") {
			t.Errorf("%s does not say why the text is withheld", target)
		}
	}
}

func TestObsRedactNoTermsFileSaysSo(t *testing.T) {
	_, get := redactFixture(t, func(string) string { return "" })
	for _, target := range []string{"/task?k=box-a%2FT-4&view=history", "/session?s=s-task-1", "/session?s=s-task-1&view=tools"} {
		body := get(target)
		if !strings.Contains(body, "Owner terms are not redacted") {
			t.Errorf("%s lacks the not-redacted line", target)
		}
	}
	if body := get("/task?k=box-a%2FT-4&view=history"); !strings.Contains(body, "ACME corp") {
		t.Error("without a terms file the prompt renders as today")
	}
}

func TestObsRedactTitleAndSpacing(t *testing.T) {
	r, s := summaryRunner(t)
	if _, err := s.db.Exec(`INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES('T-4','G-001','Portal for Acme   Corp','spec','in_review','1. x. cmd:true => exit 0')`); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "terms.txt")
	_ = os.WriteFile(f, []byte("Acme Corp\n"), 0o600)
	_ = s.SetFactoryCfg("scrub_terms_file", f)
	for _, target := range []string{"/task?k=box-a%2FT-4&view=history", "/api/obs/v1/task?k=box-a%2FT-4"} {
		if body := pageBody(t, r, target); strings.Contains(strings.ToLower(body), "acme") || !strings.Contains(body, "Portal for [redacted]") {
			t.Errorf("%s: title not redacted", target)
		}
	}
}
