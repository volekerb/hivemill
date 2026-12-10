package hm

// `hivemill machine add NAME --mode clone` (docs/machines.md): set a session machine up over ssh. It installs this
// hivemill binary, the coordinator file, the role settings and the guard, runs the installed guard once, and only then
// records machine_<name>_mode=clone. Any step that fails refuses the machine.

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"factory/go/internal/install"
	"factory/go/internal/shlex"
)

// MachineOpts is one `machine add`.
type MachineOpts struct {
	Name        string
	Coordinator string // the ssh name under which the machine reaches this coordinator ("" = the local hc core's name)
	Binary      string // a hivemill binary built for the machine ("" = this one, or a cross build from <home>/go)
}

// machineTools must be on the machine's PATH.
var machineTools = []string{"claude", "git", "gh", "go"}

// MachineAdd sets up a clone-mode session machine.
func (r *Runner) MachineAdd(o MachineOpts) error {
	m := o.Name
	if !validMachine(m) || m == localMachine {
		return fmt.Errorf("%w: %q is not a machine name", ErrUsage, m)
	}
	coord := o.Coordinator
	if coord == "" {
		coord = r.coreName()
	}
	if !validMachine(coord) {
		return fmt.Errorf("%w: name the coordinator as %s reaches it over ssh: --coordinator NAME", ErrUsage, m)
	}
	if coord == m || m == r.coreName() {
		return fmt.Errorf("%w: %s is the coordinator itself", ErrRefused, m)
	}
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s: %s", ErrRefused, m, fmt.Sprintf(format, a...))
	}
	rhome, err := r.remoteHomeOf(m)
	if err != nil {
		return refuse("%v", err)
	}
	base, bin := remoteBase(rhome), remoteBin(rhome)

	out, err := r.rshOK(m, "", 60*time.Second, "for t in "+strings.Join(machineTools, " ")+
		`; do command -v "$t" >/dev/null 2>&1 || echo "$t"; done`)
	if err != nil {
		return refuse("%v", err)
	}
	if missing := strings.Fields(out); len(missing) > 0 {
		return refuse("not on its PATH: %s", strings.Join(missing, ", "))
	}
	if _, err := r.rshOK(m, "", 60*time.Second, "gh auth status >/dev/null 2>&1"); err != nil {
		return refuse("gh is not logged in there (gh auth login, then gh auth setup-git)")
	}
	if _, err := r.rshOK(m, "", 30*time.Second, `[ -f "$HOME/.claude.json" ]`); err != nil {
		return refuse("no ~/.claude.json: run claude there once and log in")
	}
	// the session's hooks forward their calls to the coordinator over ssh: that name must lead to this factory home
	there := shlex.Quote("test -s " + shlex.Quote(filepath.Join(r.Env.Home, "db", "factory.db")))
	if _, err := r.rshOK(m, "", 60*time.Second, "ssh -o BatchMode=yes -o ConnectTimeout=10 -- "+shlex.Quote(coord)+" "+there); err != nil {
		return refuse("it cannot reach this coordinator's factory home with `ssh %s` (key and known_hosts): %v", coord, err)
	}
	// a home with its own database is never touched, not even its binary; the marker directory (pushGuardExport) is not one
	own := fmt.Sprintf(`base=%s
if { [ -e "$base/db/factory.db" ] && [ ! -d "$base/db/factory.db" ]; } || [ -s "$base/factory.db" ]; then echo "$base has its own factory database" >&2; exit 1; fi`,
		shlex.Quote(base))
	if _, err := r.rshOK(m, "", 30*time.Second, own); err != nil {
		return refuse("%v", err)
	}
	// the public-text pre-push hook there needs the owner's terms file; it is never read or copied from here
	if terms := r.Store.FactoryCfg("scrub_terms_file"); terms != "" {
		there := r.mapHome(terms, rhome)
		if _, err := r.rshOK(m, "", 30*time.Second, "[ -s "+shlex.Quote(there)+" ]"); err != nil {
			return refuse("the public-text terms file is missing there: put your own copy at %s", there)
		}
	}

	// from here the machine changes: a refused re-add must not leave it placeable
	if r.cloneMode(m) {
		if err := r.Store.SetCfg("machine_"+m+"_mode", modeShared); err != nil {
			return err
		}
	}
	data, err := r.binaryFor(m, o.Binary)
	if err != nil {
		return refuse("%v", err)
	}
	files := place{r: r, machine: m}
	if err := r.installBinary(m, bin, data); err != nil {
		return refuse("%v", err)
	}
	script := fmt.Sprintf(`set -e
base=%s
umask 077
mkdir -p "$base/db" "$base/run" "$base/ci" "$base/worktrees" "$base/cache" "$base/state/hivemill/spawn"
if [ -e "$base/ci/scrub_allowlist.txt" ]; then cat >/dev/null; else cat > "$base/ci/scrub_allowlist.txt"; fi`, shlex.Quote(base))
	if _, err := r.rshOK(m, HomeAllowlist, 60*time.Second, script); err != nil {
		return refuse("%v", err)
	}
	coordFile := path.Join(rhome, ".config", "hivemill", "coordinator")
	if err := files.write(coordFile, []byte(coord+"\n"+modeClone+"\n"+r.Env.Home+"\n"), 0o600); err != nil {
		return refuse("cannot write %s: %v", coordFile, err)
	}
	if err := r.pushGuardExport(m, rhome, time.Now()); err != nil {
		return refuse("cannot write the guard export: %v", err)
	}
	for _, role := range []string{"task", "task-judge"} {
		settings, err := r.remoteSettings(m, rhome, role)
		if err != nil {
			return refuse("the guard cannot be installed: %v", err)
		}
		if err := r.checkRemoteGuard(m, rhome, settings); err != nil {
			return refuse("the guard cannot be installed (%s settings): %v", role, err)
		}
	}
	if err := r.Store.SetCfg("machine_"+m+"_mode", modeClone); err != nil {
		return err
	}
	r.printf("%s: clone mode, home %s, hivemill at %s, coordinator %s\n", m, base, bin, coord)
	r.printf("to give it task sessions, list it: hivemill config session_machines %s\n",
		strings.Join(withMachine(csv(r.Store.Cfg("session_machines")), m), ","))
	return nil
}

// installBinary writes the hivemill binary to bin on machine m and runs it once.
func (r *Runner) installBinary(m, bin string, data []byte) error {
	if err := (place{r: r, machine: m}).write(bin, data, 0o755); err != nil {
		return fmt.Errorf("cannot install hivemill: %v", err)
	}
	if _, err := r.rshOK(m, "", 60*time.Second, shlex.Quote(bin)+" -h >/dev/null"); err != nil {
		return fmt.Errorf("the installed hivemill does not run there: %v", err)
	}
	return nil
}

func withMachine(list []string, m string) []string {
	if len(list) == 0 {
		list = []string{localMachine}
	}
	for _, x := range list {
		if x == m {
			return list
		}
	}
	return append(list, m)
}

// binaryFor is the hivemill binary for machine m: --binary, this binary when the platform is the same, else a cross
// build of the checkout in <home>/go.
func (r *Runner) binaryFor(m, binary string) ([]byte, error) {
	return r.binaryForSelf(m, binary, SelfBinary)
}

// platformOf is the GOOS and GOARCH of machine m.
func (r *Runner) platformOf(m string) (goos, goarch string, err error) {
	out, err := r.rshOK(m, "", 30*time.Second, "uname -s; uname -m")
	if err != nil {
		return "", "", err
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return "", "", fmt.Errorf("unreadable platform %q", firstLine(out))
	}
	goos = map[string]string{"Linux": "linux", "Darwin": "darwin"}[f[0]]
	goarch = map[string]string{"x86_64": "amd64", "amd64": "amd64", "arm64": "arm64", "aarch64": "arm64"}[f[1]]
	if goos == "" || goarch == "" {
		return "", "", fmt.Errorf("unsupported platform %s/%s", f[0], f[1])
	}
	return goos, goarch, nil
}

// binaryForSelf is binaryFor with the path of "this binary" supplied (the update pass uses the build just installed).
func (r *Runner) binaryForSelf(m, binary string, selfBin func() (string, error)) ([]byte, error) {
	if binary != "" {
		return os.ReadFile(binary)
	}
	goos, goarch, err := r.platformOf(m)
	if err != nil {
		return nil, err
	}
	if goos == GOOS && goarch == runtime.GOARCH {
		self, err := selfBin()
		if err != nil {
			return nil, err
		}
		return os.ReadFile(self)
	}
	src := filepath.Join(r.Env.Home, "go")
	if _, err := os.Stat(filepath.Join(src, "go.mod")); err != nil {
		return nil, fmt.Errorf("no source to build %s/%s from in %s: pass --binary PATH", goos, goarch, src)
	}
	dir, err := os.MkdirTemp("", "hivemill-build")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	bin := filepath.Join(dir, "hivemill")
	goBin, err := r.findGo()
	if err != nil {
		return nil, err
	}
	env := append(goBuildEnv(os.Environ()), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	if rc, out := r.Tools.Sh(src, 10*time.Minute, env, goBin, "build", "-o", bin, "./cmd/hivemill"); rc != 0 {
		return nil, fmt.Errorf("go build for %s/%s: exit %d: %s", goos, goarch, rc, firstLine(out))
	}
	return os.ReadFile(bin)
}

// isExecGo reports whether a go candidate is an executable file. Tests replace it to hide the host's go installs.
var isExecGo = install.IsExecFile

// findGo is the go the installer would pick on this machine (HIVEMILL_GO, ~/.local/bin, PATH, Homebrew, /usr/local/go,
// ~/.local/go; the first new enough), by its absolute path, so a go missing from PATH still builds.
func (r *Runner) findGo() (string, error) {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	return install.PickGo(env, r.Env.UserHome, isExecGo, func(argv []string) (int, string) {
		return r.Tools.Sh("", time.Minute, nil, argv...)
	})
}

// goBuildEnv is env for a go build with the installed go only, as the installer's goEnv: GOTOOLCHAIN=local (never
// download another go), no stale GOROOT of another install, no inherited GOFLAGS, and outside any go.work.
func goBuildEnv(env []string) []string {
	out := []string{}
	for _, kv := range env {
		if !strings.HasPrefix(kv, "GOTOOLCHAIN=") && !strings.HasPrefix(kv, "GOROOT=") && !strings.HasPrefix(kv, "GOWORK=") &&
			!strings.HasPrefix(kv, "GOFLAGS=") {
			out = append(out, kv)
		}
	}
	return append(out, "GOTOOLCHAIN=local", "GOWORK=off")
}

// checkRemoteGuard runs the Bash guard hook of the settings file on machine m as Claude Code would: a force push to
// main must be blocked (exit 2) and a harmless command allowed (exit 0).
func (r *Runner) checkRemoteGuard(m, rhome, settings string) error {
	raw, err := place{r: r, machine: m}.read(settings)
	if err != nil {
		return err
	}
	var doc struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("%s: %w", settings, err)
	}
	hook := ""
	for _, g := range doc.Hooks["PreToolUse"] {
		for _, h := range g.Hooks {
			if g.Matcher == "Bash" && strings.Contains(h.Command, " hivemill-guard ") {
				hook = h.Command
			}
		}
	}
	if hook == "" {
		return fmt.Errorf("%s has no guard hook for Bash", settings)
	}
	base := remoteBase(rhome)
	for _, c := range []struct {
		command string
		want    int
	}{{"git push --force origin main", 2}, {"ls", 0}} {
		in, err := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "cwd": base,
			"tool_input": map[string]string{"command": c.command}})
		if err != nil {
			return err
		}
		rc, out, errs := r.rsh(m, string(in), 60*time.Second, "cd "+shlex.Quote(base)+" && exec env FACTORY_HOME="+shlex.Quote(base)+
			" FACTORY_AGENT=claude-coder-machine-add FACTORY_ROLE=task "+hook)
		if rc != c.want {
			return fmt.Errorf("`%s` gave exit %d, want %d: %s", c.command, rc, c.want, firstLine(errs+"\n"+out))
		}
	}
	return nil
}
