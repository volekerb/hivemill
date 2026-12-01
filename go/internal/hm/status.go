package hm

// .hivemill/status.json: the PR, CI and gate state as the runner knows it, written whenever it sends a session back to
// work. `hivemill spend polling` shows what a session pays to ask for this again: one read replaces those gh calls.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const statusFile = ".hivemill/status.json"

// statusNote ends a message to the session once the file is written.
const statusNote = "\n" + statusFile + " has the PR, mergeable, CI and gate state as of this message: read it instead of asking gh."

type sessionStatus struct {
	Updated      string   `json:"updated"`
	Task         string   `json:"task"`
	Branch       string   `json:"branch"`
	Base         string   `json:"base"`
	Round        int      `json:"round"`
	PRURL        string   `json:"pr_url"`
	PRState      string   `json:"pr_state,omitempty"`
	Head         string   `json:"head,omitempty"`
	Mergeable    string   `json:"mergeable,omitempty"`
	CI           string   `json:"ci,omitempty"` // green | red | pending
	FailedChecks []string `json:"failed_checks,omitempty"`
	GateProblems []string `json:"gate_problems,omitempty"`
}

// writeStatus writes the file into the run's worktree and returns statusNote, or "" when the PR cannot be read or the
// write fails: the message then says nothing about the file, and an older file is removed. A PR not read in this pass
// is read once here. It reports to stderr only: on the gate hook path stdout is the decision JSON.
func (r *Runner) writeStatus(run *Run, prURL string, problems []string) string {
	if run.Worktree == "" {
		return ""
	}
	file := filepath.Join(run.Worktree, statusFile)
	if !run.cloned() {
		// the session owns the folder: never write or remove through a link it left there
		if fi, err := os.Lstat(filepath.Dir(file)); err == nil && !fi.IsDir() {
			fmt.Fprintf(os.Stderr, "%s: %s not written: .hivemill is not a directory\n", run.Task, statusFile)
			return ""
		}
		_ = os.Remove(file + ".tmp")
	}
	drop := func() { // a file from an earlier message would pass for the current state
		if run.cloned() {
			r.at(run).sh(run.Worktree, 60*time.Second, nil, "rm", "-f", statusFile)
		} else {
			_ = os.Remove(file)
		}
	}
	prURL = or(prURL, run.PRURL)
	if prURL == "" {
		drop()
		return ""
	}
	pr := run.pr
	if pr == nil {
		read, err := PRView(r.Tools, prURL)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s: %s not written: %v\n", run.Task, statusFile, err)
			drop()
			return ""
		}
		read.Checks = maskRows(run.Rerun, read)
		pr = read
	}
	s := sessionStatus{Updated: nowISO(), Task: run.Task, Branch: run.Branch, Base: run.Base, Round: run.Round,
		PRURL: prURL, PRState: pr.State, Head: pr.HeadRefOid, Mergeable: pr.Mergeable, GateProblems: problems}
	if r.ciNone(run.Project) {
		s.CI, s.FailedChecks = run.LocalCI.verdict(pr.HeadRefOid)
	} else {
		verdict, failed := ciRows(pr.Checks)
		if _, missing := r.missingChecks(run.Task, pr.Checks); verdict == "green" && len(missing) > 0 {
			verdict = "pending" // a required check is not registered yet
		}
		s.CI = verdict
		for _, c := range failed {
			s.FailedChecks = append(s.FailedChecks, checkName(c))
		}
	}
	b, err := json.MarshalIndent(s, "", " ")
	if err == nil {
		err = r.at(run).write(file, append(b, '\n'), 0o644)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %s not written: %v\n", run.Task, statusFile, err)
		drop()
		return ""
	}
	return statusNote
}
