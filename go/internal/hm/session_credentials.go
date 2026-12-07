package hm

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"factory/go/internal/workercred"
)

// credentialCheckSkip is how long a pick passes over a machine whose worker credential check failed.
const credentialCheckSkip = 10 * time.Minute

// credentialCheckError is a session that was not started only because the session-check failed on machine ("" = the
// local core).
type credentialCheckError struct{ machine, line string }

func (e *credentialCheckError) Error() string {
	return fmt.Sprintf("worker credentials unavailable on %s: %s: session not started", machineLabel(e.machine), e.line)
}

// credentialFailure is the meta row of a machine's last failed session-check.
type credentialFailure struct {
	At   time.Time `json:"at"`
	Line string    `json:"line"`
}

func credentialCheckKey(machine string) string { return "credential_check:" + machine }

// credentialChecked records the outcome of a session-check and returns its failure. The local core is not recorded:
// no pick passes over it.
func (r *Runner) credentialChecked(machine string, rc int, output string) error {
	if rc == 0 {
		if machine != "" && r.Store.Meta(credentialCheckKey(machine)) != "" {
			_ = r.Store.SetMeta(credentialCheckKey(machine), "")
		}
		return nil
	}
	line := firstLine(ScrubSecrets(output))
	if line == "" {
		line = fmt.Sprintf("exit %d with no output", rc)
	}
	if machine != "" {
		b, _ := json.Marshal(credentialFailure{At: time.Now(), Line: line})
		if err := r.Store.SetMeta(credentialCheckKey(machine), string(b)); err != nil {
			r.printf("%s: cannot record the failed credential check: %v\n", machine, err)
		}
	}
	return &credentialCheckError{machine, line}
}

// failedCredentialCheck is the first line of machine's session-check failure of the last credentialCheckSkip ("": none).
func (r *Runner) failedCredentialCheck(machine string) string {
	var f credentialFailure
	if json.Unmarshal([]byte(r.Store.Meta(credentialCheckKey(machine))), &f) != nil || time.Since(f.At) >= credentialCheckSkip {
		return ""
	}
	return f.Line
}

// requeueUnchecked ends a run whose session did not start only because a placed machine failed the session-check: like
// a stopped run that was restarted, so the next pass starts it again without using a retry. false: err is another
// failure (or the requeue could not be saved), and the caller fails the run. unsent is a message no session received.
func (r *Runner) requeueUnchecked(run *Run, err error, unsent string) bool {
	var check *credentialCheckError
	if !errors.As(err, &check) || check.machine == "" || run.Eval {
		return false
	}
	t, terr := r.Store.Task(run.Task)
	if terr != nil {
		return false
	}
	r.closeSessions(run)
	r.endCIWait(run)
	if run.Flow != nil {
		r.enterFlow(run, "", "")
	}
	run.State, run.Outcome, run.Ended, run.HookStarted = Cancelled, "cancelled", nowISO(), ""
	run.FailReason, run.NotStarted = "", check.Error()
	r.endSessions(run)
	m := r.retryMark(run.Task)
	m.Of = run.Dispatched
	if unsent != "" {
		m.Note = strings.TrimSpace(m.Note + "\nNot delivered to the earlier session: " + unsent)
	}
	if serr := r.Store.PutRun(run); serr != nil {
		return false
	}
	if serr := r.saveRetryState(t, run, &m); serr != nil {
		r.printf("%s: cannot requeue: %v\n", run.Task, serr)
		return false
	}
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-requeue", truncate(check.Error(), 900))
	_ = r.Log.Emit("task.cancelled", run, Event{Data: map[string]any{"reason": check.Error()}})
	return true
}

// sessionCredentialPolicy preserves the legacy role opt-in and read/write
// selection while mapping the native task roles to their existing policy names.
func (r *Runner) sessionCredentialPolicy(l Launch, home string) (string, error) {
	read := func(key, fallback string) (string, error) {
		var value string
		s, err := r.sq()
		if err != nil {
			return "", fmt.Errorf("worker credential policy unavailable")
		}
		err = s.db.QueryRow(`SELECT value FROM config WHERE key=?`, key).Scan(&value)
		if errors.Is(err, sql.ErrNoRows) {
			return fallback, nil
		}
		return strings.TrimSpace(value), err
	}
	roles, err := read("worker_gh_roles", "")
	if err != nil {
		return "", fmt.Errorf("worker credential policy unavailable")
	}
	role := l.Role
	switch role {
	case "task":
		role = "coder"
	case "task-judge":
		role = "judge"
	}
	has := func(list string) bool {
		for _, v := range strings.Split(list, ",") {
			if v = strings.TrimSpace(v); v == role || v == l.Role {
				return true
			}
		}
		return false
	}
	if !has(roles) {
		return "", nil
	}
	rw, err := read("gh_rw_roles", "coder,judge,cleaner")
	if err != nil {
		return "", fmt.Errorf("worker credential policy unavailable")
	}
	kind := "ro"
	if has(rw) {
		kind = "rw"
	}
	token, err := read("gh_token_"+kind, "")
	if err != nil {
		return "", fmt.Errorf("worker credential policy unavailable")
	}
	if token == "" {
		token = filepath.Join("~", ".config", "factory", "gh-worker-"+kind+"-token")
	}
	if strings.HasPrefix(token, "~/") {
		token = filepath.Join(home, token[2:])
	} else {
		token = r.mapHome(token, home)
	}
	repos, err := read("worker_gh_repos", "")
	if err != nil {
		return "", fmt.Errorf("worker credential policy unavailable")
	}
	if repos == "" {
		url, err := read("factory_remote_url", "")
		if err != nil || !strings.HasPrefix(url, "https://github.com/") {
			return "", fmt.Errorf("worker credential repositories unavailable")
		}
		repos = strings.TrimSuffix(strings.TrimPrefix(url, "https://github.com/"), ".git")
	}
	var slugs []string
	for _, repo := range strings.Split(repos, ",") {
		if repo = strings.TrimSpace(repo); repo != "" {
			slugs = append(slugs, repo)
		}
	}
	b, err := json.Marshal(workercred.Session{Home: home, Agent: l.Name, TokenPath: token, Repos: slugs})
	return string(b), err
}
