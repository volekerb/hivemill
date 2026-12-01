// Command hivemill-install is the non-interactive installer for the hivemill factory: the Go port of the Python
// installer that releases up to v0.5.0 carried. The plugin's verifier shim (plugins/hivemill/scripts/install, also
// reached as install.sh in packaged plugins) verifies the pinned release binary. In source checkouts,
// install.sh builds this command directly.
package main

import (
	"fmt"
	"os"

	"factory/go/internal/install"
)

func main() {
	host, err := install.NewOSHost()
	if err != nil {
		fmt.Fprintln(os.Stderr, "hivemill-install:", err)
		os.Exit(1)
	}
	os.Exit(install.Main(os.Args[1:], host, os.Stdout, os.Stderr))
}
