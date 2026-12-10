package hm

import (
	"os"
	"testing"
)

// Pinned fake host readings: no test in this package reads the live host (lesson L-065). A test that needs other
// values sets its own and restores them, as railReadings does.
const (
	pinnedMemMB   = 8192
	pinnedSwapMB  = 0
	pinnedDiskTot = uint64(1000 << 30)
	pinnedDiskAvl = uint64(900 << 30)
)

var pinnedLoad = Load{Avg: 0.5, CPUs: 4}

func TestMain(m *testing.M) {
	MemAvailableMB = func() int { return pinnedMemMB }
	LocalSwapMB = func() int { return pinnedSwapMB }
	LocalLoad = func() Load { return pinnedLoad }
	LocalDiskUse = func(string) (uint64, uint64, error) { return pinnedDiskTot, pinnedDiskAvl, nil }
	os.Exit(m.Run())
}

func TestHostProbesPinnedInTests(t *testing.T) {
	if got := MemAvailableMB(); got != pinnedMemMB {
		t.Errorf("MemAvailableMB = %d, want %d", got, pinnedMemMB)
	}
	if got := LocalSwapMB(); got != pinnedSwapMB {
		t.Errorf("LocalSwapMB = %d, want %d", got, pinnedSwapMB)
	}
	if got := LocalLoad(); got != pinnedLoad {
		t.Errorf("LocalLoad = %+v, want %+v", got, pinnedLoad)
	}
	tot, avl, err := (&Runner{}).diskUse(t.TempDir())
	if err != nil || tot != pinnedDiskTot || avl != pinnedDiskAvl {
		t.Errorf("diskUse = %d, %d, %v; want %d, %d, nil", tot, avl, err, pinnedDiskTot, pinnedDiskAvl)
	}
}
