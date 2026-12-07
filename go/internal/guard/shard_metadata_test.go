package guard

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Keep legacy-suite metadata readable until the last consumer (ci/shard.py) is retired.
// The Python tests/ tree is gone (T-2274), so the file is empty; any entry left must name a real module.
// This also catches deleting the final timing entry without removing its comma.
func TestLegacyShardTimingMetadata(t *testing.T) {
	root := g2RepoRoot(t)
	var timings map[string]float64
	if err := json.Unmarshal([]byte(roleAsset(t, "ci/shard_timings.json")), &timings); err != nil {
		t.Fatal(err)
	}
	for name, seconds := range timings {
		if filepath.Base(name) != name || !strings.HasPrefix(name, "test_") || !strings.HasSuffix(name, ".py") {
			t.Errorf("invalid module name %q", name)
			continue
		}
		st, err := os.Stat(filepath.Join(root, "tests", name))
		if err != nil || !st.Mode().IsRegular() {
			t.Errorf("stale timing entry %s: %v", name, err)
		}
		if seconds < 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
			t.Errorf("invalid duration for %s: %v", name, seconds)
		}
	}
}
