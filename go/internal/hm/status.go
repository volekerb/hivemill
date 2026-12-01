package hm

// .hivemill/status.json: the PR, CI and gate state as the runner knows it, written whenever it sends a session back to
// work. `hivemill spend polling` shows what a session pays to ask for this again: one read replaces those gh calls.

import (
	"encoding/json"
	"os"
	"path/filepath"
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
// write fails: the message then says nothing about the file. A PR not read in this pass is read once here.
func (r *Runner) writeStatus(run *Run, prURL string, problems []string) string {
	prURL = or(prURL, run.PRURL)
	if run.Worktree == "" || prURL == "" {
		return ""
	}
	pr := run.pr
	if pr == nil {
		read, err := PRView(r.Tools, prURL)
		if err != nil {
			r.printf("%s: %s not written: %v\n", run.Task, statusFile, err)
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
		s.CI = verdict
		for _, c := range failed {
			s.FailedChecks = append(s.FailedChecks, checkName(c))
		}
	}
	b, err := json.MarshalIndent(s, "", " ")
	if err == nil {
		file := filepath.Join(run.Worktree, statusFile)
		if run.Machine == "" {
			_ = os.Remove(file + ".tmp") // the session owns the folder: never write through a link it left there
		}
		err = r.at(run).write(file, append(b, '\n'), 0o644)
	}
	if err != nil {
		r.printf("%s: %s not written: %v\n", run.Task, statusFile, err)
		return ""
	}
	return statusNote
}
