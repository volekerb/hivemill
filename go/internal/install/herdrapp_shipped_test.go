package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestHerdrAppShippedModFiles checks the dashboard files --herdr-app copies from plugins/hivemill/herdr-app: the mod is
// not placed in a layout slot by itself, the example config has exactly the documented keys, and data.js has a
// default for every one of them (ported from tests/test_herdr_app_dashboard.py).
func TestHerdrAppShippedModFiles(t *testing.T) {
	root := filepath.Join("..", "..", "..", "plugins", "hivemill", "herdr-app")
	mod := filepath.Join(root, "mods", "hivemill")
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	var manifest struct {
		Place string `json:"place"`
	}
	if err := json.Unmarshal(read(filepath.Join(mod, "mod.json")), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Place != "none" {
		t.Errorf("mod.json place = %q, want none", manifest.Place)
	}

	var example map[string]json.RawMessage
	if err := json.Unmarshal(read(filepath.Join(root, "dashboard.example.json")), &example); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(example))
	for k := range example {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"alerts", "context_pattern", "demo", "factories", "machine_labels", "machines", "projects", "usage_file"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("dashboard.example.json keys = %v, want %v", keys, want)
	}

	src := string(read(filepath.Join(mod, "data.js")))
	for _, k := range keys {
		if !strings.Contains(src, k+":") {
			t.Errorf("data.js DEFAULTS must know every example key: %s", k)
		}
	}
}
