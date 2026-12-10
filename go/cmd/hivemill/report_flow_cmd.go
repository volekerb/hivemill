package main

import (
	"flag"
	"fmt"
	"io"
	"time"

	"factory/go/internal/hm"
)

const reportFlowUsage = "usage: hivemill report flow [--days N] [--project P] [--json]"

// cmdReportFlow is `hivemill report flow`: the first-try merge rate and the hours runs were held, by hold reason. It
// reads the event logs only.
func cmdReportFlow(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("report flow", flag.ContinueOnError)
	fs.SetOutput(stderr)
	days := fs.Int("days", 7, "the last N days (UTC), as the pages count them")
	project := fs.String("project", "", "one project (default: all)")
	asJSON := fs.Bool("json", false, "print JSON")
	if fs.Parse(args) != nil || fs.NArg() > 0 || *days <= 0 {
		fmt.Fprintln(stderr, reportFlowUsage)
		return 2
	}
	rep, err := r.FlowReport(*days, *project, time.Now())
	if err == nil {
		err = hm.PrintFlowReport(stdout, rep, *asJSON)
	}
	if err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 1
	}
	return 0
}
