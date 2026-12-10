package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"factory/go/internal/hm"
)

// cmdBranches is `hivemill branches audit|prune`: the read-only report of every branch and worktree, and the deletion
// of the DELETABLE ones (a dry run unless --apply, which is for the owner and the coordinator).
func cmdBranches(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	const usage = "usage: hivemill branches audit [--project ID] [--json] | branches prune [--project ID] [--apply] [--remote|--local|--all] [--json]"
	if len(args) == 0 || (args[0] != "audit" && args[0] != "prune") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	sub := args[0]
	fs := flag.NewFlagSet("branches "+sub, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	asJSON := fs.Bool("json", false, "")
	var apply, remote, local, all *bool
	if sub == "prune" {
		apply, remote, local, all = fs.Bool("apply", false, ""), fs.Bool("remote", false, ""), fs.Bool("local", false, ""), fs.Bool("all", false, "")
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	var out any
	var print func(io.Writer)
	if sub == "audit" {
		audit, err := r.BranchesAudit(context.Background(), *project, time.Now())
		if err != nil {
			fmt.Fprintln(stderr, "hivemill branches audit:", err)
			return 1
		}
		out, print = audit, audit.Print
	} else {
		opts := hm.PruneOptions{Project: *project, Apply: *apply, Remote: *remote || *all, Branches: *local || *all}
		rep, err := r.BranchesPrune(context.Background(), opts, time.Now())
		if err != nil {
			fmt.Fprintln(stderr, "hivemill branches prune:", err)
			if errors.Is(err, hm.ErrPruneOwnerOnly) {
				return 3
			}
			return 1
		}
		out, print = rep, rep.Print
	}
	if !*asJSON {
		print(stdout)
		return 0
	}
	if err := json.NewEncoder(stdout).Encode(out); err != nil {
		fmt.Fprintln(stderr, "hivemill branches "+sub+":", err)
		return 1
	}
	return 0
}
