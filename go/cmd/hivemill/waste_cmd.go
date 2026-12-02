package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/hm"
)

// cmdWaste is `hivemill waste [--since 24h] [--json] [--alert]`: spend without an outcome, from the event log and the
// transcripts. It reads only; --alert sends the owner alert the daemon would (at most one per kind per alert_every_s).
func cmdWaste(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	window, asJSON, alert := 24*time.Hour, false, false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--alert":
			alert = true
		case "--since":
			i++
			d, err := wasteSince(args, i)
			if err != nil {
				fmt.Fprintln(stderr, "usage: hivemill waste [--since 24h] [--json] [--alert]")
				return 2
			}
			window = d
		default:
			fmt.Fprintln(stderr, "usage: hivemill waste [--since 24h] [--json] [--alert]")
			return 2
		}
	}
	rep, err := r.Waste(time.Now(), window)
	if err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 1
	}
	if asJSON {
		b, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Fprintln(stdout, string(b))
	} else {
		fmt.Fprintf(stdout, "window %s: spend $%.2f, waste $%.2f (%.0f%%), outcomes %d\n", rep.Window, rep.SpendUSD, rep.WasteUSD, rep.WastePct, rep.Outcomes)
		for _, f := range rep.Findings {
			soft := ""
			if f.Soft {
				soft = " (context)"
			}
			fmt.Fprintf(stdout, "%-13s %-24s $%-7.2f x%-3d since %.16s%s\n    %s\n", f.Kind, f.Subject, f.USD, f.Count, f.Since, soft, f.Hint)
		}
		if m := rep.Meter; m != nil {
			fmt.Fprintf(stdout, "weekly meter %.0f%%; transcripts priced $%.2f in the window\n", m.Pct, m.TranscriptD)
		}
	}
	if alert {
		if sent := r.WasteAlert(time.Now(), rep); len(sent) > 0 {
			fmt.Fprintf(stderr, "owner alert: %s\n", strings.Join(sent, ", "))
		}
	}
	return 0
}

// wasteSince reads 24h, 90m or 3d.
func wasteSince(args []string, i int) (time.Duration, error) {
	if i >= len(args) {
		return 0, fmt.Errorf("missing value")
	}
	s := args[i]
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("bad duration")
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("bad duration")
	}
	return d, nil
}
