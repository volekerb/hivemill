// Package citools holds the ci tools that need no package of their own.
package citools

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

const walltimeUsage = "ci-walltime: usage: ci-walltime REF"

// commandFunc runs a program and returns its stdout.
type commandFunc func(name string, args ...string) ([]byte, error)

type walltimeJob struct {
	Name        string    `json:"name"`
	Conclusion  string    `json:"conclusion"`
	StartedAt   time.Time `json:"startedAt"`
	CompletedAt time.Time `json:"completedAt"`
}

type walltime struct {
	Jobs    int // jobs that ran; skipped ones are not counted
	Sum     time.Duration
	Longest time.Duration
	Name    string // the longest job
}

// WalltimeMain is the ci-walltime command: it prints the job time of the tests.yml
// push run of a commit. It exits 1 when it cannot measure and 2 on a usage error.
func WalltimeMain(args []string, stdout, stderr io.Writer) int {
	return walltimeMain(args, stdout, stderr, runCommand)
}

func runCommand(name string, args ...string) ([]byte, error) {
	out, err := exec.Command(name, args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(exit.Stderr)))
	}
	return out, err
}

func walltimeMain(args []string, stdout, stderr io.Writer, run commandFunc) int {
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(stderr, walltimeUsage)
		return 2
	}
	sha, id, w, err := measureWalltime(args[0], run)
	if err != nil {
		fmt.Fprintf(stderr, "ci-walltime: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "commit=%s\nrun=%d\njobs=%d\nsum=%.1f min\ncritical_path=%.1f min (%s)\n",
		sha, id, w.Jobs, w.Sum.Minutes(), w.Longest.Minutes(), w.Name)
	return 0
}

func measureWalltime(ref string, run commandFunc) (string, int64, walltime, error) {
	var none walltime
	out, err := run("git", "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return "", 0, none, err
	}
	sha := strings.TrimSpace(string(out))
	// Push runs only: a workflow_dispatch run adds -race and a pull request run may skip jobs by tier.
	out, err = run("gh", "run", "list", "--workflow", "tests.yml", "--commit", sha, "--event", "push",
		"--status", "success", "--limit", "1", "--json", "databaseId")
	if err != nil {
		return "", 0, none, err
	}
	var runs []struct {
		DatabaseID int64 `json:"databaseId"`
	}
	if err := json.Unmarshal(out, &runs); err != nil {
		return "", 0, none, fmt.Errorf("gh run list: %w", err)
	}
	if len(runs) == 0 {
		return "", 0, none, fmt.Errorf("no successful tests.yml push run for %s", sha)
	}
	id := runs[0].DatabaseID
	out, err = run("gh", "run", "view", fmt.Sprint(id), "--json", "jobs")
	if err != nil {
		return "", 0, none, err
	}
	w, err := parseWalltime(out)
	return sha, id, w, err
}

// parseWalltime reads `gh run view --json jobs` output.
func parseWalltime(data []byte) (walltime, error) {
	var view struct {
		Jobs []walltimeJob `json:"jobs"`
	}
	var w walltime
	if err := json.Unmarshal(data, &view); err != nil {
		return w, fmt.Errorf("gh run view: %w", err)
	}
	for _, job := range view.Jobs {
		// GitHub gives skipped jobs placeholder times, some of them end before start.
		if job.Conclusion == "skipped" {
			continue
		}
		d := job.CompletedAt.Sub(job.StartedAt)
		if job.StartedAt.IsZero() || job.CompletedAt.IsZero() || d < 0 {
			return walltime{}, fmt.Errorf("job %q has no usable start and end time", job.Name)
		}
		w.Jobs++
		w.Sum += d
		if w.Jobs == 1 || d > w.Longest {
			w.Longest, w.Name = d, job.Name
		}
	}
	if w.Jobs == 0 {
		return w, errors.New("the run has no job that ran")
	}
	return w, nil
}
