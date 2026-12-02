// Package installsmoke exercises the real installer in a disposable Linux container.
package installsmoke

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const PublicURL = "https://github.com/volekerb/hivemill.git"
const scripts = "plugins/hivemill/scripts"
const testUser = "hmtest"

var built = []string{"hivemill", "worker-guard"}
var tagRE = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)$`)
var pinRE = regexp.MustCompile(`(?m)^(SHA_[A-Z0-9_]+)="[0-9a-f]{64}"$`)

const fakeClaude = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "2.0.0 (Claude Code)"; exit 0; fi
while true; do sleep 30; done
`
const fakeGH = `#!/bin/sh
case "$1" in
 --version) echo "gh version 2.0.0 (fake)"; exit 0 ;;
 auth) [ "$2" = "status" ] && { echo "Logged in (fake)"; exit 0; } ;;
esac
echo "fake gh: unsupported: $*" >&2
exit 1
`

type Result struct {
	Code   int
	Output string
}
type Runner func(time.Duration, []string, ...string) Result

func RunCommand(timeout time.Duration, env []string, argv ...string) Result {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Env = env
	// Descendants holding output pipes must not defeat the command deadline.
	c.WaitDelay = time.Second
	b, err := c.CombinedOutput()
	if ctx.Err() != nil {
		return Result{124, string(b) + "\ntimed out: " + argv[0]}
	}
	if err == nil {
		return Result{0, string(b)}
	}
	if e, ok := err.(*exec.ExitError); ok {
		return Result{e.ExitCode(), string(b)}
	}
	return Result{127, string(b) + err.Error()}
}

func RootRefusal(r Result) error {
	if r.Code != 1 || !strings.Contains(r.Output, "refusing to run as root") {
		return fmt.Errorf("installer did not refuse root: exit %d: %s", r.Code, r.Output)
	}
	return nil
}
func RerunRefusal(r Result, before, after time.Time) error {
	if r.Code != 4 || !strings.Contains(r.Output, "nothing was touched") || !before.Equal(after) {
		return fmt.Errorf("rerun did not refuse without touching clone: exit %d: %s", r.Code, r.Output)
	}
	return nil
}
func Health(r Result) error {
	if r.Code == 0 || r.Code == 1 && strings.Contains(r.Output, "cannot open database") {
		return nil
	}
	return fmt.Errorf("unexpected health result: exit %d: %s", r.Code, r.Output)
}
func NewestTag(output string) string {
	best := ""
	var nums [3]uint64
	for _, line := range strings.Split(output, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || !strings.HasPrefix(f[1], "refs/tags/") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(f[1], "refs/tags/"), "^{}")
		m := tagRE.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		var n [3]uint64
		valid := true
		for i := range n {
			var err error
			n[i], err = strconv.ParseUint(m[i+1], 10, 64)
			if err != nil {
				valid = false
			}
		}
		if !valid {
			continue
		}
		if best == "" || n[0] > nums[0] || n[0] == nums[0] && (n[1] > nums[1] || n[1] == nums[1] && n[2] > nums[2]) {
			best = name
			nums = n
		}
	}
	return best
}
func GoBinDir() (string, error) {
	p, err := exec.LookPath("go")
	if err != nil {
		return "", fmt.Errorf("no go on PATH: run actions/setup-go first")
	}
	p, err = filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	return filepath.Dir(p), nil
}
func UserPath(home, goDir string) string {
	return home + "/.local/bin:" + goDir + ":/usr/local/bin:/usr/bin:/bin"
}
func UserCommand(home, goDir string, args, extra []string) []string {
	c := []string{"runuser", "-u", testUser, "--", "env", "-i", "HOME=" + home, "PATH=" + UserPath(home, goDir), "LANG=C.UTF-8"}
	c = append(c, extra...)
	return append(c, args...)
}

// A check failure unwinds only this smoke run, including all temporary-directory
// cleanup. Unexpected panics are not swallowed.
type failure struct{ message string }
type harness struct {
	run Runner
	out io.Writer
}

func (h harness) need(ok bool, msg, out string) {
	if !ok {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) > 25 {
			lines = lines[len(lines)-25:]
		}
		panic(failure{msg + "\n" + strings.Join(lines, "\n")})
	}
	fmt.Fprintln(h.out, "ok:", msg)
}
func (h harness) must(err error) {
	if err != nil {
		panic(failure{err.Error()})
	}
}
func (h harness) command(env []string, args ...string) Result {
	return h.run(15*time.Minute, env, args...)
}
func (h harness) good(env []string, args ...string) string {
	r := h.command(env, args...)
	h.need(r.Code == 0, strings.Join(args[:min(2, len(args))], " ")+" succeeded", r.Output)
	return r.Output
}
func environment(k, v string) []string {
	out := []string{}
	for _, s := range os.Environ() {
		if !strings.HasPrefix(s, k+"=") {
			out = append(out, s)
		}
	}
	return append(out, k+"="+v)
}

func stage(h harness, ws, dest string) (string, string) {
	rel := filepath.Join(dest, "release")
	dir := filepath.Join(dest, "plugin", "scripts")
	h.must(os.MkdirAll(rel, 0755))
	h.must(os.MkdirAll(dir, 0755))
	out := h.good(nil, "go", "-C", filepath.Join(ws, "go"), "env", "GOOS", "GOARCH")
	fields := strings.Fields(out)
	h.need(len(fields) >= 2, "go env names platform", out)
	asset := filepath.Join(rel, "hivemill-install-"+fields[len(fields)-2]+"-"+fields[len(fields)-1])
	h.good(environment("CGO_ENABLED", "0"), "go", "-C", filepath.Join(ws, "go"), "build", "-trimpath", "-buildvcs=false", "-o", asset, "./cmd/hivemill-install")
	data, err := os.ReadFile(asset)
	h.must(err)
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	shim, err := os.ReadFile(filepath.Join(ws, scripts, "install"))
	h.must(err)
	h.need(pinRE.Match(shim), "verifier shim has pins", "")
	shim = pinRE.ReplaceAll(shim, []byte(`${1}="`+digest+`"`))
	h.must(os.WriteFile(filepath.Join(dir, "install"), shim, 0755))
	launch, err := os.ReadFile(filepath.Join(ws, scripts, "install.sh"))
	h.must(err)
	h.must(os.WriteFile(filepath.Join(dir, "install.sh"), launch, 0755))
	h.must(filepath.WalkDir(dest, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chmod(path, 0755)
	}))
	return filepath.Join(dir, "install.sh"), "file://" + rel
}

// Stage builds and repins a temporary verifier; no checked-in pin is changed.
func Stage(ws, dest string, run Runner, out io.Writer) (installer, base string, err error) {
	defer recoverFailure(&err)
	installer, base = stage(harness{run, out}, ws, dest)
	return
}
func recoverFailure(err *error) {
	if v := recover(); v != nil {
		if f, ok := v.(failure); ok {
			*err = fmt.Errorf("%s", f.message)
		} else {
			panic(v)
		}
	}
}

type Options struct{ Mode, Workspace, SHA, RepoURL string }

func Run(o Options, out io.Writer) (err error) {
	defer recoverFailure(&err)
	h := harness{RunCommand, out}
	h.need(o.Mode == "head" || o.Mode == "latest", "mode is head or latest", "")
	h.need(runtime.GOOS == "linux" && os.Geteuid() == 0, "run as root inside a disposable Linux container; creates a user and installs packages", "")
	ws, e := filepath.Abs(o.Workspace)
	h.must(e)
	ws, e = filepath.EvalSymlinks(ws)
	h.must(e)
	if o.RepoURL == "" {
		o.RepoURL = PublicURL
	}
	env := environment("DEBIAN_FRONTEND", "noninteractive")
	h.good(env, "apt-get", "update", "-qq")
	h.good(env, "apt-get", "install", "-y", "-qq", "--no-install-recommends", "git", "ca-certificates", "curl")
	goDir, e := GoBinDir()
	h.must(e)
	dest, e := os.MkdirTemp("", "hivemill-installer-")
	h.must(e)
	defer os.RemoveAll(dest)
	installer, base := stage(h, ws, dest)
	h.must(RootRefusal(h.command(environment("HIVEMILL_INSTALL_BASE_URL", base), installer, "--yes", "--no-systemd")))
	if o.Mode == "latest" {
		r := h.run(120*time.Second, nil, "git", "ls-remote", "--tags", o.RepoURL)
		h.need(r.Code == 0, "list release tags", r.Output)
		tag := NewestTag(r.Output)
		h.need(tag != "", "repository has a release tag", r.Output)
		d, e := os.MkdirTemp("", "install-release-")
		h.must(e)
		defer os.RemoveAll(d)
		dst := filepath.Join(d, "release")
		r = h.run(300*time.Second, nil, "git", "clone", "-q", "--depth", "1", "--branch", tag, o.RepoURL, dst)
		h.need(r.Code == 0, "clone latest release", r.Output)
		for _, b := range built {
			st, e := os.Stat(filepath.Join(dst, "go", "cmd", b))
			if os.IsNotExist(e) || e == nil && !st.IsDir() {
				fmt.Fprintf(out, "SKIP: latest release %s predates the hivemill-only installer\n", tag)
				return nil
			}
			h.must(e)
		}
	}
	h.good(nil, "useradd", "-m", "-s", "/bin/bash", testUser)
	u, e := user.Lookup(testUser)
	h.must(e)
	uid, e := strconv.Atoi(u.Uid)
	h.must(e)
	gid, e := strconv.Atoi(u.Gid)
	h.must(e)
	home := u.HomeDir
	bin := filepath.Join(home, ".local", "bin")
	for _, d := range []string{filepath.Join(home, ".local"), bin, filepath.Join(home, ".claude")} {
		h.must(os.MkdirAll(d, 0755))
		h.must(os.Chown(d, uid, gid))
	}
	for name, text := range map[string]string{"claude": fakeClaude, "gh": fakeGH} {
		p := filepath.Join(bin, name)
		h.must(os.WriteFile(p, []byte(text), 0755))
		h.must(os.Chown(p, uid, gid))
	}
	cred := filepath.Join(home, ".claude", ".credentials.json")
	h.must(os.WriteFile(cred, []byte("{}\n"), 0600))
	h.must(os.Chown(cred, uid, gid))
	asUser := func(args ...string) Result {
		return h.command(nil, UserCommand(home, goDir, args, []string{"HIVEMILL_INSTALL_BASE_URL=" + base})...)
	}
	r := asUser("go", "version")
	h.need(r.Code == 0, "plain user can run Go", r.Output)
	r = asUser(installer, "--check", "--no-systemd")
	h.need(r.Code == 3 && regexp.MustCompile(`(?m)^missing herdr `).MatchString(r.Output), "check reports missing herdr", r.Output)
	for _, name := range []string{"claude", "gh-auth", "go"} {
		h.need(regexp.MustCompile(`(?m)^ok `+name+` `).MatchString(r.Output), "check sees "+name, r.Output)
	}
	which := []string{"--repo-url", o.RepoURL, "--ref", "latest"}
	if o.Mode == "head" {
		sha := o.SHA
		if sha == "" {
			sha = strings.TrimSpace(h.good(nil, "git", "-C", ws, "-c", "safe.directory="+ws, "rev-parse", "HEAD"))
		}
		h.need(regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(sha), "head SHA is valid", "")
		src := filepath.Join(home, "workspace-copy")
		h.good(nil, "cp", "-a", ws, src)
		h.good(nil, "chown", "-R", u.Uid+":"+u.Gid, src)
		which = []string{"--repo-url", "file://" + src, "--ref", sha}
	}
	cmd := append([]string{installer, "--yes", "--no-systemd"}, which...)
	r = asUser(cmd...)
	fmt.Fprint(out, r.Output)
	lines := strings.Split(strings.TrimSpace(r.Output), "\n")
	h.need(r.Code == 0 && strings.HasPrefix(lines[len(lines)-1], "RESULT PASS"), "installer exits 0 with RESULT PASS", r.Output)
	h.need(regexp.MustCompile(`(?m)^\[ok\] [0-9]+ tools: .*herdr v[0-9.]+ \(size\+sha256 verified\)`).MatchString(r.Output), "herdr download verified", r.Output)
	for _, name := range append([]string{"herdr"}, built...) {
		st, e := os.Stat(filepath.Join(bin, name))
		h.must(e)
		h.need(!st.IsDir() && st.Mode()&0111 != 0, name+" installed and executable", "")
	}
	if o.Mode == "head" {
		h.need(regexp.MustCompile(`hc [0-9.]+ \(size\+sha256 verified\)`).MatchString(r.Output), "herdr-core download verified", r.Output)
		core := asUser("hc", "--version")
		h.need(core.Code == 0 && strings.HasPrefix(strings.TrimSpace(core.Output), "hc "), "native runner dependency executes", core.Output)
	}
	h.must(Health(asUser("hivemill", "health")))
	target := filepath.Join(home, "factory", "bin", "hivemill")
	before, e := os.Stat(target)
	h.must(e)
	r = asUser(cmd...)
	after, e := os.Stat(target)
	h.must(e)
	h.must(RerunRefusal(r, before.ModTime(), after.ModTime()))
	fmt.Fprintf(out, "ALL CHECKS PASSED (%s)\n", o.Mode)
	return nil
}
