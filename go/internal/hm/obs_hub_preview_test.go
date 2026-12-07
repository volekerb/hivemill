package hm

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Synthetic cached peers only: no preview request may contact a configured URL.
func TestObsFleetPreview(t *testing.T) {
	dir := os.Getenv("OBS_FLEET_PREVIEW")
	if dir == "" {
		t.Skip("OBS_FLEET_PREVIEW is not set")
	}
	first := fleetSummary("r-workshop", "box-a", "Workshop")
	first.NeedsYou[0].Title = "Keep search available during the index migration"
	first.NeedsYou[0].Text = "Should the new search index keep the old ranking available until every project completes a successful warm-up, including projects with a large archive of older documents? The current index is healthy and can serve queries during the transition."
	second := fleetSummary("r-annex", "box-b", "Annex")
	second.NeedsYou[0].Kind = "held"
	second.NeedsYou[0].Task = "T-84"
	second.NeedsYou[0].Key = "box-b/T-84"
	second.NeedsYou[0].Href = "/task?k=box-b%2FT-84"
	second.NeedsYou[0].Title = "Publish the checked CSV export"
	second.NeedsYou[0].Text = "The implementation and checks are complete. Owner approval is required because the export changes a guarded file."
	second.NeedsYou[0].PR = "https://example.com/pull/84"
	h := fleetCachedHub(first, first, second, fleetSummary("r-depot", "box-c", "Depot"), nil, fleetSummary("r-collision", "box-d", "Lab"), fleetSummary("r-collision", "box-e", "Lab alias"))
	h.state[h.Peers[1]].err = "unreachable"
	h.state[h.Peers[3]].okAt = fleetTestNow.Add(-4 * time.Minute)
	h.state[h.Peers[4]].okAt = time.Time{}
	h.state[h.Peers[4]].err = "unreachable"
	handler, err := HubHandler(h, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, theme := range []string{"light", "dark"} {
		code, body := obsGet(t, handler, "/all?theme="+theme)
		if code != 200 || !strings.Contains(body, first.NeedsYou[0].Text) || !strings.Contains(body, "identity conflict") {
			t.Fatalf("incomplete fleet preview: status %d", code)
		}
		if err = os.WriteFile(filepath.Join(dir, "fleet-"+theme+".html"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err = fs.WalkDir(obsFS, "assets/obs", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || strings.HasSuffix(path, ".html") {
			return nil
		}
		data, err := obsFS.ReadFile(path)
		if err != nil {
			return err
		}
		target := filepath.Join(dir, path)
		if err = os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o600)
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("Synthetic fleet previews: %s", dir)
}
