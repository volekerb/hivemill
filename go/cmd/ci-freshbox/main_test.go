package main

import (
	"os"
	"os/exec"
	"testing"
)

func TestClosedOutputDoesNotTerminateBeforeCleanup(t *testing.T) {
	if os.Getenv("FRESHBOX_CLOSED_OUTPUT_HELPER") == "1" {
		os.Args = []string{"ci-freshbox", "--dry-run", "--go-bin", "/opt/go/bin/go"}
		main()
		return
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	reader.Close()
	defer writer.Close()
	command := exec.Command(os.Args[0], "-test.run=^TestClosedOutputDoesNotTerminateBeforeCleanup$")
	command.Env = append(os.Environ(), "FRESHBOX_CLOSED_OUTPUT_HELPER=1")
	command.Stdout = writer
	if err = command.Run(); err != nil {
		t.Fatalf("closed stdout killed native command: %v", err)
	}
}
