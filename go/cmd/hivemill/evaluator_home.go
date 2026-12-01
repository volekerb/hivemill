package main

import (
	"fmt"
	"os"
	"os/user"
	"strings"

	"factory/go/internal/citools/freshexport"
	"factory/go/internal/guard"
)

// This is a second-layer tripwire, not a replacement for the evaluator sandbox.
// Derive live homes from the account record, never the evaluator-controlled HOME.
func evaluatorHomeCheck(args []string) error {
	if os.Getenv("FACTORY_ROLE") != "evaluator" {
		return nil
	}
	u, err := user.Current()
	if err != nil || u.HomeDir == "" {
		return fmt.Errorf("evaluator account home cannot be established")
	}
	return evaluatorHomeAt(args, os.Getenv("FACTORY_HOME"), u.HomeDir)
}

func evaluatorHomeAt(args []string, home, accountHome string) error {
	if strings.TrimSpace(home) == "" {
		return fmt.Errorf("evaluator requires an explicit temporary FACTORY_HOME")
	}
	path, err := freshexport.ResolvePath(home)
	if err != nil {
		return fmt.Errorf("evaluator factory home cannot be resolved: %w", err)
	}
	_, homes := guard.LiveHomesOf(accountHome)
	for _, live := range homes {
		if path == live {
			return fmt.Errorf("evaluator may not use a live factory home")
		}
	}
	// These entry points can select another home or mutate machine-local state
	// before the ordinary database-backed role check.
	if len(args) > 0 && (args[0] == "init" || args[0] == "machine" || args[0] == "launchd" || args[0] == "local") {
		return fmt.Errorf("evaluator may not run %s", args[0])
	}
	return nil
}
