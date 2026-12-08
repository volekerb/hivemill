package hm

import (
	"errors"
	"syscall"
	"testing"
)

func TestRunnerLockCloseReleasesInheritedDescriptor(t *testing.T) {
	r := &Runner{Env: Env{Home: t.TempDir()}}
	held, err := r.lockErr("owner-merge", false)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if other, err := r.lockErr("owner-merge", false); other != nil || !errors.Is(err, errLockBusy) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("live holder did not exclude another acquisition: %v", err)
	}
	// A forked child can retain this open-file description until exec closes it.
	// Dup models that interval without relying on process scheduling.
	inherited, err := syscall.Dup(int(held.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(inherited)
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := r.lockErr("owner-merge", false)
	if err != nil {
		t.Fatalf("closed holder still owns lock through inherited descriptor: %v", err)
	}
	defer next.Close()
	// Closing the old handle again must not release the new owner's lock.
	_ = held.Close()
	if other, err := r.lockErr("owner-merge", false); other != nil || !errors.Is(err, errLockBusy) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("old handle released another owner's lock: %v", err)
	}
}
