// ci-install-smoke runs only inside a disposable Linux container as root.
package main

import (
	"factory/go/internal/citools/installsmoke"
	"flag"
	"fmt"
	"io"
	"os"
)

func command(args []string, out, errs io.Writer) int {
	var o installsmoke.Options
	f := flag.NewFlagSet("ci-install-smoke", flag.ContinueOnError)
	f.SetOutput(errs)
	f.StringVar(&o.Mode, "mode", "", "head or latest (required)")
	f.StringVar(&o.Workspace, "workspace", ".", "checked-out source")
	f.StringVar(&o.SHA, "sha", "", "head commit")
	f.StringVar(&o.RepoURL, "repo-url", installsmoke.PublicURL, "release repository")
	if err := f.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 || o.Mode != "head" && o.Mode != "latest" {
		fmt.Fprintln(errs, "usage: ci-install-smoke --mode head|latest [--workspace DIR] [--sha SHA] [--repo-url URL]")
		return 2
	}
	if err := installsmoke.Run(o, out); err != nil {
		fmt.Fprintln(errs, "FAIL:", err)
		return 1
	}
	return 0
}
func main() { os.Exit(command(os.Args[1:], os.Stdout, os.Stderr)) }
