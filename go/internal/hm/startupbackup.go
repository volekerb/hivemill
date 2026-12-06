package hm

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const startupBackupAge = 5 * time.Minute

// startupBackup protects the pre-pass database on every restart, independently
// of backup_interval. A recent, readable snapshot avoids a restart-loop copy.
// A backup failure is visible to the owner but must not stop the daemon.
func (r *Runner) startupBackup(now time.Time) {
	paths, err := filepath.Glob(filepath.Join(r.backupDir(), "factory-*.db"))
	if err == nil {
		for i := len(paths) - 1; i >= 0; i-- {
			p := paths[i]
			stamp := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(p), "factory-"), ".db")
			at, err := time.Parse("20060102T150405Z", stamp)
			if err != nil || at.After(now) || now.Sub(at) > startupBackupAge {
				continue
			}
			st, err := os.Lstat(p)
			if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
				continue
			}
			if _, err := CheckSnapshot(p); err == nil {
				return
			}
		}
	}
	if _, err := r.Backup(now); err != nil {
		text := fmt.Sprintf("Startup backup failed: %v. The daemon is starting; check the backup directory and take hivemill backup when it is writable.", err)
		r.printf("%s\n", text)
		if logErr := r.Log.Emit("backup.failed", nil, Event{Data: map[string]any{"when": "startup", "error": err.Error()}}); logErr != nil {
			r.printf("startup backup event: %v\n", logErr)
		}
		r.ownerAlert("hivemill-backup", text)
	}
}
