package main

import (
	"factory/go/internal/hm"
	"fmt"
	"io"
	"os"
	"time"
)

// A machine-local diagnostic helper, not a worker command. It needs no DB on a
// clone machine, and never starts a session or changes factory configuration.
func cmdBoundedProof(args []string, out, errs io.Writer) int {
	if actor := os.Getenv("FACTORY_AGENT"); actor != "" && actor != "owner" {
		fmt.Fprintln(errs, "bounded proofs are coordinator/owner only")
		return 3
	}
	if len(args) < 3 || args[1] != "--" {
		fmt.Fprintln(errs, "usage: hivemill gate exec DURATION -- COMMAND [ARG...]")
		return 2
	}
	limit, err := time.ParseDuration(args[0])
	if err != nil || limit <= 0 || limit > 8*time.Minute {
		fmt.Fprintln(errs, "invalid proof duration")
		return 2
	}
	rc, text := hm.BoundedProof(limit, args[2:])
	fmt.Fprint(out, text)
	return rc
}
