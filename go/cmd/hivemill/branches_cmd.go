package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"time"

	"factory/go/internal/hm"
)

// cmdBranches is `hivemill branches audit`: the read-only report of every branch and worktree.
func cmdBranches(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	const usage = "usage: hivemill branches audit [--project ID] [--json]"
	fs := flag.NewFlagSet("branches audit", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	asJSON := fs.Bool("json", false, "")
	if len(args) == 0 || args[0] != "audit" || fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	audit, err := r.BranchesAudit(context.Background(), *project, time.Now())
	if err != nil {
		fmt.Fprintln(stderr, "hivemill branches audit:", err)
		return 1
	}
	if !*asJSON {
		audit.Print(stdout)
		return 0
	}
	if err := json.NewEncoder(stdout).Encode(audit); err != nil {
		fmt.Fprintln(stderr, "hivemill branches audit:", err)
		return 1
	}
	return 0
}
