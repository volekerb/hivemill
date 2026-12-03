package main

import (
	"io"
	"os"
	"syscall"

	"factory/go/internal/workercred"
)

func cmdWorkerCredential(args []string, in io.Reader, out, errOut io.Writer) int {
	return workercred.Run(args, os.Environ(), in, out, errOut, syscall.Exec)
}
