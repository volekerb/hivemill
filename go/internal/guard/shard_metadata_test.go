package guard

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// The legacy shard metadata had no consumer left once the Python tests/ tree and ci/shard.py were retired (T-2274),
// so the file is deleted: it must not come back, since any entry would name a deleted module.
func TestLegacyShardTimingMetadata(t *testing.T) {
	_, err := os.Stat(filepath.Join(g2RepoRoot(t), "ci/shard_timings.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ci/shard_timings.json must not exist now that tests/ is deleted, stat err: %v", err)
	}
}
