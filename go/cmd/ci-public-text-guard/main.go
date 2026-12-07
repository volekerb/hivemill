// Command ci-public-text-guard is the public-text guard (it replaced the retired Python guard); the logic lives in factory/go/internal/guard.
package main

import (
	"os"

	"factory/go/internal/guard"
)

func main() {
	os.Exit(guard.CIPublicTextGuardMain(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
