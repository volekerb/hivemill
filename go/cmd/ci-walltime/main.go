// Command ci-walltime prints the job time of a commit's tests.yml run; the logic lives in factory/go/internal/citools.
package main

import (
	"os"

	"factory/go/internal/citools"
)

func main() {
	os.Exit(citools.WalltimeMain(os.Args[1:], os.Stdout, os.Stderr))
}
