package main

import "os/exec"

// The production local gate runs on Unix. Keep this command buildable for tooling.
func isolate(c *exec.Cmd) {}
