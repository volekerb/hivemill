package guard

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// Test-only replacement for the retired spawn package's settings renderer.
// Keep JSON escaping and unknown-token refusal: template mistakes must not silently lose deny rules.
func gtSettingsFromDir(rolesDir, role, liveHome, home, config string) (string, error) {
	path := filepath.Join(rolesDir, "settings", role+".json.in")
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		return "", fmt.Errorf("settings template %s is not UTF-8", path)
	}
	text := string(b)
	for _, token := range [][2]string{{"@FACTORY_LIVE_HOME@", liveHome}, {"@FACTORY_HOME_DIR@", home}, {"@FACTORY_USER_CONFIG@", config}} {
		escaped, err := json.Marshal(token[1])
		if err != nil {
			return "", err
		}
		text = strings.ReplaceAll(text, token[0], string(escaped[1:len(escaped)-1]))
	}
	if !json.Valid([]byte(text)) {
		return "", fmt.Errorf("settings template %s renders to invalid JSON", path)
	}
	if strings.Contains(text, "@FACTORY_") {
		return "", fmt.Errorf("settings template %s has an unknown token", path)
	}
	return text, nil
}

func TestSettingsRendererPreservesEscapingAndRefusals(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "settings")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "test.json.in")
	render := func(src string) (string, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
		return gtSettingsFromDir(root, "test", `/example/"quoted\path`, "/example/home", "/example/config")
	}
	out, err := render(`{"path":"@FACTORY_LIVE_HOME@"}`)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got["path"] != `/example/"quoted\path` {
		t.Fatal("path changed during escaping")
	}
	for _, bad := range []string{`{"path":"@FACTORY_UNKNOWN@"}`, `{"path":`, string([]byte{0xff})} {
		if _, err := render(bad); err == nil {
			t.Fatalf("accepted invalid template %q", bad)
		}
	}
}
