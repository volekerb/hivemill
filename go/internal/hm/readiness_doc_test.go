package hm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadinessDocComplete(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/releases/v0.6.0-readiness.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	for _, h := range []string{"SC1 canary flow", "SC2 owner questions", "SC3 UI", "SC4 fresh install", "SC5 blockers", "Release conditions"} {
		if !strings.Contains(doc, "\n## "+h+"\n") {
			t.Errorf("no section heading %q", "## "+h)
		}
	}
	shots, err := filepath.Glob(readinessShotDir + "/*.png")
	if err != nil || len(shots) == 0 {
		t.Fatalf("no screenshots in %s: %v", readinessShotDir, err)
	}
	for _, s := range shots {
		if link := "](img/v0.6.0/" + filepath.Base(s) + ")"; !strings.Contains(doc, link) {
			t.Errorf("screenshot %s is not linked: want a link ending %s", filepath.Base(s), link)
		}
	}
}
