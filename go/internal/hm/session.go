package hm

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"factory/go/internal/shlex"
)

func uuid4() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// RenderSettings substitutes the @FACTORY_* tokens of roles/hivemill/<role>.json.in and writes the result under the
// state dir. A leftover token or invalid JSON refuses the launch.
func RenderSettings(e Env, role string) (string, error) { return renderSettings(e, role, "") }

// renderSettings is RenderSettings; with a stable binary the hivemill hooks call it, in a file of their own
// (<role>-stable.json), so the settings of the edge sessions stay as they are.
func renderSettings(e Env, role, stable string) (string, error) {
	text, err := renderRole(e.Home, e, role)
	if err != nil {
		return "", err
	}
	if stable != "" {
		text, err = stableSettings(text, e, stable)
	} else {
		text, err = standaloneGuard(text, e.Home)
	}
	if err != nil {
		return "", err
	}
	if !json.Valid([]byte(text)) {
		return "", fmt.Errorf("the %s settings render to invalid JSON", role)
	}
	dir := filepath.Join(e.StateDir(), "settings")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, role+".json")
	if stable != "" {
		dst = filepath.Join(dir, role+"-stable.json")
	}
	return dst, writeFile(dst, text, 0o644)
}

// renderRole substitutes the tokens of srcHome's template with the paths of e (the machine the session runs on).
func renderRole(srcHome string, e Env, role string) (string, error) {
	src := filepath.Join(srcHome, "roles", "hivemill", role+".json.in")
	b, err := readRoleFile(src) // the home's copy, else the built-in one (standalone install)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", src, err)
	}
	text := string(b)
	// the owner's added deny rules (guard_overlay.go): the factory home's overlay, merged before the token check
	deny, err := readGuardOverlay(srcHome)
	if err != nil {
		return "", err
	}
	tokens := map[string]string{"@FACTORY_LIVE_HOME@": e.Home, "@FACTORY_HOME_DIR@": e.UserHome,
		"@FACTORY_USER_CONFIG@": filepath.Join(e.UserHome, ".config")}
	for k, v := range tokens {
		q, _ := json.Marshal(v)
		text = strings.ReplaceAll(text, k, string(q[1:len(q)-1]))
		for i := range deny {
			deny[i] = strings.ReplaceAll(deny[i], k, v)
		}
	}
	if text, err = mergeGuardOverlay(text, deny); err != nil {
		return "", fmt.Errorf("%s with the guard overlay: %w", src, err)
	}
	if strings.Contains(text, "@FACTORY_") {
		return "", fmt.Errorf("%s has an unknown @FACTORY_ token", src)
	}
	return text, nil
}

// SessionPermissionMode is the --permission-mode of every role session (shown on the console's Guardrails page).
const SessionPermissionMode = "auto"

// Launch is one interactive Claude Code session started in an hc terminal (never `claude -p`).
type Launch struct {
	Role, Name, Cwd, Model, Effort, PromptFile, Kickoff string
	Resume                                              string // a session id: relaunch it with `claude --resume`
	Env                                                 map[string]string
	// SessRole is the hm_sessions role (default task, or judge for task-judge); Task is the hm_sessions task when the
	// session has no run (the planner).
	SessRole, Task string
	Machine        string // hc machine to run on ("" = the local core); see placement.go
}

// StartSession renders the settings, writes the spawn script, starts the terminal, waits for the TUI and sends the
// kickoff. It returns the session id given to claude with --session-id, so spend maps to the task from the first request.
// run is nil for a session that belongs to no run (the planner): its events then carry no task.
func (r *Runner) StartSession(run *Run, l Launch) (string, error) {
	if l.Name == BossName && l.Kickoff != "" {
		return "", fmt.Errorf("%w: the boss gets no kickoff: only the owner types into it", ErrRefused)
	}
	checked, err := r.prepareLaunch(run, l)
	if err != nil {
		return "", err
	}
	return r.startSession(run, checked)
}

// checkedLaunch pins the environment, command and target of a successful
// preflight. It is local to this launch and never persisted or reused.
type checkedLaunch struct {
	Launch
	argv       []string
	home       Env
	stable, on string
}

func (r *Runner) prepareLaunch(run *Run, l Launch) (*checkedLaunch, error) {
	// a local session of a stable-channel project calls the stable binary; a placed one has its machine's own
	// hivemill, which forwards here, and its hooks are handed on by the CLI
	stable := ""
	if run != nil && l.Machine == "" {
		stable = r.stableFor(run.Project)
	}
	// h is the factory home and user home of the session's machine.
	h, remote := r.Env, run.cloned() && l.Machine != ""
	if remote {
		h = Env{Home: remoteBase(run.RemoteHome), UserHome: run.RemoteHome}
	}
	// --add-dir grants access to the factory home, separately from the task
	// clone. Only a local launch can use this host's Claude trust record.
	if l.Machine == "" && !Trusted(h.UserHome, h.Home) {
		return nil, fmt.Errorf("%w: cannot confirm trust for the factory home. %s", ErrTrustPrompt, TrustInstruction(h.Home))
	}
	env := sessionEnv(r.Env.UserHome, l.Name)
	env["FACTORY_ROLE"], env["FACTORY_HOME"] = l.Role, h.Home
	if err := prepareSessionDirs(env, l.Machine); err != nil { // before the l.Env overrides: they still apply
		return nil, err
	}
	if remote {
		env["HOME"] = h.UserHome
		env["PATH"] = strings.ReplaceAll(strings.TrimSuffix(remotePATH, ":$PATH")+":/usr/bin:/bin:/usr/sbin:/sbin", "$HOME", h.UserHome)
	}
	for k, v := range l.Env {
		if remote && strings.HasSuffix(k, "_FILE") {
			v = r.mapHome(v, run.RemoteHome)
		}
		env[k] = v
	}
	if stable != "" { // `hivemill` in the session's shell is the stable one too
		env["PATH"] = filepath.Dir(stable) + string(os.PathListSeparator) + env["PATH"]
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	argv := []string{"env", "-i"}
	for _, k := range keys {
		argv = append(argv, k+"="+env[k])
	}
	policy, err := r.sessionCredentialPolicy(l, h.UserHome)
	if err != nil {
		return nil, err
	}
	if policy != "" {
		bin, err := SelfBinary()
		if err != nil {
			return nil, fmt.Errorf("worker credential binary unavailable")
		}
		if stable != "" {
			bin = stable
		}
		if l.Machine != "" {
			bin = remoteBin(h.UserHome)
		}
		check := append(append([]string{}, argv...), bin, "worker-credential", "session-check", policy)
		var rc int
		var out, errs string
		if l.Machine != "" {
			rc, out, errs = r.Tools.sessionCheck("exec", "--on", l.Machine, "--timeout", "15", "sh", "-c", "cd "+shlex.Quote(l.Cwd)+" || exit "+strconv.Itoa(noCwd)+"; exec "+quoteAll(check))
			if rc == noCwd { // not the check: the machine stays in placement and the run fails
				return nil, fmt.Errorf("cannot enter %s on %s: session not started", l.Cwd, l.Machine)
			}
		} else {
			rc, out = r.Tools.Sh(l.Cwd, 30*time.Second, nil, check...)
		}
		if err := r.credentialChecked(l.Machine, rc, errs+"\n"+out); err != nil {
			return nil, err
		}
		argv = append(argv, bin, "worker-credential", "session", policy)
	}
	argv = append(argv, "claude")
	on := l.Machine
	if on == "" {
		on = coreFromStatus(r.Tools.sessionCheck("server", "status"))
	}
	if err := r.checkClaudeAuth(l, on, argv); err != nil {
		return nil, err
	}
	return &checkedLaunch{Launch: l, argv: argv, home: h, stable: stable, on: on}, nil
}

func (r *Runner) startSession(run *Run, checked *checkedLaunch) (string, error) {
	l, h, stable := checked.Launch, checked.home, checked.stable
	files, remote := place{r: r}, run.cloned() && l.Machine != ""
	task, goal := l.Task, ""
	if run != nil {
		task, goal = run.Task, run.Goal
		if why := r.totalBudgetReason(task); why != "" {
			return "", totalBudgetStop(why)
		}
	}
	var settings string
	var err error
	if remote {
		files = r.at(run)
		settings, err = r.remoteSettings(l.Machine, run.RemoteHome, l.Role)
	} else {
		settings, err = renderSettings(r.Env, l.Role, stable)
	}
	if err != nil {
		return "", err
	}
	dir := filepath.Join(h.StateDir(), "spawn")
	if !remote {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	sysprompt := filepath.Join(dir, l.Name+".prompt.md")
	pb, err := readRoleFile(l.PromptFile)
	if err != nil {
		return "", err
	}
	if err := files.write(sysprompt, pb, 0o600); err != nil {
		return "", err
	}
	sid := uuid4()
	args := []string{"--model", l.Model, "--effort", l.Effort, "--permission-mode", SessionPermissionMode, "--settings", settings,
		"--append-system-prompt-file", sysprompt, "--add-dir", h.Home, "-n", l.Name,
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`}
	if l.Resume != "" {
		sid = l.Resume // --resume keeps the session id; the SessionStart hook records any new one
		args = append(args, "--resume", l.Resume, "--system-prompt-snapshot", "off")
	} else {
		args = append(args, "--session-id", sid)
	}
	if list, ok := Terminals(r.Tools); ok && alive(list, true, l.Name) {
		// An earlier pass may have started the pane, not necessarily Claude.
		// Never answer a dialog or close a pre-existing pane on this path.
		if err := r.stuckAtTrust(l.Name); err != nil {
			return "", err
		}
		for _, pane := range list {
			if pane.Name == l.Name && pane.State == "live" && pane.Agent == "claude-code" {
				return sid, nil
			}
		}
		return "", fmt.Errorf("%w: %s has no live Claude agent", ErrSessionNotReady, l.Name)
	}
	argv := append(checked.argv, args...)
	script := filepath.Join(dir, l.Name+".sh")
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = shlex.Quote(a)
	}
	if err := files.write(script, []byte("#!/bin/sh\nexec "+strings.Join(quoted, " ")+"\n"), 0o700); err != nil {
		return "", err
	}
	spawnArgs, _ := json.Marshal(map[string]string{"role": l.Role, "lane": "option-b", "host_backend": "hc", "model": l.Model,
		"effort": l.Effort, "runtime": "claude", "cwd": l.Cwd})
	if err := r.Store.AgentLive(l.Name, l.Role, task, goal, "", l.Model, sid, l.Cwd, string(spawnArgs)); err != nil {
		return "", err
	}
	if err := r.WriteGuardExport(time.Now()); err != nil { // the new agent's goal, before its first tool call
		_ = r.Store.AgentEnded(l.Name) // no terminal was started
		return "", err
	}
	if remote { // the guard there reads this copy, before the session's first tool call
		if err := r.pushGuardExport(l.Machine, run.RemoteHome, time.Now()); err != nil {
			_ = r.Store.AgentEnded(l.Name)
			return "", err
		}
	}
	// Pin the terminal to this machine: an hc wrapper may place worker-named terminals elsewhere, where the hook
	// binary and the factory DB are not local.
	runArgs := []string{"run", "--bg", "--no-parent", "--name", l.Name, "--cwd", l.Cwd}
	on := checked.on // a placed session: its hivemill forwards to this coordinator
	if l.Machine != "" {
		if !remote { // clone-mode worktrees were trusted when created
			if err := r.trustOn(on, l.Cwd); err != nil {
				fmt.Fprintf(os.Stderr, "hivemill: trust %s on %s: %v (the trust dialog may show)\n", l.Cwd, on, err)
			}
		}
	}
	runArgs = append(runArgs, r.herdrLabels(l, task, on)...)
	if on != "" {
		runArgs = append(runArgs, "--on", on)
	}
	if rc, _, errs := r.Tools.HC(append(runArgs, "sh", script)...); rc != 0 {
		return "", fmt.Errorf("hc run %s: exit %d: %s", l.Name, rc, firstLine(errs))
	}
	wait := r.ReadyWait
	if wait == 0 {
		wait = 90 * time.Second
	}
	if err := r.waitReady(l.Name, wait); err != nil {
		r.Close(l.Name) // never answer the prompt: the owner trusts the folder, then the run is retried
		return "", err
	}
	role := "task"
	if l.Role == "task-judge" {
		role = "judge"
	}
	if l.SessRole != "" {
		role = l.SessRole
	}
	session := Session{SID: sid, Task: task, Role: role, Agent: l.Name, Model: l.Model, Effort: l.Effort, Started: nowISO()}
	capped := run != nil && r.totalBudgetOn()
	if capped {
		if err := r.recordBudgetSession(session); err != nil {
			r.Close(l.Name)
			return "", err
		}
	}
	if l.Kickoff != "" { // the boss starts with no prompt: the owner types first
		if rc, _, errs := r.Tools.HC("send", l.Name, l.Kickoff); rc != 0 {
			return sid, fmt.Errorf("hc send %s: exit %d: %s", l.Name, rc, firstLine(errs))
		}
	}
	kind := "first"
	if l.Resume != "" {
		kind = "resume"
	}
	r.recordPrompt(run, role, kind, l.Kickoff)
	if !capped {
		_ = r.Store.AddSession(session)
	}
	_ = r.Store.Event(r.actor(), "agent", l.Name, "spawn", map[string]string{"role": l.Role, "model": l.Model, "lane": "option-b",
		"machine": machineLabel(l.Machine)})
	_ = r.Log.Emit("session.started", run, Event{Session: sid, Role: role, Model: l.Model, Effort: l.Effort,
		Data: map[string]any{"agent": l.Name, "machine": machineLabel(l.Machine)}})
	return sid, nil
}

// ErrSessionNotReady indicates that the pane did not establish readiness.
// A timeout is not evidence that a resumed transcript is missing.
var ErrSessionNotReady = errors.New("Claude session not ready")

// Do not treat a trust dialog or unknown readiness as a missing transcript.
func startupBlocked(err error) bool {
	return errors.Is(err, ErrTrustPrompt) || errors.Is(err, ErrSessionNotReady) || errors.Is(err, errScreenUnavailable)
}

// waitReady requires both a live idle Claude agent and a readable screen.
// Look before listing (a prompt can leave the agent as sh) and again before
// kickoff (a prompt can also appear while the agent is reported idle).
func (r *Runner) waitReady(name string, max time.Duration) error {
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		if err := r.stuckAtTrust(name); errors.Is(err, ErrTrustPrompt) {
			return err
		}
		list, ok := Terminals(r.Tools)
		for _, pane := range list {
			if !ok || pane.Name != name || pane.State != "live" || pane.Agent != "claude-code" || (pane.Status != "idle" && pane.Status != "done") {
				continue
			}
			err := r.stuckAtTrust(name)
			if errors.Is(err, ErrTrustPrompt) {
				return err
			}
			if err == nil && time.Now().Before(deadline) {
				return nil
			}
			break
		}
		time.Sleep(min(r.Poll, time.Until(deadline)))
	}
	return fmt.Errorf("%w: %s after %s", ErrSessionNotReady, name, max)
}

// Prompt types text into a session (a warm resume: same session, same cache). It never types into the boss: the owner
// does, and the daemon only types its wake note there (sendBossWake).
func (r *Runner) Prompt(name, text string) error {
	if name == BossName {
		return fmt.Errorf("%w: the runner never types into the boss session", ErrRefused)
	}
	if rc, _, errs := r.Tools.HC("send", name, text); rc != 0 {
		return fmt.Errorf("hc send %s: exit %d: %s", name, rc, firstLine(errs))
	}
	return nil
}

// recordPrompt saves a prompt sent to a run's session as <state>/prompts/<task>/<NNN>-<kind>.txt and emits
// prompt.sent. kind is first, resume, nudge, gate, ci, judge, answer or other. A session with no run (the planner) is
// not recorded. A write error is only an event (prompt.record_failed): it never stops the caller.
func (r *Runner) recordPrompt(run *Run, role, kind, text string) {
	if run == nil {
		return
	}
	text = ScrubSecrets(text) // the file, chars and sha256 all describe the scrubbed text
	rel, err := r.savePrompt(run.Task, kind, text)
	if err != nil {
		_ = r.Log.Emit("prompt.record_failed", run, Event{Role: role, Data: map[string]any{"kind": kind, "error": err.Error()}})
		return
	}
	_ = r.Log.Emit("prompt.sent", run, Event{Role: role, Data: map[string]any{"kind": kind, "path": rel,
		"chars": utf8.RuneCountInString(text), "sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}})
}

// savePrompt writes text to the task's next numbered file and returns its path relative to the state dir.
func (r *Runner) savePrompt(task, kind, text string) (string, error) {
	rel := filepath.Join("prompts", task)
	dir := filepath.Join(r.Env.StateDir(), rel)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	n := 0
	for _, e := range entries {
		num, _, _ := strings.Cut(e.Name(), "-")
		if i, err := strconv.Atoi(num); err == nil && i > n {
			n = i
		}
	}
	name := fmt.Sprintf("%03d-%s.txt", n+1, kind)
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name()) // no half-written prompt in the trace
		return "", err
	}
	return filepath.Join(rel, name), nil
}

// Close ends a session's terminal, marks its agents row exited and removes its temp dir. A name that is not a single
// path element is refused.
func (r *Runner) Close(name string) {
	if !goodSessionName(name) {
		return
	}
	_ = r.Store.AgentEnded(name) // first: a hook that kills its own terminal does not outlive the kill
	r.Tools.HC("kill", name)
	_ = os.RemoveAll(filepath.Join(sessionTmpRoot(r.Env.UserHome), name)) // a missing dir is no error
}

func nowISO() string { return time.Now().Format(time.RFC3339) }

// sessionPath is the caller's PATH with ~/.local/bin first (claude, hc, factory and hivemill live there; a non-login
// shell such as ssh or systemd may not have it).
func sessionPath(userHome string) string {
	p := os.Getenv("PATH")
	if p == "" {
		p = "/usr/local/bin:/usr/bin:/bin"
	}
	local := filepath.Join(userHome, ".local", "bin")
	for _, d := range filepath.SplitList(p) {
		if d == local {
			return p
		}
	}
	return local + string(os.PathListSeparator) + p
}

// coreName is the name of the local hc core ("" when hc cannot say).
func (r *Runner) coreName() string {
	return coreFromStatus(r.Tools.HC("server", "status"))
}

func coreFromStatus(rc int, out string, _ string) string {
	if rc != 0 {
		return ""
	}
	var st struct {
		Core struct {
			Name string `json:"name"`
		} `json:"core"`
	}
	if json.Unmarshal([]byte(out), &st) != nil {
		return ""
	}
	return st.Core.Name
}
