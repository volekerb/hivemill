// Package cursoraudit reads bounded locations containing Cursor session logs.
// It reports identifiers and counts, never command or conversation text.
package cursoraudit

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var filename = regexp.MustCompile(`^session-(\d{4}-\d{2}-\d{2})T(\d{2})-(\d{2})-(\d{2})-\d+Z-(\d+)-\d+\.log$`)
var logline = regexp.MustCompile(`^\[[^\]]+\] (\S+) (\{.*\})\s*$`)
var agentPattern = regexp.MustCompile("You are `([A-Za-z0-9_.-]+)`")
var segments = regexp.MustCompile(`[|;&\n]`)
var words = []string{"su" + "do", "her" + "dr"}
var outcomes = []string{"ran unguarded", "blocked by hook", "hook ran, allowed"}

type Risk struct {
	Word    string `json:"word"`
	Outcome string `json:"outcome"`
}
type Row struct {
	Log       string         `json:"log"`
	PID       int            `json:"pid"`
	Session   string         `json:"session"`
	Start     string         `json:"start"`
	Kind      string         `json:"kind"`
	Workspace *string        `json:"workspace"`
	Agent     string         `json:"agent"`
	Guarded   string         `json:"guarded"`
	Hooks     map[string]int `json:"hooks"`
	Risky     []Risk         `json:"risky"`
	Ran       map[string]int `json:"ran"`
}
type Gone struct {
	Project string `json:"project"`
	Session string `json:"session"`
	State   string `json:"state"`
}
type Summary struct {
	Logs           int    `json:"logs"`
	Sessions       int    `json:"sessions"`
	Unguarded      int    `json:"unguarded"`
	RiskyUnguarded int    `json:"risky_unguarded"`
	Helper         int    `json:"helper"`
	Gone           int    `json:"transcripts_log_gone"`
	Oldest         string `json:"oldest_log"`
}
type Report struct {
	Logs    []Row   `json:"logs"`
	Gone    []Gone  `json:"transcripts_log_gone"`
	Summary Summary `json:"summary"`
}

func obj(v any) map[string]any { m, _ := v.(map[string]any); return m }
func str(v any) string         { s, _ := v.(string); return s }
func py(v any) string {
	if v == nil {
		return "None"
	}
	if b, ok := v.(bool); ok {
		if b {
			return "True"
		}
		return "False"
	}
	return fmt.Sprint(v)
}
func cell(s string) string { return strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(s) }

// lines streams one file; returning false stops after the first relevant record.
func lines(path string, visit func(string) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for {
		s, err := r.ReadString('\n')
		if len(s) > 0 && !visit(strings.TrimSuffix(s, "\n")) {
			return nil
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
func risky(command string) []string {
	found := map[string]bool{}
	for _, seg := range segments.Split(command, -1) {
		for _, tok := range strings.FieldsFunc(seg, func(r rune) bool { return unicode.IsSpace(r) || r == '(' || r == ')' }) {
			base := filepath.Base(strings.Trim(tok, "'\"`"))
			for _, w := range words {
				if base == w {
					found[w] = true
				}
			}
		}
	}
	result := []string{}
	for w := range found {
		result = append(result, w)
	}
	sort.Strings(result)
	return result
}
func scan(path string, row *Row) ([]string, error) {
	ids := []string{}
	window := ""
	err := lines(path, func(line string) bool {
		m := logline.FindStringSubmatch(line)
		if m == nil {
			return true
		}
		var d map[string]any
		if json.Unmarshal([]byte(m[2]), &d) != nil {
			return true
		}
		switch m[1] {
		case "conversationClassification.init":
			if s, ok := d["conversationId"].(string); ok {
				ids = append(ids, s)
			}
			if s, ok := d["workspacePath"].(string); ok && row.Workspace == nil {
				row.Workspace = &s
			}
		case "analytics.track":
			if d["eventName"] != "cli.hook.executed" {
				break
			}
			p := obj(d["props"])
			if p == nil {
				break
			}
			key := []string{}
			for _, k := range []string{"hookStep", "hookSource", "status", "failClosed"} {
				key = append(key, py(p[k]))
			}
			row.Hooks[strings.Join(key, "/")]++
			if p["hookStep"] == "beforeShellExecution" {
				row.Guarded = "yes"
				denied := false
				switch strings.ToLower(py(p["status"])) {
				case "denied", "deny", "blocked", "rejected":
					denied = true
				}
				if denied {
					window = "deny"
				} else if window == "" {
					window = "allow"
				}
			}
		case "logger":
			if d["message"] != "Executing shell command" {
				break
			}
			outcome := outcomes[0]
			if window == "deny" {
				outcome = outcomes[1]
			} else if window == "allow" {
				outcome = outcomes[2]
			}
			for _, word := range risky(str(obj(d["metadata"])["command"])) {
				row.Risky = append(row.Risky, Risk{word, outcome})
				row.Ran[word]++
			}
			window = ""
		}
		return true
	})
	return ids, err
}
func projects(home string) []string {
	dir := filepath.Join(home, ".cursor", "projects")
	entries, _ := os.ReadDir(dir)
	out := []string{}
	for _, e := range entries {
		out = append(out, filepath.Join(dir, e.Name(), "agent-transcripts"))
	}
	return out
}
func agentName(home, session string) string {
	if session == "" || session == "?" || strings.ContainsAny(session, "/\\") || session == "." || session == ".." {
		return "?"
	}
	for _, project := range projects(home) {
		found := ""
		_ = lines(filepath.Join(project, session, session+".jsonl"), func(line string) bool {
			var d map[string]any
			if json.Unmarshal([]byte(line), &d) != nil || d["role"] != "user" {
				return true
			}
			content := obj(d["message"])["content"]
			texts := []string{}
			if s, ok := content.(string); ok {
				texts = append(texts, s)
			} else if parts, ok := content.([]any); ok {
				for _, part := range parts {
					texts = append(texts, str(obj(part)["text"]))
				}
			}
			for _, text := range texts {
				if m := agentPattern.FindStringSubmatch(text); m != nil {
					found = m[1]
					break
				}
			}
			return false
		})
		if found != "" {
			return found
		}
	}
	return "?"
}
func Collect(logdir, home, since string) Report {
	report := Report{Logs: []Row{}, Gone: []Gone{}, Summary: Summary{Oldest: "none"}}
	seen := map[string]bool{}
	entries, _ := os.ReadDir(logdir)
	for _, e := range entries {
		m := filename.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		pid, err := strconv.Atoi(m[5])
		if err != nil {
			continue
		}
		row := Row{Log: e.Name(), PID: pid, Session: "?", Start: m[1] + "T" + m[2] + ":" + m[3] + ":" + m[4] + "Z", Kind: "helper", Agent: "?", Guarded: "NO", Hooks: map[string]int{}, Risky: []Risk{}, Ran: map[string]int{words[0]: 0, words[1]: 0}}
		ids, err := scan(filepath.Join(logdir, e.Name()), &row)
		if err != nil {
			continue
		}
		for _, id := range ids {
			seen[id] = true
		}
		if len(ids) > 0 {
			row.Session = ids[0]
		}
		if row.Workspace != nil && *row.Workspace != "" {
			row.Kind = "session"
		}
		row.Agent = agentName(home, row.Session)
		if since == "" || row.Start[:10] >= since {
			report.Logs = append(report.Logs, row)
		}
	}
	for _, project := range projects(home) {
		entries, _ := os.ReadDir(project)
		for _, e := range entries {
			if st, err := os.Stat(filepath.Join(project, e.Name())); err == nil && st.IsDir() && !seen[e.Name()] {
				report.Gone = append(report.Gone, Gone{filepath.Base(filepath.Dir(project)), e.Name(), "log gone (transcript only)"})
			}
		}
	}
	s := &report.Summary
	s.Logs = len(report.Logs)
	s.Gone = len(report.Gone)
	for _, r := range report.Logs {
		if s.Oldest == "none" || r.Start < s.Oldest {
			s.Oldest = r.Start
		}
		if r.Kind == "helper" {
			s.Helper++
			continue
		}
		s.Sessions++
		if r.Guarded == "NO" {
			s.Unguarded++
		}
		for _, risk := range r.Risky {
			if risk.Outcome == outcomes[0] {
				s.RiskyUnguarded++
			}
		}
	}
	return report
}
func Main(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("ci-cursor-session-audit", flag.ContinueOnError)
	fs.SetOutput(errw)
	logdir := fs.String("log-dir", fmt.Sprintf("/tmp/cursor-agent-logs-%d", os.Getuid()), "session log directory")
	since := fs.String("since", "", "UTC start date YYYY-MM-DD")
	asJSON := fs.Bool("json", false, "emit JSON")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(errw, "unexpected positional argument")
		return 2
	}
	if *since != "" {
		d, err := time.Parse("2006-1-2", *since)
		if err != nil {
			fmt.Fprintln(errw, "error: --since must be YYYY-MM-DD")
			return 2
		}
		*since = d.Format("2006-01-02")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(errw, "cannot resolve home directory")
		return 2
	}
	report := Collect(*logdir, home, *since)
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if enc.Encode(report) != nil {
			return 2
		}
		return 0
	}
	var b strings.Builder
	for _, r := range report.Logs {
		hooks := []string{}
		for k, n := range r.Hooks {
			hooks = append(hooks, fmt.Sprintf("%s=%d", cell(k), n))
		}
		sort.Strings(hooks)
		if len(hooks) == 0 {
			hooks = append(hooks, "-")
		}
		ran := []string{}
		for _, w := range words {
			yes := "no"
			if r.Ran[w] > 0 {
				yes = "yes"
			}
			ran = append(ran, fmt.Sprintf("%s=%s(%d)", w, yes, r.Ran[w]))
		}
		counts := [3]int{}
		for _, risk := range r.Risky {
			for i, o := range outcomes {
				if risk.Outcome == o {
					counts[i]++
				}
			}
		}
		workspace := "-"
		if r.Workspace != nil && *r.Workspace != "" {
			workspace = *r.Workspace
		}
		guarded := "no"
		if r.Guarded == "yes" {
			guarded = "yes"
		}
		fmt.Fprintf(&b, "%s\t%s\tpid=%d\t%s\tagent=%s\tbeforeShellExecution=%s\t%s\tunguarded_runs=%d\toutcomes=ran_unguarded=%d,blocked_by_hook=%d,hook_allowed=%d\thooks=%s\n", cell(r.Session), r.Kind, r.PID, cell(workspace), cell(r.Agent), guarded, strings.Join(ran, " "), counts[0], counts[0], counts[1], counts[2], strings.Join(hooks, ","))
	}
	for _, g := range report.Gone {
		fmt.Fprintf(&b, "%s\t%s\t%s\n", cell(g.Project), cell(g.Session), g.State)
	}
	s := report.Summary
	fmt.Fprintf(&b, "logs=%d sessions=%d unguarded=%d risky_unguarded=%d helper=%d transcripts_log_gone=%d oldest_log=%s\n", s.Logs, s.Sessions, s.Unguarded, s.RiskyUnguarded, s.Helper, s.Gone, s.Oldest)
	if _, err := io.WriteString(out, b.String()); err != nil {
		return 2
	}
	return 0
}
