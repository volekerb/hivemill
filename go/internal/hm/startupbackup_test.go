package hm

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartupBackupFreshnessAndDamagedSnapshot(t *testing.T) {
	r, s := testRunner(t, "owner")
	if err := s.SetCfg("backup_interval", "off"); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	r.startupBackup(now)
	first := filepath.Join(r.backupDir(), "factory-20260102T030405Z.db")
	if _, err := CheckSnapshot(first); err != nil {
		t.Fatal("startup with scheduled backups off did not preserve the DB", err)
	}
	r.startupBackup(now.Add(4 * time.Minute))
	files, _ := filepath.Glob(filepath.Join(r.backupDir(), "factory-*.db"))
	if len(files) != 1 {
		t.Fatal("a recent valid snapshot was duplicated")
	}
	if err := os.WriteFile(first, []byte("damaged snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.startupBackup(now.Add(4 * time.Minute))
	second := filepath.Join(r.backupDir(), "factory-20260102T030805Z.db")
	if _, err := CheckSnapshot(second); err != nil {
		t.Fatal("a corrupt recent snapshot suppressed a backup", err)
	}
	r.startupBackup(now.Add(10 * time.Minute))
	if _, err := CheckSnapshot(filepath.Join(r.backupDir(), "factory-20260102T031405Z.db")); err != nil {
		t.Fatal("an old snapshot suppressed a startup backup", err)
	}
}

func TestDaemonStartupBackupPrecedesFirstPass(t *testing.T) {
	r, s := testRunner(t, "owner")
	if err := s.SetCfg("backup_interval", "off"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Daemon(ctx); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(r.backupDir(), "factory-*.db"))
	if len(files) != 1 {
		t.Fatal("daemon startup did not take one backup", files)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(files[0])+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM hm_config WHERE key='meta:heartbeat'").Scan(&n); err != nil || n != 0 {
		t.Fatal("backup included the first pass heartbeat", n, err)
	}
	if s.Meta("heartbeat") == "" {
		t.Fatal("daemon did not complete its first pass")
	}
}

func TestDaemonStartupBackupFailureAlertsAndStillStarts(t *testing.T) {
	r, s := testRunner(t, "owner")
	bad := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(bad, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("backup_dir", bad); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCfg("backup_interval", "off"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Daemon(ctx); err != nil {
		t.Fatal("failed backup blocked daemon startup", err)
	}
	if s.Meta("heartbeat") == "" {
		t.Fatal("failed backup prevented the first pass")
	}
	b, err := os.ReadFile(r.Env.AlertLog())
	if err != nil || !strings.Contains(string(b), "hivemill-backup: Startup backup failed") {
		t.Fatal("missing owner alert", err)
	}
	events, _ := r.Log.Read()
	found := false
	for _, event := range events {
		found = found || event.Event == "backup.failed"
	}
	if !found {
		t.Fatal("missing startup backup failure event")
	}
}
