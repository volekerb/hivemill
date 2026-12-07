package hm

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const transcriptFixture = `{"type":"user","message":{"role":"user","content":"Please fix the <b>parser</b>"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Reading the file now."},{"type":"tool_use","id":"tu1","name":"Read","input":{"file_path":"/repo/a.go"}}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"package a // RESULT-ONE"}]}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"tu2","name":"Bash","input":{"command":"go test ./..."}}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu2","content":[{"type":"text","text":"ok RESULT-TWO"}]}]}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"Done, the parser is fixed."}]}}
`

func obsTranscriptServer(t *testing.T, fixture string, gz bool) func(string) (int, string) {
	t.Helper()
	r, _ := obsRunner(t)
	if fixture != "" {
		dir := filepath.Join(r.Env.UserHome, ".claude", "projects", "proj")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if gz {
			f, err := os.Create(filepath.Join(dir, "s-task-1.jsonl.gz"))
			if err != nil {
				t.Fatal(err)
			}
			zw := gzip.NewWriter(f)
			_, _ = zw.Write([]byte(fixture))
			_ = zw.Close()
			_ = f.Close()
		} else if err := os.WriteFile(filepath.Join(dir, "s-task-1.jsonl"), []byte(fixture), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	return func(target string) (int, string) { return obsGet(t, h, target) }
}

func TestObsTranscript(t *testing.T) {
	t.Parallel()
	for _, gz := range []bool{false, true} {
		get := obsTranscriptServer(t, transcriptFixture, gz)
		code, body := get("/session?s=s-task-1")
		if code != 200 {
			t.Fatalf("gz=%v status %d", gz, code)
		}
		for _, want := range []string{"Please fix the &lt;b&gt;parser&lt;/b&gt;", "Reading the file now.", "Done, the parser is fixed.",
			"<b>Read</b>", "<b>Bash</b>", "RESULT-ONE", "RESULT-TWO", "go test ./..."} {
			if !strings.Contains(body, want) {
				t.Errorf("gz=%v: page lacks %q", gz, want)
			}
		}
		tools := regexp.MustCompile(`<details class="tool">`).FindAllString(body, -1)
		if len(tools) != 2 {
			t.Errorf("gz=%v: %d closed tool details, want 2", gz, len(tools))
		}
		if strings.Contains(body, "<script") {
			t.Error("the page has no script")
		}
	}
}

func TestObsTranscriptCapsAndScrubs(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"type":"user","message":{"content":"` + strings.Repeat("x", transcriptTextCap+100) + `"}}` + "\n")
	for i := 0; i < transcriptTurnCap+5; i++ {
		sb.WriteString(`{"type":"assistant","message":{"content":[{"type":"text","text":"turn"}]}}` + "\n")
	}
	home := t.TempDir()
	p := filepath.Join(home, ".claude", "projects", "p")
	_ = os.MkdirAll(p, 0o755)
	_ = os.WriteFile(filepath.Join(p, "sid.jsonl"), []byte(sb.String()), 0o644)
	tr := SessionTranscript(home, "sid")
	if len(tr.Turns) != transcriptTurnCap || tr.Omitted != 6 {
		t.Fatalf("turns %d omitted %d", len(tr.Turns), tr.Omitted)
	}
	long, cut := capText(strings.Repeat("é", transcriptTextCap))
	if !cut || len(long) > transcriptTextCap {
		t.Fatalf("cap: %d %v", len(long), cut)
	}
	kind := "PRIV" + "ATE KEY"
	pem := "-----BEGIN " + kind + "-----\nabc\n-----END " + kind + "-----"
	if s, _ := capText("k " + pem); strings.Contains(s, "abc") {
		t.Fatal("secrets are scrubbed")
	}
}

func TestObsTranscriptMissing(t *testing.T) {
	get := obsTranscriptServer(t, "", false)
	code, body := get("/session?s=s-task-1")
	if code != 200 || !strings.Contains(body, "No transcript of this session is on this machine") {
		t.Fatalf("missing transcript: %d\n%s", code, body)
	}
	if got := SessionTranscript(t.TempDir(), "../x").Missing; got == "" {
		t.Fatal("a path-like id has no transcript")
	}
}
