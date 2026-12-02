// Command ci-freshbox checks a real native installation under a disposable Linux
// account, with interactive logins and verified cleanup. It does not merge tasks.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"factory/go/internal/citools/freshbox"
	"factory/go/internal/install"
)

func main() {
	// A closed terminal pipe must become an I/O error, not terminate the
	// process before its owned-account cleanup defer runs.
	signal.Ignore(syscall.SIGPIPE)
	if len(os.Args) > 1 && os.Args[1] == "--install-child" {
		host, err := install.NewOSHost()
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot initialize native installer")
			os.Exit(1)
		}
		os.Exit(install.Main(os.Args[2:], host, os.Stdout, os.Stderr))
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	code := freshbox.Main(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
