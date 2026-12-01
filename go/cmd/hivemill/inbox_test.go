package main

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInboxDoesNotInitializeRunner(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FACTORY_HOME", home)
	t.Setenv("FACTORY_AGENT", "owner")
	t.Setenv("HERDR_PANE_ID", "")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE agents(name TEXT,role TEXT,started TEXT)"); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	if code := Main([]string{"inbox", "--peek"}, strings.NewReader(""), &out, &errs); code != 0 || out.String() != "inbox empty\n" {
		t.Fatalf("%d %s %s", code, &out, &errs)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name LIKE 'hm_%'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("runner initialized: %d %v", n, err)
	}
}
