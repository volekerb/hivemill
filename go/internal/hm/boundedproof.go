package hm

import (
	"os"
	"time"
)

// BoundedProof is the remote diagnostic executor. Its local process group owns
// the command lifetime even if the SSH client disappears.
func BoundedProof(limit time.Duration, argv []string) (int, string) {
	if limit <= 0 || limit > 8*time.Minute || len(argv) == 0 {
		return 2, "invalid bounded proof arguments\n"
	}
	dir, err := os.Getwd()
	if err != nil {
		return 127, err.Error()
	}
	rc, out, errs := run(limit, dir, "", cleanEnv(), argv...)
	return rc, out + errs
}

func (r *Runner) boundedProofAt(at place, task *Run, dir string, limit time.Duration, argv ...string) (int, string) {
	if at.machine == "" {
		return at.sh(dir, limit, r.markEnv(task, cleanEnv()), argv...)
	}
	// Leave time for the helper's deadline result to travel back over SSH.
	inner := limit - min(500*time.Millisecond, limit/2)
	command := append([]string{remoteBin(task.RemoteHome), "gate", "exec", inner.String(), "--"}, argv...)
	return at.sh(dir, limit, cleanEnv(), command...)
}
