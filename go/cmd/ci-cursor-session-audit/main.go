package main

import (
	"factory/go/internal/citools/cursoraudit"
	"os"
)

func main() { os.Exit(cursoraudit.Main(os.Args[1:], os.Stdout, os.Stderr)) }
