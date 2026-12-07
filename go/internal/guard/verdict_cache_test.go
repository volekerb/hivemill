package guard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// T-2330: the cached guard export is keyed on the bytes read, not on the path. The same path rewritten with other
// content gets a new verdict in both directions, and a file that can no longer be read never reuses the cache.

// rewriteExportKeepCache writes the export as the tick would, without dropping the cache (writeExportRaw drops it).
func rewriteExportKeepCache(t *testing.T, home string, goals map[string]string) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"version": 1, "generated_at": time.Now().UTC().Format(time.RFC3339),
		"config": map[string]string{}, "agent_goals": goals, "task_worktrees": map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "run", "guard-export.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

const verdictCacheCmd = "factory goal show G-005"

func verdictCacheSetup(t *testing.T) string {
	t.Helper()
	clearTermsEnv(t)
	t.Chdir(t.TempDir())
	home := dbHome(t)
	t.Setenv("FACTORY_HOME", home)
	t.Setenv("FACTORY_AGENT", "coder-t-9")
	return home
}

func TestVerdictCacheAllowThenBlock(t *testing.T) {
	home := verdictCacheSetup(t)
	rewriteExportKeepCache(t, home, map[string]string{"coder-t-9": "G-005"})
	if err := checkRole(verdictCacheCmd, "coder"); err != nil {
		t.Fatalf("own goal: %v, want allow", err)
	}
	rewriteExportKeepCache(t, home, map[string]string{"coder-t-9": "G-006"})
	if err := checkRole(verdictCacheCmd, "coder"); err == nil {
		t.Fatal("same path rewritten to another goal: allowed from the cache, want a block")
	}
}

func TestVerdictCacheBlockThenAllow(t *testing.T) {
	home := verdictCacheSetup(t)
	rewriteExportKeepCache(t, home, map[string]string{"coder-t-9": "G-006"})
	if err := checkRole(verdictCacheCmd, "coder"); err == nil {
		t.Fatal("other goal: allowed, want a block")
	}
	rewriteExportKeepCache(t, home, map[string]string{"coder-t-9": "G-005"})
	if err := checkRole(verdictCacheCmd, "coder"); err != nil {
		t.Fatalf("same path rewritten to the own goal: %v, want allow", err)
	}
}

func TestVerdictCacheUnreadableFailsClosed(t *testing.T) {
	home := verdictCacheSetup(t)
	rewriteExportKeepCache(t, home, map[string]string{"coder-t-9": "G-005"})
	if err := checkRole(verdictCacheCmd, "coder"); err != nil {
		t.Fatalf("own goal: %v, want allow", err)
	}
	p := filepath.Join(home, "run", "guard-export.json")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := checkRole(verdictCacheCmd, "coder"); !IsClosed(err) {
		t.Fatalf("export removed after an allow: %v, want a closed refusal", err)
	}
	if err := os.Mkdir(p, 0o700); err != nil { // a directory at the path: the read fails
		t.Fatal(err)
	}
	if err := checkRole(verdictCacheCmd, "coder"); !IsClosed(err) {
		t.Fatalf("export unreadable: %v, want a closed refusal", err)
	}
}

func TestContentKeySameBytesReuseParse(t *testing.T) {
	home := verdictCacheSetup(t)
	rewriteExportKeepCache(t, home, map[string]string{"coder-t-9": "G-005"})
	first, err := loadExport()
	if err != nil {
		t.Fatal(err)
	}
	again, err := loadExport()
	if err != nil {
		t.Fatal(err)
	}
	if first != again {
		t.Error("unchanged bytes parsed again, want the cached parse")
	}
	rewriteExportKeepCache(t, home, map[string]string{"coder-t-9": "G-007"})
	changed, err := loadExport()
	if err != nil {
		t.Fatal(err)
	}
	if changed == first || changed.AgentGoals["coder-t-9"] != "G-007" {
		t.Errorf("changed bytes: goal %q, want G-007 from a fresh parse", changed.AgentGoals["coder-t-9"])
	}
}

func TestContentKeyCachedExportGoesStale(t *testing.T) {
	home := verdictCacheSetup(t)
	rewriteExportKeepCache(t, home, map[string]string{"coder-t-9": "G-005"})
	if _, err := loadExport(); err != nil {
		t.Fatal(err)
	}
	old := guardNow
	t.Cleanup(func() { guardNow = old })
	guardNow = func() time.Time { return time.Now().Add(GuardExportMaxAge + time.Minute) }
	if _, err := loadExport(); !IsClosed(err) {
		t.Errorf("cached export past its age: %v, want a closed refusal", err)
	}
}
