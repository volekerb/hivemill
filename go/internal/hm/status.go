package hm

// .hivemill/status.json: the PR, CI and gate state as the runner knows it, written whenever it sends a session back to
// work. `hivemill spend polling` shows what a session pays to ask for this again: one read replaces those gh calls.

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"factory/go/internal/shlex"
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
	drop := func() { _ = r.statusFile(run, nil) }
	prURL = or(prURL, run.PRURL)
	if prURL == "" {
		drop()
		return ""
	}
	pr := run.pr
	if pr == nil && run.prRead {
		drop()
		return ""
	}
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
		err = r.statusFile(run, append(b, '\n'))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %s not written: %v\n", run.Task, statusFile, err)
		drop()
		return ""
	}
	return statusNote
}

// statusFile pins the metadata directory before writing or deleting. No operation follows
// a session-supplied link outside the clone, including the final status.json name.
func (r *Runner) statusFile(run *Run, data []byte) error {
	if run.cloned() {
		script := `set -eu
umask 077
cd ` + shlex.Quote(run.Worktree) + ` || exit 1
base=$(pwd -P)
[ ! -L .hivemill ] || exit 1
mkdir -p .hivemill
cd -P .hivemill
[ "$(pwd -P)" = "$base/.hivemill" ] || exit 1
`
		if data == nil {
			script += "rm -f -- status.json\n"
		} else {
			script += `# Exclusive creation prevents a pre-existing temporary link being followed.
tmp=$(mktemp -u .status.XXXXXX)
set -C
exec 3>"$tmp"
set +C
trap 'rm -f -- "$tmp"' EXIT HUP INT TERM
cat >&3
exec 3>&-
[ ! -d status.json ] || [ -L status.json ] || exit 1
case "$(uname -s)" in
 Darwin) mv -fh -- "$tmp" status.json ;;
 Linux) mv -fT -- "$tmp" status.json ;;
 *) exit 1 ;;
esac
`
		}
		_, err := r.rshOK(run.Machine, string(data), 60*time.Second, script)
		return err
	}
	root, err := os.OpenRoot(run.Worktree)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir(".hivemill", 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	fi, err := root.Lstat(".hivemill")
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf(".hivemill is not a directory")
	}
	dir, err := root.OpenRoot(".hivemill")
	if err != nil {
		return err
	}
	defer dir.Close()
	if data == nil {
		err := dir.Remove("status.json")
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	tmp := ".status." + rand.Text()
	f, err := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return dir.Rename(tmp, "status.json")
}
