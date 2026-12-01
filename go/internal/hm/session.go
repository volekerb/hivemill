package hm

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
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
	if text, err = standaloneGuard(text, e.Home); err != nil { // a home without the guard shim: `hivemill guard`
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
		edge, _ := json.Marshal(filepath.Join(e.UserHome, ".local", "bin", "hivemill"))
		to, _ := json.Marshal(stable)
		text = strings.ReplaceAll(text, string(edge[1:len(edge)-1])+" ", string(to[1:len(to)-1])+" ")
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
	for k, v := range map[string]string{"@FACTORY_LIVE_HOME@": e.Home, "@FACTORY_HOME_DIR@": e.UserHome,
		"@FACTORY_USER_CONFIG@": filepath.Join(e.UserHome, ".config")} {
		q, _ := json.Marshal(v)
		text = strings.ReplaceAll(text, k, string(q[1:len(q)-1]))
	}
	if strings.Contains(text, "@FACTORY_") {
		return "", fmt.Errorf("%s has an unknown @FACTORY_ token", src)
	}
	return text, nil
}

// TrustClone pre-registers workspace trust for a clone under <home>/worktrees in ~/.claude.json, so no trust dialog
// blocks the session. Only that project's entry is added; numbers keep their exact text.
func TrustClone(e Env, clone string) error {
	wt := filepath.Join(e.Home, "worktrees") + string(os.PathSeparator)
	if !strings.HasPrefix(clone, wt) {
		return fmt.Errorf("refused: %s is not under %s", clone, wt)
	}
	return trustPath(e, clone)
}

// trustPath adds one project entry with workspace trust to ~/.claude.json (nothing else changes).
func trustPath(e Env, clone string) error {
	path := filepath.Join(e.UserHome, ".claude.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	cur := map[string]any{}
	if err := dec.Decode(&cur); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	projects, _ := cur["projects"].(map[string]any)
	if projects == nil {
		projects = map[string]any{}
	}
	if _, ok := projects[clone]; ok {
		return nil
	}
	projects[clone] = map[string]any{"hasTrustDialogAccepted": true, "hasCompletedProjectOnboarding": true}
	cur["projects"] = projects
	out, err := json.MarshalIndent(cur, "", " ")
	if err != nil {
		return err
	}
	return writeFile(path, string(out)+"\n", 0o600)
}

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
	task, goal := l.Task, ""
	if run != nil {
		task, goal = run.Task, run.Goal
	}
	// a local session of a stable-channel project calls the stable binary; a placed one has its machine's own
	// hivemill, which forwards here, and its hooks are handed on by the CLI
	stable := ""
	if run != nil && l.Machine == "" {
		stable = r.stableFor(run.Project)
	}
	// h is the factory home and user home of the session's machine, files the way to write there.
	h, files, remote := r.Env, place{r: r}, run.cloned() && l.Machine != ""
	var settings string
	var err error
	if remote {
		h, files = Env{Home: remoteBase(run.RemoteHome), UserHome: run.RemoteHome}, r.at(run)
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
	args := []string{"--model", l.Model, "--effort", l.Effort, "--permission-mode", "auto", "--settings", settings,
		"--append-system-prompt-file", sysprompt, "--add-dir", h.Home, "-n", l.Name,
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`}
	if l.Resume != "" {
		sid = l.Resume // --resume keeps the session id; the SessionStart hook records any new one
		args = append(args, "--resume", l.Resume, "--system-prompt-snapshot", "off")
	} else {
		args = append(args, "--session-id", sid)
	}
	env := sessionEnv(r.Env.UserHome, l.Name)
	env["FACTORY_ROLE"], env["FACTORY_HOME"] = l.Role, h.Home
	if err := prepareSessionDirs(env, l.Machine); err != nil { // before the l.Env overrides: they still apply
		return "", err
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
	argv = append(argv, "claude")
	argv = append(argv, args...)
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
	if l.Machine != "" {
		runArgs = append(runArgs, "--on", l.Machine) // a placed session: its hivemill forwards to this coordinator
		if !remote {                                 // a clone-mode worktree was trusted when it was made
			if err := r.trustOn(l.Machine, l.Cwd); err != nil {
				fmt.Fprintf(os.Stderr, "hivemill: trust %s on %s: %v (the trust dialog may show)\n", l.Cwd, l.Machine, err)
			}
		}
	} else if core := r.coreName(); core != "" {
		runArgs = append(runArgs, "--on", core)
	}
	if list, ok := Terminals(r.Tools); ok && alive(list, true, l.Name) {
		// idempotent: a terminal of this name already runs (a pass that crashed after starting it): adopt it
		return sid, nil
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
	if rc, _, errs := r.Tools.HC("send", l.Name, l.Kickoff); rc != 0 {
		return sid, fmt.Errorf("hc send %s: exit %d: %s", l.Name, rc, firstLine(errs))
	}
	role := "task"
	if l.Role == "task-judge" {
		role = "judge"
	}
	if l.SessRole != "" {
		role = l.SessRole
	}
	kind := "first"
	if l.Resume != "" {
		kind = "resume"
	}
	r.recordPrompt(run, role, kind, l.Kickoff)
	_ = r.Store.AddSession(Session{SID: sid, Task: task, Role: role, Agent: l.Name, Model: l.Model, Effort: l.Effort, Started: nowISO()})
	_ = r.Store.Event(r.actor(), "agent", l.Name, "spawn", map[string]string{"role": l.Role, "model": l.Model, "lane": "option-b",
		"machine": machineLabel(l.Machine)})
	_ = r.Log.Emit("session.started", run, Event{Session: sid, Role: role, Model: l.Model, Effort: l.Effort,
		Data: map[string]any{"agent": l.Name, "machine": machineLabel(l.Machine)}})
	return sid, nil
}

// waitReady waits (one blocking loop on the local hc listing, no network) until the terminal reports an idle agent.
// A session that shows Claude Code's workspace trust prompt is an error at once (StuckAtTrust): it would wait there
// forever, and the runner never answers that prompt.
func (r *Runner) waitReady(name string, max time.Duration) error {
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		if err := r.stuckAtTrust(name); err != nil {
			return err
		}
		list, ok := Terminals(r.Tools)
		for _, t := range list {
			if ok && t.Name == name && t.Agent == "claude-code" && (t.Status == "idle" || t.Status == "done") {
				return r.stuckAtTrust(name) // the prompt can show while the agent reads as idle
			}
		}
		time.Sleep(r.Poll)
	}
	return r.stuckAtTrust(name)
}

// Prompt types text into a session (a warm resume: same session, same cache).
func (r *Runner) Prompt(name, text string) error {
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
	rc, out, _ := r.Tools.HC("server", "status")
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
