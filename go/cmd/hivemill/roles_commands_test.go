package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// rolesCommandTree is every hivemill command and its subcommands; nil means the command takes none.
var rolesCommandTree = map[string][]string{
	"affected": nil, "backup": nil, "brief": nil, "clean": nil, "config": nil, "console": nil, "daemon": nil,
	"digest": nil, "drain": nil, "eval": nil, "health": nil, "inbox": nil, "init": nil, "merge": nil,
	"release-run": nil, "report": nil, "restore": nil, "branches": {"audit", "prune"}, "resume": nil, "update": nil, "waste": nil, "worker-credential": nil,
	"ask":      {"add", "list", "answer", "withdraw"},
	"boss":     {"start", "stop", "status", "guard", "hook"},
	"check":    {"public-text"},
	"gate":     {"hook", "retry", "exec"},
	"goal":     {"new", "list", "show", "tokens", "edit", "close", "status", "approve"},
	"guard":    {"export"},
	"herdr":    {"names"},
	"judge":    {"hook", "packet"},
	"launchd":  {"daemon", "digest", "health", "obs"},
	"lesson":   {"list", "show", "add", "edit", "verify", "reopen", "link", "apply"},
	"local":    {"coordinator", "trust", "clean"},
	"machine":  {"add"},
	"obs":      {"pull", "sources"},
	"otel":     {"export"},
	"planner":  {"start", "stop", "status", "wake", "done", "hook"},
	"pr":       {"create", "body", "ready"},
	"project":  {"add", "gate", "checks", "list", "profile", "review"},
	"proofs":   {"touched"},
	"redmain":  {"fix"},
	"mainci":   {"recheck"},
	"release":  {"promote"},
	"run":      {"status", "handoff", "stop", "repair", "hook-session"},
	"spend":    {"polling"},
	"standby":  {"check"},
	"task":     {"lint", "add", "list", "show", "update", "cancel", "retry", "requeue", "budget"},
	"upstream": {"add", "status", "serve"},
}

// rolesHidden is what hivemill dispatches but leaves out of its usage text.
var rolesHidden = []string{
	"console", "release-run", "worker-credential", "local", "local coordinator", "local trust", "local clean", "boss guard", "boss hook", "gate exec", "planner hook",
	"project profile", "project review", "run hook-session", "task retry", "task requeue",
}

// rolesProse is English that reads like a command.
var rolesProse = []string{"three hivemill tasks as plain text"}

// A word, or alternatives written a|b|c. The subcommand is on the same line.
var (
	rolesName    = regexp.MustCompile(`\bhivemill\b`)
	rolesMention = regexp.MustCompile(`^hivemill\s+([a-z][a-z|-]*)(?:[ \t]+([a-z][a-z|-]*))?`)
)

func unknownHivemillCommands(text string) (unknown []string, mentions int) {
	text = strings.ReplaceAll(text, `\|`, "|") // a pipe inside a Markdown table
	for _, p := range rolesProse {
		text = strings.ReplaceAll(text, p, "")
	}
	// Match from every "hivemill", so one mention never hides the next.
	for _, at := range rolesName.FindAllStringIndex(text, -1) {
		m := rolesMention.FindStringSubmatch(text[at[0]:])
		if m == nil {
			continue
		}
		mentions++
		for _, cmd := range strings.Split(strings.Trim(m[1], "|"), "|") {
			subs, ok := rolesCommandTree[cmd]
			if !ok {
				unknown = append(unknown, "hivemill "+cmd)
				continue
			}
			if subs == nil || m[2] == "" {
				continue
			}
			for _, sub := range strings.Split(strings.Trim(m[2], "|"), "|") {
				if !slices.Contains(subs, sub) {
					unknown = append(unknown, "hivemill "+cmd+" "+sub)
				}
			}
		}
	}
	return unknown, mentions
}

func TestRolesNameOnlyExistingHivemillCommands(t *testing.T) {
	// The tree above must agree with the usage text of the binary built from this source.
	var out, errs bytes.Buffer
	if code := Main([]string{"--help"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("--help exited %d: %s", code, errs.String())
	}
	usage := map[string]string{}
	subWord := regexp.MustCompile(`^[a-z][a-z-]*$`)
	for _, part := range strings.Split(strings.TrimPrefix(strings.TrimSpace(out.String()), "usage: hivemill "), " | ") {
		cmd, rest, _ := strings.Cut(part, " ")
		if cmd == "--version" {
			continue
		}
		usage[cmd] += " " + rest
		subs, ok := rolesCommandTree[cmd]
		if !ok {
			t.Errorf("usage names %q, which rolesCommandTree lacks", cmd)
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(rest, "["), " ")
		for _, sub := range strings.Split(first, "|") {
			if subs != nil && subWord.MatchString(sub) && !slices.Contains(subs, sub) {
				t.Errorf("usage names %q, which rolesCommandTree lacks", cmd+" "+sub)
			}
		}
	}
	for cmd, subs := range rolesCommandTree {
		rest, listed := usage[cmd]
		if !listed && !slices.Contains(rolesHidden, cmd) {
			t.Errorf("rolesCommandTree has %q, which usage does not name", cmd)
		}
		for _, sub := range subs {
			word := regexp.MustCompile(`(^|[ |\[])` + regexp.QuoteMeta(sub) + `($|[ |\]])`)
			if !slices.Contains(rolesHidden, cmd+" "+sub) && !word.MatchString(rest) {
				t.Errorf("rolesCommandTree has %q, which usage does not name", cmd+" "+sub)
			}
		}
	}

	// The scan must reject what hivemill does not have.
	if bad, _ := unknownHivemillCommands("`hivemill nope`, hivemill task nope, hivemill ask add\\|nope, hivemill report\nhivemill nope"); len(bad) != 4 {
		t.Fatalf("scan missed unknown commands: %q", bad)
	}

	total := 0
	err := filepath.WalkDir(filepath.Join("..", "..", "..", "roles"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		bad, n := unknownHivemillCommands(string(data))
		total += n
		for _, b := range bad {
			t.Errorf("%s names %q, which hivemill does not have", path, b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if total == 0 {
		t.Fatal("found no hivemill command under roles/")
	}
}

// Match legacy command words even inside shell wrappers and permission templates.
// A finite verb list distinguishes commands from prose such as "factory state".
// Explicit code spans also catch unknown legacy verbs. Broad deny rules are
// retained: denying the removed executable is not an instruction to run it.
var pythonRoleCLI = regexp.MustCompile("(?m)bin/factory|factory_cli|\\bfactory[ \t]+(?:--help|agents|ask|clean|config|dequeue|digest|done|eval|gate|goal|inbox|judge|lesson|msg|park|plan|pr|prcheck|project|reap-agent|refresh|relaunch|report|res|retro|scorecard|scout|serve|skilleval|spawn|src|stop|task|team|test|tick|unblock|up|verdict|whoami)\\b|`factory[ \t]+[a-z-]+")

func TestRolesNameNoPythonCLI(t *testing.T) {
	for _, text := range []string{
		"bin/factory", "./bin/factory_cli.py", "python3 -m factory_cli",
		"env X=y factory task show T-1", "timeout 5 factory scout pending",
		"a. factory res", "`factory unknown`",
		"factory --help", "factory tick", "sh -c 'factory retro packet'",
	} {
		if !pythonRoleCLI.MatchString(text) {
			t.Errorf("legacy scan missed %q", text)
		}
	}
	for _, text := range []string{
		"factory state", "factory inboxes", "factory tasks", "factory commands", "Bash(factory:*)",
		"~/factory/roles", "factory/<task>", "hivemill task show T-1",
	} {
		if pythonRoleCLI.MatchString(text) {
			t.Errorf("legacy scan rejected non-command %q", text)
		}
	}
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "roles"))
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, target)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				t.Errorf("role link leaves audited tree: %s", path)
				return nil
			}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		for i, line := range strings.Split(string(data), "\n") {
			if pythonRoleCLI.MatchString(line) {
				t.Errorf("%s:%d names the removed Python CLI: %s", path, i+1, line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Fatal("found no files under roles/")
	}
}
