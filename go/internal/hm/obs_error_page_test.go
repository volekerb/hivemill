package hm

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// brokenLogRunner is a runner whose event log cannot be read: its path is a directory.
func brokenLogRunner(t *testing.T) *Runner {
	t.Helper()
	r, _ := testRunner(t, "")
	_ = os.Remove(r.Log.Path)
	if err := os.MkdirAll(r.Log.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestObsLoadFailureInShell(t *testing.T) {
	h, err := brokenLogRunner(t).ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/board", "/spend"} {
		code, body := obsGet(t, h, path)
		if code != http.StatusInternalServerError {
			t.Fatalf("%s: status %d, want 500", path, code)
		}
		for _, want := range []string{`<aside class="side">`, `<header class="top">`, `class="bad">obs: `, "reload to retry", `<a href="/">Back to Overview</a>`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the error page lacks %q\n%s", path, want, body)
			}
		}
		if strings.Contains(body, "<script") {
			t.Errorf("%s: the error page has a script", path)
		}
	}
}

func TestObsLoadFailureAPIAndFallback(t *testing.T) {
	r := brokenLogRunner(t)
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	code, body := obsGet(t, h, "/api/obs/spend")
	if code != http.StatusInternalServerError || !strings.HasPrefix(body, "obs: ") || strings.Contains(body, "<") {
		t.Errorf("a JSON route keeps the plain error: %d %q", code, body)
	}
	// a shell that cannot render falls back to the plain text
	s := h.(*obsServer)
	s.tmpl = template.Must(template.New("page.html").Parse("{{.NoSuchField}}"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil))
	if rec.Code != http.StatusInternalServerError || !strings.HasPrefix(rec.Body.String(), "obs: ") || strings.Contains(rec.Body.String(), "<") {
		t.Errorf("a failing shell falls back to plain text: %d %q", rec.Code, rec.Body.String())
	}
}
