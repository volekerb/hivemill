// Command obs-fixture prepares the throwaway factory home of the obs screenshot scripts (ci/obs_screens.sh,
// ci/obs_work_screens.sh). Every name and number it writes is made up.
//
//	obs-fixture port                           print a free loopback port
//	obs-fixture seed --src DIR --home DIR      copy the event logs of DIR, dated to end yesterday (UTC)
//	obs-fixture seed --work --src DIR --home DIR
//	                                           also add open tasks to the log, and goals, tasks and a question to the
//	                                           factory DB (which `hivemill init` has made)
package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"time"

	_ "modernc.org/sqlite"
)

const usage = "usage: obs-fixture port | obs-fixture seed [--work] --src DIR --home DIR"

func main() {
	os.Exit(run(os.Args[1:], time.Now().UTC(), os.Stdout, os.Stderr))
}

func run(args []string, now time.Time, stdout, stderr io.Writer) int {
	if len(args) == 1 && args[0] == "port" {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			fmt.Fprintln(stderr, "obs-fixture:", err)
			return 1
		}
		defer l.Close()
		fmt.Fprintln(stdout, l.Addr().(*net.TCPAddr).Port)
		return 0
	}
	if len(args) == 0 || args[0] != "seed" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("obs-fixture seed", flag.ContinueOnError)
	fs.SetOutput(stderr)
	src := fs.String("src", "", "the fixture directory")
	home := fs.String("home", "", "the throwaway factory home")
	work := fs.Bool("work", false, "also seed the Work pages")
	if fs.Parse(args[1:]) != nil || fs.NArg() > 0 || *src == "" || *home == "" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	root, err := filepath.Abs(*home) // a file: URL needs an absolute path
	state := filepath.Join(root, "state", "hivemill")
	if err == nil {
		err = copyLogs(*src, state, now)
	}
	if err == nil && *work {
		err = appendEvents(filepath.Join(state, "events.jsonl"), now)
		if err == nil {
			err = seedDB(filepath.Join(root, "db", "factory.db"), now)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "obs-fixture:", err)
		return 1
	}
	return 0
}

var day = regexp.MustCompile(`("ts":")(\d{4}-\d\d-\d\d)`)

// copyLogs writes box-a's log and the log "pulled" from box-b under state. The pages show the last 30 days, so the
// dates move: the newest day becomes yesterday.
func copyLogs(src, state string, now time.Time) error {
	logs := map[string]string{"events.jsonl": "events.jsonl", "box-b/events.jsonl": "obs/box-b/events.jsonl"}
	texts := map[string]string{}
	var newest time.Time
	for name := range logs {
		b, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			return err
		}
		texts[name] = string(b)
		for _, m := range day.FindAllStringSubmatch(string(b), -1) {
			d, err := time.Parse(time.DateOnly, m[2])
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if d.After(newest) {
				newest = d
			}
		}
	}
	if newest.IsZero() {
		return errors.New("the fixture logs have no dates")
	}
	shift := now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -1).Sub(newest)
	for name, text := range texts {
		moved := day.ReplaceAllStringFunc(text, func(s string) string {
			m := day.FindStringSubmatch(s)
			d, _ := time.Parse(time.DateOnly, m[2]) // checked above
			return m[1] + d.Add(shift).Format(time.DateOnly)
		})
		dst := filepath.Join(state, logs[name])
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, []byte(moved), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func ago(now time.Time, hours float64) string {
	return now.UTC().Add(-time.Duration(hours * float64(time.Hour))).Format(time.RFC3339)
}

type m = map[string]any

// appendEvents adds the events of the open and failed tasks to the local log.
func appendEvents(path string, now time.Time) (err error) {
	e := func(hours float64, event, task, goal string, extra ...m) m {
		d := m{"ts": ago(now, hours), "event": event, "task_id": task, "goal_id": goal,
			"project": "demo-app", "harness": "claude-code", "machine": "box-a"}
		for _, x := range extra {
			for k, v := range x {
				d[k] = v
			}
		}
		return d
	}
	session := func(id string) m { return m{"session_id": id, "role": "task"} }
	data := func(d m) m { return m{"data": d} }
	events := []m{
		e(5, "task.dispatched", "T-107", "G-002"), e(4.9, "session.started", "T-107", "G-002", session("s-107")),
		e(9, "task.dispatched", "T-108", "G-002"), e(8.5, "gate.passed", "T-108", "G-002"),
		e(8, "judge.verdict", "T-108", "G-002", data(m{"verdict": "MERGE"})),
		e(3, "run.held", "T-108", "G-002", data(m{"why": "tier T3 is above T2; the owner merges", "pr": "https://github.com/demo-org/demo-app/pull/58"})),
		e(2, "task.dispatched", "T-109", "G-003"), e(1, "gate.passed", "T-109", "G-003"),
		e(20, "task.dispatched", "T-110", "G-003"), e(19.9, "session.started", "T-110", "G-003", session("s-110")),
		e(15, "session.ended", "T-110", "G-003", session("s-110"), m{"cost_usd": 2.4},
			data(m{"input_tokens": 52000, "output_tokens": 9100, "cache_read_tokens": 610000, "cache_write_tokens": 41000})),
		e(15, "task.failed", "T-110", "G-003", data(m{"reason": "gate: the e2e suite timed out"})),
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	enc := json.NewEncoder(f)
	for _, ev := range events {
		if err := enc.Encode(ev); err != nil {
			return err
		}
	}
	return nil
}

// seedDB adds a project with four goals, twelve tasks and a planner question to an existing factory DB.
func seedDB(path string, now time.Time) error {
	q := url.Values{}
	q.Set("mode", "rw")
	q.Add("_pragma", "busy_timeout(30000)")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String())
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op after Commit
	c := ago(now, 72)
	exec := func(query string, args ...any) {
		if err == nil {
			_, err = tx.Exec(query, args...)
		}
	}
	exec(`INSERT OR IGNORE INTO projects(id,name,created) VALUES('demo-app','demo-app',?)`, c)
	for _, g := range []struct {
		id, title, intent, criteria, status string
		priority                            int
	}{
		{"G-001", "Onboarding checklist", "New users finish setup without help.", "1. Every step has a check\n2. The checklist survives a reload", "done", 1},
		{"G-002", "Faster search", "Search answers in under 200 ms for a project of 10k items.\n\nThe index is rebuilt in the background, never on a request.",
			"1. p95 search latency under 200 ms\n2. The index rebuilds in the background\n3. The docs explain the index", "active", 1},
		{"G-003", "Export to CSV", "People take their data with them.", "1. Every table exports\n2. Exports stream", "active", 2},
		{"G-004", "Dark mode for the editor", "", "", "proposed", 3},
	} {
		exec(`INSERT INTO goals(id,project_id,title,intent,success_criteria,status,priority,created,updated) VALUES(?,?,?,?,?,?,?,?,?)`,
			g.id, "demo-app", g.title, g.intent, g.criteria, g.status, g.priority, c, c)
	}
	for _, t := range [][4]string{
		{"T-101", "G-001", "[SC1] Checklist steps", "done"}, {"T-102", "G-001", "[SC2] Keep progress", "done"},
		{"T-103", "G-002", "[SC1] Search index", "done"}, {"T-104", "G-002", "[SC1] Query cache", "done"},
		{"T-105", "G-001", "Step copy", "done"}, {"T-106", "G-002", "Search box", "done"},
		{"T-107", "G-002", "[SC2] Background rebuild", "in_progress"}, {"T-108", "G-002", "Ranking by recency", "in_review"},
		{"T-109", "G-003", "[SC1] CSV writer", "in_review"}, {"T-110", "G-003", "[SC2] Streaming export", "cancelled"},
		{"T-111", "G-002", "[SC3] Index docs", "todo"}, {"T-112", "G-003", "Export button", "blocked"},
	} {
		exec(`INSERT INTO tasks(id,goal_id,title,spec,status,created,updated) VALUES(?,?,?,?,?,?,?)`, t[0], t[1], t[2], "s", t[3], c, c)
	}
	exec(`INSERT INTO hm_asks(ref,project,goal,task,question,asked_by,asked) VALUES('','demo-app','G-002','T-107','Keep the old ranking as a fallback?','planner',?)`, ago(now, 1))
	if err != nil {
		return err
	}
	return tx.Commit()
}
