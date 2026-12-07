package guard

import (
	"encoding/json"
	"testing"
)

// Keep legacy-suite metadata readable until the last consumer (ci/shard.py) is retired.
// The Python tests/ tree is gone (T-2274), so the file must stay an empty object: any entry would name a deleted module.
// This also catches a malformed file (for example a trailing comma).
func TestLegacyShardTimingMetadata(t *testing.T) {
	var timings map[string]float64
	if err := json.Unmarshal([]byte(roleAsset(t, "ci/shard_timings.json")), &timings); err != nil {
		t.Fatal(err)
	}
	if timings == nil || len(timings) != 0 {
		t.Fatalf("ci/shard_timings.json must be {} now that tests/ is deleted, got %v", timings)
	}
}
