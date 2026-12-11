package hm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"factory/go/internal/shlex"
)

// A project's preflight (gap 7 of the flow study): before a pass dispatches a task of a project, the project's
// environment is checked for what a task session or the gate needs and cannot fix itself. The push token must carry the
// workflow scope when the base branch has .github/workflows, and every program the gate command calls must be on the
// gate's PATH. A project with a problem is not dispatched (Queue, BlockedPreflight), and `hivemill health` names it.

// preflightTTL is how long a preflight result holds before the next pass probes the project again.
const preflightTTL = time.Hour

// preflightMeta is the meta key of a project's cached preflight result.
func preflightMeta(project string) string { return "preflight:" + project }

type preflightResult struct {
	At       string   `json:"at"`
	Gate     string   `json:"gate"`
	Problems []string `json:"problems"`
}

// projectPreflight is ProjectPreflight cached in meta for preflightTTL, and probed again at once when the gate changes.
// A project without a row (or a store that is not SQLite) has nothing to check.
func (r *Runner) projectPreflight(project string, now time.Time) []string {
	s, err := r.sq()
	if err != nil || project == "" {
		return nil
	}
	ps, err := s.Projects()
	if err != nil {
		return nil
	}
	i := slices.IndexFunc(ps, func(p Project) bool { return p.ID == project })
	if i < 0 {
		return nil
	}
	gates := r.preflightGates(project)
	key := strings.Join(gates, "\n")
	var c preflightResult
	if json.Unmarshal([]byte(r.Store.Meta(preflightMeta(project))), &c) == nil && c.Gate == key {
		if at, err := time.Parse(time.RFC3339, c.At); err == nil && now.Sub(at) >= 0 && now.Sub(at) < preflightTTL {
			return c.Problems
		}
	}
	problems := r.ProjectPreflight(ps[i])
	if b, err := json.Marshal(preflightResult{At: now.UTC().Format(time.RFC3339), Gate: key, Problems: problems}); err == nil {
		_ = r.Store.SetMeta(preflightMeta(project), string(b))
	}
	return problems
}

// preflightGates are the gate commands of a project: gate_cmd, and pr_gate_cmd when it differs.
func (r *Runner) preflightGates(project string) []string {
	var out []string
	if cmd, _, err := r.readProjectGate(project); err == nil && strings.TrimSpace(cmd) != "" {
		out = append(out, cmd)
	}
	if cmd, _, err := r.readPRGate(project); err == nil && strings.TrimSpace(cmd) != "" && !slices.Contains(out, cmd) {
		out = append(out, cmd)
	}
	return out
}

// ProjectPreflight probes a project's environment and returns each missing item, worded for the owner (none = ready).
// A probe that cannot tell (no origin ref, gh failing, a token without a scopes header) reports nothing, so a passing
// project is never held on a guess.
func (r *Runner) ProjectPreflight(p Project) []string {
	var out []string
	if why := r.preflightTokenScope(p); why != "" {
		out = append(out, why)
	}
	path := envValue(cleanEnv(), "PATH")
	var seen []string
	for _, gate := range r.preflightGates(p.ID) {
		for _, tool := range gateTools(gate) {
			if slices.Contains(seen, tool) {
				continue
			}
			seen = append(seen, tool)
			if !onPath(tool, path) {
				out = append(out, fmt.Sprintf("gate tool `%s` is not on PATH (gate `%s`): install it on the runner", tool, gate))
			}
		}
	}
	return out
}

// preflightTokenScope names a push token without the workflow scope when the project's base branch has workflow
// files: GitHub refuses a push that changes one. It reads the scopes header of the token gh pushes with.
func (r *Runner) preflightTokenScope(p Project) string {
	if r.Tools.Git == nil || r.Tools.GH == nil || p.RepoPath == "" {
		return ""
	}
	base := or(p.Base, "main")
	rc, listed, _ := r.Tools.Git(p.RepoPath, "ls-tree", "--name-only", "origin/"+base, "--", ".github/workflows")
	if rc != 0 || strings.TrimSpace(listed) == "" {
		return ""
	}
	rc, out, _ := r.Tools.GH("", "api", "-i", "user")
	if rc != 0 {
		return ""
	}
	scopes, ok := oauthScopes(out)
	if !ok || slices.Contains(scopes, "workflow") {
		return ""
	}
	return "push token lacks the `workflow` scope and the repo has .github/workflows: a push that changes a workflow file is refused (`gh auth refresh -s workflow`)"
}

// oauthScopes reads the X-OAuth-Scopes header of a `gh api -i` reply; ok is false when the reply has none (a
// fine-grained or app token, whose permissions the header does not list).
func oauthScopes(reply string) (scopes []string, ok bool) {
	for _, line := range strings.Split(reply, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			break // end of the headers
		}
		name, value, found := strings.Cut(line, ":")
		if !found || !strings.EqualFold(strings.TrimSpace(name), "X-OAuth-Scopes") {
			continue
		}
		for _, s := range strings.Split(value, ",") {
			if s = strings.TrimSpace(s); s != "" {
				scopes = append(scopes, s)
			}
		}
		return scopes, true
	}
	return nil, false
}

// gateShellWords are bash keywords and builtins a gate command may start a command with; none needs PATH.
var gateShellWords = []string{"!", "{", "}", "[", "[[", "]]", ".", ":", "alias", "case", "cd", "command", "do", "done",
	"echo", "elif", "else", "esac", "eval", "exec", "exit", "export", "false", "fi", "for", "function", "if", "in",
	"local", "printf", "pushd", "popd", "read", "return", "set", "shift", "source", "test", "then", "time", "trap",
	"true", "type", "ulimit", "umask", "unset", "until", "wait", "while"}

// gateTools are the programs a gate command runs by name: the first word of each simple command, past variable
// assignments, redirections and shell keywords. Paths, words with an expansion and anything the lexer cannot read are
// left out: they are not looked up on PATH.
func gateTools(cmd string) []string {
	toks, err := shlex.Script(cmd)
	if err != nil {
		return nil
	}
	var out []string
	start, redirect := true, false
	for _, t := range toks {
		switch {
		case t == "&&" || t == "||" || t == ";" || t == "|" || t == "&" || t == "|&" || t == "(" || t == ")" || t == ";;":
			start, redirect = true, false
			continue
		case strings.Trim(t, "<>&") == "" || strings.HasSuffix(t, ">") || strings.HasSuffix(t, "<"):
			redirect = true // the next word is a file or a descriptor, not a command
			continue
		case redirect:
			redirect = false
			continue
		case !start:
			continue
		}
		if name, _, ok := strings.Cut(t, "="); ok && name != "" && !strings.ContainsAny(name, "/$") {
			continue // VAR=value before the command
		}
		if slices.Contains(gateShellWords, t) {
			if t == "then" || t == "do" || t == "else" || t == "if" || t == "while" || t == "until" || t == "!" ||
				t == "{" || t == "elif" || t == "time" || t == "exec" {
				continue // a command follows
			}
			start = false
			continue
		}
		start = false
		if strings.ContainsAny(t, "/$`*?~") || slices.Contains(out, t) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// onPath reports whether an executable file named tool is in one of path's directories.
func onPath(tool, path string) bool {
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		if fi, err := os.Stat(filepath.Join(dir, tool)); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}

// envValue is the value of name in env ("" when unset).
func envValue(env []string, name string) string {
	for _, kv := range slices.Backward(env) {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v
		}
	}
	return ""
}

// preflightCheck is `hivemill health`'s line for each configured project whose preflight fails.
func (r *Runner) preflightCheck(now time.Time) *OwnerAlert {
	var refs, lines []string
	for _, p := range csv(r.Store.Cfg("projects")) {
		problems := r.projectPreflight(p, now)
		if len(problems) == 0 {
			continue
		}
		refs = append(refs, p+": "+strings.Join(problems, "; "))
		for _, why := range problems {
			lines = append(lines, "  "+p+": "+why)
		}
	}
	if len(refs) == 0 {
		return nil
	}
	return &OwnerAlert{Kind: "hivemill-preflight", Ref: truncate("preflight failed, not dispatched: "+strings.Join(refs, " | "), 1500),
		Text: fmt.Sprintf("%d project(s) not dispatched until their preflight passes:\n%s", len(refs), strings.Join(lines, "\n"))}
}
