package hm

import (
	"path/filepath"
	"testing"
)

// The gate runs this package with TMPDIR on a disk, where every fsync of a fresh DB fixture queues behind the load of
// the other gates. Test DBs are thrown away, so they never need to survive a power cut.
func init() { sqliteTestPragmas = []string{"synchronous(OFF)"} }

func TestSQLiteFixturesSkipFsync(t *testing.T) {
	s, err := CreateSQLite(filepath.Join(t.TempDir(), "f.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var mode int
	if err := s.db.QueryRow(`PRAGMA synchronous`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != 0 {
		t.Errorf("synchronous = %d, want 0 (OFF)", mode)
	}
}
