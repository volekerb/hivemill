package main

import (
	"flag"
	"fmt"
	"io"
	"time"

	"factory/go/internal/hm"
)

const spendUsage = "usage: hivemill spend polling [--since D] [--top N] [--json]"

// cmdSpend is `hivemill spend polling`: the polling $ of ended runs by the tool call that causes it.
func cmdSpend(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "polling" {
		fmt.Fprintln(stderr, spendUsage)
		return 2
	}
	fs := flag.NewFlagSet("spend polling", flag.ContinueOnError)
	fs.SetOutput(stderr)
	since := fs.String("since", "24h", "runs that ended in this window: a duration (24h, 168h) or a date (YYYY-MM-DD)")
	top := fs.Int("top", 10, "tools to list, most expensive first (0: all)")
	asJSON := fs.Bool("json", false, "print JSON")
	if fs.Parse(args[1:]) != nil || fs.NArg() > 0 || *top < 0 {
		fmt.Fprintln(stderr, spendUsage)
		return 2
	}
	from, err := parseSince(*since, time.Now())
	if err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 2
	}
	rep, err := r.SpendPolling(from, "", *top)
	if err == nil {
		err = hm.PrintPolling(stdout, rep, *asJSON)
	}
	if err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 1
	}
	return 0
}
