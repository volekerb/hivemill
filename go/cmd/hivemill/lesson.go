package main

import (
	"encoding/json"
	"factory/go/internal/hm"
	"flag"
	"fmt"
	"io"
)

func cmdLesson(r *hm.Runner, args []string, out, stderr io.Writer) int {
	usage := "usage: hivemill lesson list [--status open|applied|verified] [--role ROLE] [--json] | show ID [--json]"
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
