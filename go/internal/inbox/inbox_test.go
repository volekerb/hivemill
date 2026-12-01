package inbox

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) (string, *sql.DB) {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "db"), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	_, err = db.Exec(`CREATE TABLE agents(name TEXT,role TEXT,started TEXT,pane_id TEXT,status TEXT);
 CREATE TABLE messages(id INTEGER PRIMARY KEY,sender TEXT,recipient TEXT,kind TEXT,subject TEXT,body TEXT,goal_id TEXT,task_id TEXT,created TEXT,read_at TEXT);
 CREATE TABLE events(ts TEXT,actor TEXT,entity TEXT,entity_id TEXT,action TEXT,detail TEXT);
 INSERT INTO agents VALUES ('boss','boss','2026-12-01T10:00:00Z','pane-b','live'),('worker','coder',NULL,'pane-w','live');
 INSERT INTO messages VALUES(1,'worker','boss','msg','first','body',NULL,NULL,'2026-12-01T09:00:00Z',NULL),
 (2,'worker','boss','decision','STOP','old stop',NULL,NULL,'2026-12-01T09:00:00Z',NULL),
 (3,'boss','worker','msg','private','worker body',NULL,NULL,'2026-12-01T11:00:00Z',NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	return home, db
}
func run(t *testing.T, home string, env map[string]string, args ...string) (int, string, string) {
	t.Helper()
	var out, err bytes.Buffer
	code := Run(context.Background(), home, func(k string) string { return env[k] }, args, &out, &err)
	return code, out.String(), err.String()
}
func unread(t *testing.T, db *sql.DB, id int) bool {
	t.Helper()
	var n bool
	if err := db.QueryRow("SELECT read_at IS NULL FROM messages WHERE id=?", id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
func TestOwnMailboxAcknowledgement(t *testing.T) {
	home, db := fixture(t)
	code, out, err := run(t, home, map[string]string{"FACTORY_AGENT": "boss"}, "--limit", "1")
	if code != 0 || !strings.Contains(out, "1 older unread") || !strings.Contains(out, "[stale: sent to an earlier pane]") {
		t.Fatalf("%d %s %s", code, out, err)
	}
	if !unread(t, db, 1) || unread(t, db, 2) || !unread(t, db, 3) {
		t.Fatal("wrong messages acknowledged")
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM events WHERE action='stop-stale-dropped'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("events %d %v", n, err)
	}
	code, out, err = run(t, home, map[string]string{"FACTORY_AGENT": "boss"})
	if code != 0 || !strings.Contains(out, "first") || unread(t, db, 1) {
		t.Fatalf("%d %s %s", code, out, err)
	}
}
func TestReadOnlyViews(t *testing.T) {
	for _, args := range [][]string{{"--peek"}, {"--show", "M2"}, {"--agent", "worker"}, {"--all", "--peek"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			home, db := fixture(t)
			code, _, err := run(t, home, map[string]string{"FACTORY_AGENT": "boss"}, args...)
			if code != 0 {
				t.Fatal(err)
			}
			for _, id := range []int{1, 2, 3} {
				if !unread(t, db, id) {
					t.Fatal("view acknowledged mail")
				}
			}
		})
	}
}
func TestIdentityAndVisibility(t *testing.T) {
	cases := []struct {
		name   string
		env    map[string]string
		args   []string
		code   int
		silent bool
	}{
		{"unknown", map[string]string{"CLAUDECODE": "1"}, nil, 0, true},
		{"recovered", map[string]string{"HERDR_PANE_ID": "pane-b"}, []string{"--peek"}, 0, false},
		{"owner spoof", map[string]string{"HERDR_PANE_ID": "pane-b", "FACTORY_AGENT": "owner"}, nil, 3, true},
		{"other mailbox", map[string]string{"FACTORY_AGENT": "worker"}, []string{"--agent", "boss"}, 3, true},
		{"unrelated show", map[string]string{"FACTORY_AGENT": "stranger"}, []string{"--show", "M1"}, 3, true},
		{"sender show", map[string]string{"FACTORY_AGENT": "worker"}, []string{"--show", "M1"}, 0, false},
		{"invalid id", map[string]string{"FACTORY_AGENT": "boss"}, []string{"--show", "MM1"}, 2, true},
		{"invalid limit", map[string]string{"FACTORY_AGENT": "boss"}, []string{"--limit", "0"}, 2, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home, db := fixture(t)
			code, out, err := run(t, home, c.env, c.args...)
			if code != c.code || (c.silent && out != "") {
				t.Fatalf("%d %q %q", code, out, err)
			}
			for _, id := range []int{1, 2, 3} {
				if !unread(t, db, id) {
					t.Fatal("identity/view check marked mail read")
				}
			}
		})
	}
}
func TestReportsAndCurrentStops(t *testing.T) {
	home, db := fixture(t)
	body := strings.Repeat("é", 220) + "\nsecond\nthird\nfourth"
	if _, err := db.Exec("UPDATE messages SET kind='report',body=? WHERE id=1", body); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--peek"}, {"--peek", "--full"}, {"--show", "M1"}} {
		code, out, err := run(t, home, map[string]string{"FACTORY_AGENT": "boss"}, args...)
		if code != 0 {
			t.Fatal(err)
		}
		if len(args) == 1 {
			if !strings.Contains(out, "+3 lines") || strings.Contains(out, "fourth") {
				t.Fatal(out)
			}
		} else if !strings.Contains(out, "fourth") {
			t.Fatal(out)
		}
	}
	if _, err := db.Exec("UPDATE messages SET created='bad timestamp' WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	_, out, _ := run(t, home, map[string]string{"FACTORY_AGENT": "boss"}, "--peek")
	if strings.Contains(out, "[stale:") || !strings.Contains(out, "old stop") {
		t.Fatal(out)
	}
}

type failedWriter struct{}

func (failedWriter) Write([]byte) (int, error) { return 0, errors.New("output unavailable") }
func TestFailureDoesNotAcknowledge(t *testing.T) {
	home, db := fixture(t)
	var err bytes.Buffer
	if code := Run(context.Background(), home, func(k string) string {
		if k == "FACTORY_AGENT" {
			return "boss"
		}
		return ""
	}, nil, failedWriter{}, &err); code != 1 {
		t.Fatal(code)
	}
	if !unread(t, db, 1) || !unread(t, db, 2) {
		t.Fatal("failed output consumed messages")
	}
	if _, err := db.Exec("DROP TABLE events"); err != nil {
		t.Fatal(err)
	}
	code, _, _ := run(t, home, map[string]string{"FACTORY_AGENT": "boss"})
	if code != 1 || !unread(t, db, 1) || !unread(t, db, 2) {
		t.Fatal("failed audit did not roll back acknowledgements")
	}
}
func TestNoSchemaCreationAndLegacyPath(t *testing.T) {
	home, db := fixture(t)
	db.Close()
	if err := os.Rename(filepath.Join(home, "db", "factory.db"), filepath.Join(home, "factory.db")); err != nil {
		t.Fatal(err)
	}
	code, out, err := run(t, home, map[string]string{"FACTORY_AGENT": "boss"}, "--peek")
	if code != 0 || !strings.Contains(out, "first") {
		t.Fatalf("%d %s %s", code, out, err)
	}
	empty := t.TempDir()
	code, _, _ = run(t, empty, map[string]string{"FACTORY_AGENT": "owner"})
	if code != 1 {
		t.Fatal(code)
	}
	entries, e := os.ReadDir(empty)
	if e != nil || len(entries) != 0 {
		t.Fatalf("created state: %v %v", entries, e)
	}
}

func TestFreshSchemaAndAmbiguousPane(t *testing.T) {
	home, db := fixture(t)
	if _, err := db.Exec("INSERT INTO agents VALUES ('second','coder',NULL,'pane-b','live')"); err != nil {
		t.Fatal(err)
	}
	code, out, err := run(t, home, map[string]string{"HERDR_PANE_ID": "pane-b"})
	if code != 0 || out != "" {
		t.Fatalf("ambiguous identity %d %q %q", code, out, err)
	}
	if !unread(t, db, 1) || !unread(t, db, 2) {
		t.Fatal("ambiguous pane consumed mail")
	}
	if _, err := db.Exec("DROP TABLE messages"); err != nil {
		t.Fatal(err)
	}
	code, out, err = run(t, home, map[string]string{"FACTORY_AGENT": "owner"})
	if code != 0 || out != "inbox empty\n" {
		t.Fatalf("fresh schema %d %q %q", code, out, err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='messages'").Scan(&n); err != nil || n != 0 {
		t.Fatal("created legacy schema", err)
	}
}

type outputFunc func([]byte) (int, error)

func (f outputFunc) Write(b []byte) (int, error) { return f(b) }
func TestConcurrentAcknowledgementHasNoDuplicateAudit(t *testing.T) {
	home, db := fixture(t)
	writer := outputFunc(func(b []byte) (int, error) {
		_, err := db.Exec("UPDATE messages SET read_at='already read' WHERE id=2")
		return len(b), err
	})
	var errs bytes.Buffer
	code := Run(context.Background(), home, func(k string) string {
		if k == "FACTORY_AGENT" {
			return "boss"
		}
		return ""
	}, nil, writer, &errs)
	if code != 0 {
		t.Fatal(code, errs.String())
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM events").Scan(&n); err != nil || n != 0 {
		t.Fatal("duplicate stale audit", n, err)
	}
}
