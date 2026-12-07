package hm

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Optional visual evidence from synthetic data only. It writes the actual handler
// responses and embedded assets so a reviewer can serve the directory locally.
func TestObsFlowBoardPreview(t *testing.T) {
	dir := os.Getenv("OBS_FLOW_BOARD_PREVIEW")
	if dir == "" {
		t.Skip("OBS_FLOW_BOARD_PREVIEW is not set")
	}
	flow := flowHistoryHandler(t)
	demo := shotDemo(t)
	r, sq := testRunner(t, "")
	emptyObsTranscripts(t, r)
	r.Log.Machine = "box-a"
	tallyExec(t, sq, `INSERT INTO projects(id,name,repo_path,gh_repo) VALUES('demo-app','demo-app','/nonexistent','demo-org/demo-app')`)
	tallyExec(t, sq, `INSERT INTO goals(id,project_id,title) VALUES('G-401','demo-app','Reliable search and exports')`)
	for _, task := range []struct{ id, title string }{
		{"T-401", "Keep search results available while the replacement index warms in the background"},
		{"T-402", "Verify exported column names remain readable in every supported spreadsheet application"},
	} {
		tallyExec(t, sq, `INSERT INTO tasks(id,goal_id,title,spec,status,acceptance) VALUES(?,'G-401',?,'spec','in_progress','1. test')`, task.id, task.title)
	}
	now := time.Now().UTC()
	writeEvents(t, r.Log.Path,
		ev(now.Add(-30*time.Minute).Format(time.RFC3339), "task.dispatched", "T-401", "G-401", "demo-app", "", "", nil),
		ev(now.Add(-25*time.Minute).Format(time.RFC3339), "task.dispatched", "T-402", "G-401", "demo-app", "", "", nil),
		ev(now.Add(-10*time.Minute).Format(time.RFC3339), "gate.passed", "T-402", "G-401", "demo-app", "", "", nil))
	board, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	pages := []struct {
		name, path string
		handler    http.Handler
	}{
		{"flow", "/flow?", flow},
		{"timing", "/flow?view=timing&sort=total&dir=desc&", flow},
		{"timing-page-2", "/flow?view=timing&sort=task&dir=asc&p=2&", flow},
		{"board-sparse", "/board?", board},
		{"board-all", "/board?view=all&", board},
		{"board-panel", "/board?t=box-a%2FT-401&", board},
		{"quality", "/quality?", demo.h},
		{"spend", "/spend?", demo.h},
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, page := range pages {
		for _, theme := range []string{"light", "dark"} {
			code, body := obsGet(t, page.handler, page.path+"theme="+theme+"&live=off")
			if code != 200 {
				t.Fatalf("%s: %d", page.name, code)
			}
			if strings.HasPrefix(page.name, "board-") && !strings.Contains(body, "Keep search results available while the replacement index warms in the background") {
				t.Fatalf("%s: synthetic long task title was not rendered", page.name)
			}
			if err := os.WriteFile(filepath.Join(dir, page.name+"-"+theme+".html"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := fs.WalkDir(obsFS, "assets/obs", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || strings.HasSuffix(path, ".html") {
			return nil
		}
		bytes, err := obsFS.ReadFile(path)
		if err != nil {
			return err
		}
		target := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return os.WriteFile(target, bytes, 0o600)
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("Synthetic Flow/Board/stats previews: %s", dir)
}
