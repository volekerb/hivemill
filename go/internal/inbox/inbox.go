// Package inbox reads the retained mailbox without starting or migrating the old runner.
package inbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type message struct {
	id                                                          int64
	sender, recipient, kind, subject, body, goal, task, created string
	unread                                                      bool
}

// Run opens only an existing DB. It does not create tables or revive old agents.
func Run(ctx context.Context, home string, getenv func(string) string, args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("inbox", flag.ContinueOnError)
	fs.SetOutput(stderr)
	all := fs.Bool("all", false, "include read messages")
	peek := fs.Bool("peek", false, "leave messages unread")
	full := fs.Bool("full", false, "expand reports")
	agent := fs.String("agent", "", "recipient (privileged readers only)")
	show := fs.String("show", "", "show M123 without marking read")
	limit := fs.Int("limit", 50, "maximum displayed messages")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *limit < 1 {
		fmt.Fprintln(stderr, "inbox: unexpected arguments or invalid --limit")
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(stderr, "inbox:", err); return 1 }
	path := filepath.Join(home, "db", "factory.db")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		path = filepath.Join(home, "factory.db")
	}
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Set("mode", "rw")
	q.Add("_pragma", "busy_timeout(5000)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return fail(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	actor := getenv("FACTORY_AGENT")
	pane := getenv("HERDR_PANE_ID")
	if actor == "" && getenv("CLAUDECODE") == "" && pane == "" {
		actor = "owner"
	}
	if (actor == "" || actor == "owner") && pane != "" {
		rows, err := db.QueryContext(ctx, "SELECT name,status FROM agents WHERE pane_id=? AND status IN ('live','done')", pane)
		if err != nil {
			return fail(err)
		}
		var live []string
		registered := false
		for rows.Next() {
			var name, status string
			if err := rows.Scan(&name, &status); err != nil {
				rows.Close()
				return fail(err)
			}
			registered = true
			if status == "live" {
				live = append(live, name)
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return fail(err)
		}
		if actor == "owner" && registered {
			fmt.Fprintln(stderr, "inbox: registered agent pane may not claim owner identity")
			return 3
		}
		if actor == "" && len(live) == 1 {
			actor = live[0]
		}
	}
	if actor == "" || actor == "unknown" {
		return 0
	}
	role := ""
	var started sql.NullString
	err = db.QueryRowContext(ctx, "SELECT role,started FROM agents WHERE name=?", actor).Scan(&role, &started)
	if err != nil && err != sql.ErrNoRows {
		return fail(err)
	}
	privileged := actor == "owner" || role == "boss" || role == "director"
	recipient := actor
	if *agent != "" {
		recipient = *agent
	}
	if recipient != actor && !privileged {
		fmt.Fprintln(stderr, "inbox: may not read another recipient's mailbox")
		return 3
	}
	// New installations have no old messages table. No schema is created here.
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='messages'").Scan(&tables); err != nil {
		return fail(err)
	}
	if tables == 0 {
		if *show != "" {
			fmt.Fprintln(stderr, "inbox: message not found")
			return 2
		}
		fmt.Fprintln(out, "inbox empty")
		return 0
	}
	query := `SELECT id,sender,recipient,kind,subject,coalesce(body,''),coalesce(goal_id,''),coalesce(task_id,''),created,read_at IS NULL FROM messages WHERE `
	var params []any
	if *show != "" {
		token := strings.TrimSpace(*show)
		if strings.HasPrefix(token, "M") || strings.HasPrefix(token, "m") {
			token = token[1:]
		}
		id, err := strconv.ParseInt(token, 10, 64)
		if err != nil || id < 1 {
			fmt.Fprintln(stderr, "inbox: bad message id; use M123 or 123")
			return 2
		}
		query += "id=?"
		params = append(params, id)
	} else {
		query += "recipient=?"
		params = append(params, recipient)
		if !*all {
			query += " AND read_at IS NULL"
		}
		query += " ORDER BY id"
	}
	rows, err := db.QueryContext(ctx, query, params...)
	if err != nil {
		return fail(err)
	}
	var msgs []message
	for rows.Next() {
		var m message
		if err := rows.Scan(&m.id, &m.sender, &m.recipient, &m.kind, &m.subject, &m.body, &m.goal, &m.task, &m.created, &m.unread); err != nil {
			rows.Close()
			return fail(err)
		}
		msgs = append(msgs, m)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return fail(err)
	}
	if *show != "" && (len(msgs) == 0) {
		fmt.Fprintln(stderr, "inbox: message not found")
		return 2
	}
	if *show != "" && !privileged && msgs[0].sender != actor && msgs[0].recipient != actor {
		fmt.Fprintln(stderr, "inbox: not your message")
		return 3
	}
	if recipient != actor {
		role, started = "", sql.NullString{}
		err = db.QueryRowContext(ctx, "SELECT role,started FROM agents WHERE name=?", recipient).Scan(&role, &started)
		if err != nil && err != sql.ErrNoRows {
			return fail(err)
		}
	}
	hq := role == "boss" || role == "director" || role == "lead" || recipient == "boss"
	var text strings.Builder
	if len(msgs) == 0 {
		text.WriteString("inbox empty\n")
	}
	if *show == "" && len(msgs) > *limit {
		hidden := 0
		for _, m := range msgs[:len(msgs)-*limit] {
			if m.unread {
				hidden++
			}
		}
		if hidden > 0 {
			fmt.Fprintf(&text, "(%d older unread not shown; run hivemill inbox again or --all)\n", hidden)
		}
		msgs = msgs[len(msgs)-*limit:]
	}
	var stale []message
	for _, m := range msgs {
		fmt.Fprintf(&text, "── M%d [%s] from %s @ %s", m.id, m.kind, m.sender, m.created)
		if m.goal != "" {
			fmt.Fprintf(&text, " goal=%s", m.goal)
		}
		if m.task != "" {
			fmt.Fprintf(&text, " task=%s", m.task)
		}
		text.WriteByte('\n')
		if *show == "" && m.unread && m.kind == "decision" && m.subject == "STOP" && predates(m.created, started.String) {
			stale = append(stale, m)
			fmt.Fprintf(&text, "   [stale: sent to an earlier pane] %s\n   This order was sent %s, before your pane started (%s). It was for an earlier pane named %s, not for you.\n   Carry on with your task. Full text: hivemill inbox --show M%d\n", m.subject, m.created, started.String, recipient, m.id)
			continue
		}
		fmt.Fprintf(&text, "   %s\n", m.subject)
		lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(m.body, "\r\n", "\n"), "\n"), "\n")
		if *show == "" && !*full && hq && m.kind == "report" && !strings.HasPrefix(strings.ToLower(m.subject), "daily digest") && (len(lines) > 3 || len([]rune(m.body)) > 400) {
			first := ""
			for _, line := range lines {
				if strings.TrimSpace(line) != "" {
					first = strings.TrimSpace(line)
					break
				}
			}
			runes := []rune(first)
			if len(runes) > 200 {
				first = string(runes[:200])
			}
			more := "truncated"
			if len(lines) > 1 {
				more = fmt.Sprintf("+%d lines", len(lines)-1)
			}
			fmt.Fprintf(&text, "   %s\n   (%s: hivemill inbox --show M%d)\n", first, more, m.id)
		} else if m.body != "" {
			for _, line := range lines {
				if strings.TrimSpace(line) != "" {
					text.WriteString("   ")
				}
				text.WriteString(line + "\n")
			}
		}
	}
	// Failed output must not acknowledge unseen mail.
	if n, err := io.WriteString(out, text.String()); err != nil {
		return fail(err)
	} else if n != text.Len() {
		return fail(io.ErrShortWrite)
	}
	if *show != "" || *peek || recipient != actor || len(msgs) == 0 {
		return 0
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	now := time.Now().Format(time.RFC3339)
	acknowledged := map[int64]bool{}
	for _, m := range msgs {
		result, err := tx.ExecContext(ctx, "UPDATE messages SET read_at=? WHERE id=? AND recipient=? AND read_at IS NULL", now, m.id, actor)
		if err != nil {
			return fail(err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return fail(err)
		}
		acknowledged[m.id] = n == 1
	}
	for _, m := range stale {
		if !acknowledged[m.id] {
			continue
		}
		detail, _ := json.Marshal(map[string]any{"agent": actor, "message": m.id, "sent": m.created, "started": started.String, "by": "inbox"})
		if _, err = tx.ExecContext(ctx, "INSERT INTO events(ts,actor,entity,entity_id,action,detail) VALUES(?,?,'agent',?,'stop-stale-dropped',?)", now, actor, actor, string(detail)); err != nil {
			return fail(err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fail(err)
	}
	return 0
}

func predates(sent, started string) bool {
	parse := func(s string) (time.Time, error) {
		if t, e := time.Parse(time.RFC3339Nano, s); e == nil {
			return t, nil
		}
		return time.ParseInLocation("2006-01-02T15:04:05", s, time.Now().Location())
	}
	a, e := parse(sent)
	b, f := parse(started)
	return e == nil && f == nil && a.Before(b)
}
