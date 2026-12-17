package hm

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/shlex"
	"factory/go/internal/workercred"
)

// credentialCheckSkip is how long a pick passes over a machine whose worker credential check failed.
const credentialCheckSkip = 10 * time.Minute

// noCwd is the exit of a remote session-check that could not enter the session's directory.
const noCwd = 97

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

// Keep provider and GitHub failures independent. A good repository token
// cannot clear the login cooldown, including on the local core.
func claudeAuthKey(machine string) string { return "claude_auth:" + machine }

func (r *Runner) failedClaudeAuth(machine string) string {
	var f credentialFailure
	if json.Unmarshal([]byte(r.Store.Meta(claudeAuthKey(machine))), &f) != nil || time.Since(f.At) >= credentialCheckSkip {
		return ""
	}
	return fmt.Sprintf("%s: Claude login unavailable (%s)", machineLabel(machine), f.Line)
}

// classifyClaudeAuth never returns a value supplied by the CLI. Its output
// can contain email addresses, account identifiers and other private data.
func classifyClaudeAuth(rc int, out, method string) string {
	var auth struct {
		LoggedIn   *bool  `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if json.Unmarshal([]byte(out), &auth) != nil || auth.LoggedIn == nil {
		return "unknown"
	}
	if rc == 1 && !*auth.LoggedIn {
		return "auth_required"
	}
	if rc != 0 || !*auth.LoggedIn || auth.AuthMethod == "" {
		return "unknown"
	}
	if auth.AuthMethod != method {
		return "wrong_auth_method"
	}
	return ""
}

// A caller that supplies a single Herdr implementation uses it for both.
// An unavailable tool fails closed, just like a missing Claude executable.
func (t Tools) sessionCheck(args ...string) (int, string, string) {
	if t.HCCheck != nil {
		return t.HCCheck(args...)
	}
	if t.HC == nil {
		return 127, "", ""
	}
	return t.HC(args...)
}

func (r *Runner) checkClaudeAuth(l Launch, on string, argv []string) error {
	if why := r.failedClaudeAuth(l.Machine); why != "" {
		return &credentialCheckError{l.Machine, why}
	}
	method, err := r.Store.CfgErr("claude_auth_method")
	if err != nil || strings.TrimSpace(method) == "" {
		return fmt.Errorf("Claude authentication method unavailable")
	}
	// In particular on macOS, the SSH user's login can differ from Herdr's.
	// Use the very same env -i and optional credential wrapper as hc run.
	rc, out := 127, ""
	if validMachine(on) {
		rc, out, _ = r.Tools.sessionCheck("exec", "--on", on, "--timeout", "15", "sh", "-c", "cd "+shlex.Quote(l.Cwd)+" || exit "+strconv.Itoa(noCwd)+"; exec "+quoteAll(argv)+" auth status")
	}
	if rc == noCwd {
		return fmt.Errorf("cannot enter %s on %s: session not started", l.Cwd, machineLabel(l.Machine))
	}
	key, ref := claudeAuthKey(l.Machine), machineLabel(l.Machine)
	raw := r.Store.Meta(key)
	const kind = "hivemill-claude-auth"
	why := classifyClaudeAuth(rc, out, method)
	if why == "" {
		if raw != "" {
			if err := r.Store.CloseAlert(kind, ref); err != nil {
				r.printf("close Claude login alert: %v\n", err)
			}
			return r.Store.SetMeta(key, "")
		}
		return nil
	}
	b, _ := json.Marshal(credentialFailure{At: time.Now(), Line: why})
	if err := r.Store.SetMeta(key, string(b)); err != nil {
		return fmt.Errorf("cannot save Claude login failure: %w", err)
	}
	var last credentialFailure
	if json.Unmarshal([]byte(raw), &last) != nil || last.Line != why {
		msg := fmt.Sprintf("%s: Claude login unavailable (%s). Check claude auth status in Herdr and sign in if needed.", ref, why)
		if err := r.Store.AlertFeed(kind, ref, msg); err != nil {
			r.printf("open Claude login alert: %v\n", err)
		}
		r.ownerAlert(kind, msg)
	}
	return &credentialCheckError{l.Machine, "Claude login unavailable (" + why + ")"}
}

// requeueUnchecked ends a run whose session did not start only because a placed machine failed the session-check: like
// a stopped run that was restarted, so the next pass starts it again without using a retry. false: err is another
// failure (or the requeue could not be saved), and the caller fails the run. unsent is the resume message no session
// received ("": the first launch). A run that was stopped or replaced while the check ran is left as it is.
func (r *Runner) requeueUnchecked(run *Run, err error, unsent string) bool {
	var check *credentialCheckError
	if !errors.As(err, &check) || check.machine == "" || run.Eval {
		return false
	}
	// a first launch holds no task lock, so a stop or a cancel may have come in meanwhile
	cur, cerr := r.Store.Run(run.Task)
	if cerr != nil {
		return false
	}
	if cur == nil || cur.Dispatched != run.Dispatched || cur.State == Cancelled {
		return true
	}
	t, terr := r.Store.Task(run.Task)
	if terr != nil || t.Status != "in_progress" {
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
	if unsent != "" { // this run had started, so the failure it retried is behind it
		run.Unsent, run.PriorFail = unsent, ""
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
