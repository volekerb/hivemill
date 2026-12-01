package main

import (
	"encoding/json"
	"factory/go/internal/hm"
	"flag"
	"fmt"
	"io"
)

func cmdLesson(r *hm.Runner, args []string, stdin io.Reader, out, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "add" || args[0] == "edit" || args[0] == "verify" || args[0] == "reopen" || args[0] == "link" || args[0] == "apply") {
		return cmdLessonChange(r, args, stdin, out, stderr)
	}
	usage := "usage: hivemill lesson list [--status open|applied|verified] [--role ROLE] [--json] | show ID [--json] | add --title TEXT --roles LIST --rule TEXT | edit ID [fields] | verify ID --evidence TEXT | reopen ID --reason TEXT | link ID (--task ID|--pr URL) [--via METHOD] | apply ID [--note TEXT]"
	if len(args) == 0 || (args[0] != "list" && args[0] != "show") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	action := args[0]
	args = args[1:]
	id := ""
	if action == "show" {
		if len(args) == 0 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		id = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("lesson", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "JSON output")
	status, role := "", ""
	if action == "list" {
		fs.StringVar(&status, "status", "", "status filter")
		fs.StringVar(&role, "role", "", "role filter")
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	s := sqliteOf(r, stderr)
	if s == nil {
		return 1
	}
	var result any
	if action == "list" {
		rows, err := s.Lessons(status, role)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		result = rows
		if !*jsonOut {
			for _, l := range rows {
				fmt.Fprintf(out, "%s [%s] %s — %s (links %d, recurrences %d)\n", l.ID, l.Status, l.Roles, l.Title, l.LinkCount, l.Recurrences)
			}
			return 0
		}
	} else {
		d, err := s.Lesson(id)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		result = d
		if !*jsonOut {
			fmt.Fprintf(out, "%s [%s] %s\nroles: %s\nsources: %s\nrecurrences: %d\nauthor: %s\ncreated: %s\nupdated: %s\napplied: %s\nverified: %s by %s\n\n## what\n%s\n\n## rule\n%s\n\n## evidence\n%s\n\n## links\n", d.ID, d.Status, d.Title, d.Roles, d.Sources, d.Recurrences, d.Author, d.Created, d.Updated, d.AppliedAt, d.VerifiedAt, d.VerifiedBy, d.What, d.Rule, d.Evidence)
			for _, link := range d.Links {
				fmt.Fprintf(out, "- %s task=%s pr=%s via=%s merged=%s author=%s\n", link.Created, link.Task, link.PR, link.Via, link.MergedAt, link.Author)
			}
			fmt.Fprintln(out, "\n## history")
			for _, e := range d.History {
				fmt.Fprintf(out, "- %s %s %s: %s\n", e.At, e.Actor, e.Action, e.Detail)
			}
			return 0
		}
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

func cmdLessonChange(r *hm.Runner, args []string, stdin io.Reader, out, stderr io.Writer) int {
	c := hm.LessonChange{Action: args[0]}
	args = args[1:]
	if c.Action != "add" {
		if len(args) == 0 {
			fmt.Fprintln(stderr, "lesson ID required")
			return 2
		}
		c.ID = args[0]
		args = args[1:]
	}
	fs := flag.NewFlagSet("lesson "+c.Action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	if c.Action == "link" {
		fs.StringVar(&c.Task, "task", "", "linked task")
		fs.StringVar(&c.PR, "pr", "", "linked PR URL")
		fs.StringVar(&c.Via, "via", "", "application method")
	}
	if c.Action == "apply" {
		fs.StringVar(&c.Note, "note", "", "application note")
	}
	values := map[string]*string{}
	if c.Action == "add" || c.Action == "edit" {
		for _, k := range []string{"title", "roles", "what", "rule", "source"} {
			values[k] = fs.String(k, "", k)
		}
	}
	if c.Action == "verify" {
		fs.StringVar(&c.Evidence, "evidence", "", "verification evidence")
	}
	if c.Action == "reopen" {
		fs.StringVar(&c.Reason, "reason", "", "recurrence reason")
		values["source"] = fs.String("source", "", "additional sources")
	}
	files := map[string]*string{}
	for _, name := range []string{"rule", "what", "evidence", "reason"} {
		if ((c.Action == "add" || c.Action == "edit") && (name == "rule" || name == "what")) || (c.Action == "verify" && name == "evidence") || (c.Action == "reopen" && name == "reason") {
			files[name] = fs.String(name+"-file", "", "read text from a file (- for stdin)")
		}
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "unexpected lesson arguments")
		return 2
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "title":
			c.Title = values[f.Name]
		case "roles":
			c.Roles = values[f.Name]
		case "what":
			c.What = values[f.Name]
		case "rule":
			c.Rule = values[f.Name]
		case "source":
			c.Source = values[f.Name]
		}
	})
	stdinFields := 0
	for _, file := range files {
		if *file == "-" {
			stdinFields++
		}
	}
	if stdinFields > 1 {
		fmt.Fprintln(stderr, "only one field may read stdin")
		return 2
	}
	for name, file := range files {
		if *file == "" {
			continue
		}
		value := ""
		if p := values[name]; p != nil {
			value = *p
		}
		if name == "evidence" {
			value = c.Evidence
		}
		if name == "reason" {
			value = c.Reason
		}
		content, err := text(value, *file, stdin)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		switch name {
		case "rule":
			c.Rule = &content
		case "what":
			c.What = &content
		case "evidence":
			c.Evidence = content
		case "reason":
			c.Reason = content
		}
	}
	id, err := r.ChangeLesson(c)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	fmt.Fprintln(out, id)
	return 0
}
