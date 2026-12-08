package install

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// goMinMinor is the minimum Go 1.x minor version go/go.mod asks for; with GOTOOLCHAIN=local an older go cannot build.
const goMinMinor = 27

// goNotFound is the one fix line printed when no go binary is found.
const goNotFound = "go not found: install Go 1.27 or newer (brew install go, or https://go.dev/dl) or set HIVEMILL_GO=/path/to/go"

// goFallbacks are the usual install places of go that are often missing from PATH: Homebrew on Apple silicon, the
// go.dev tarball, Homebrew on Intel Macs. FindGo also tries ~/.local/go/bin/go.
var goFallbacks = []string{"/opt/homebrew/bin/go", "/usr/local/go/bin/go", "/usr/local/bin/go"}

// FindGo returns the go binary to build with: $HIVEMILL_GO when set, then go on PATH (with ~/.local/bin first, as
// the installer's children see it), then the fallbacks above, then ~/.local/go/bin/go. isExec reports whether a path
// is an executable file. When none is found the error is goNotFound.
func FindGo(env map[string]string, home string, isExec func(string) bool) (string, error) {
	all, err := FindGoAll(env, home, isExec)
	if err != nil {
		return "", err
	}
	return all[0], nil
}

// FindGoAll is every executable go in FindGo's order, without duplicates, so a caller can pass over one that is too
// old or does not run. $HIVEMILL_GO is an explicit choice: when set it is the only candidate.
func FindGoAll(env map[string]string, home string, isExec func(string) bool) ([]string, error) {
	if p := strings.TrimSpace(env["HIVEMILL_GO"]); p != "" {
		if isExec(p) {
			return []string{absPath(p)}, nil
		}
		return nil, stepf("HIVEMILL_GO=%s is not an executable file; point it at a go binary or unset it", p)
	}
	pathVar, ok := env["PATH"]
	if !ok {
		pathVar = defaultPathSetting
	}
	var cands []string
	for _, dir := range strings.Split(filepath.Join(home, ".local", "bin")+":"+pathVar, ":") {
		if !filepath.IsAbs(dir) { // like exec.LookPath's ErrDot: never run a go found relative to the current directory
			continue
		}
		cands = append(cands, filepath.Join(dir, "go"))
	}
	cands = append(cands, goFallbacks...)
	cands = append(cands, filepath.Join(home, ".local", "go", "bin", "go"))
	var found []string
	seen := map[string]bool{}
	for _, c := range cands {
		if isExec(c) && !seen[c] {
			seen[c] = true
			found = append(found, absPath(c))
		}
	}
	if len(found) == 0 {
		return nil, stepf("%s", goNotFound)
	}
	return found, nil
}

// pickGo runs `go version` on each candidate in order and returns the first that runs and is new enough, with its
// version output. When none is, the error is the first candidate's one fix line.
func pickGo(cands []string, run func(argv []string) (int, string)) (goBin, out string, err error) {
	var first error
	for _, c := range cands {
		rc, o := run(goCmd(c, "version"))
		var e error
		if rc != 0 {
			e = stepf("%s version failed (rc=%d: %s); reinstall Go or set HIVEMILL_GO=/path/to/go", c, rc, lastLine(o))
		} else {
			e = checkGoVersion(c, o)
		}
		if e == nil {
			return c, o, nil
		}
		if first == nil {
			first = e
		}
	}
	if first == nil {
		first = stepf("%s", goNotFound)
	}
	return "", "", first
}

// absPath makes a relative hit absolute, so a build run in another directory still runs the file that was checked.
func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// goVersionRe reads the `go version` line only, not a warning go printed before it: a devel build, or go1.N with
// an optional rc or beta suffix.
var goVersionRe = regexp.MustCompile(`(?m)^go version (?:devel\b|go1\.(\d+)((?:rc|beta)\d+)?\b).*$`)

// goVersionLine is the `go version` line of out, or out trimmed when there is none.
func goVersionLine(out string) string {
	if m := goVersionRe.FindString(out); m != "" {
		return strings.TrimSpace(m)
	}
	return strings.TrimSpace(out)
}

// checkGoVersion returns one fix line when `go version` output is not a go version, or names a go older than
// go1.goMinMinor (an rc or beta of that minor is older too). A devel build passes.
func checkGoVersion(goBin, out string) error {
	m := goVersionRe.FindStringSubmatch(out)
	if m == nil {
		return stepf("%s version printed no go version (%s); point HIVEMILL_GO=/path/to/go at a real go", goBin, lastLine(out))
	}
	if m[1] == "" { // devel
		return nil
	}
	if minor, err := strconv.Atoi(m[1]); err == nil && (minor < goMinMinor || minor == goMinMinor && m[2] != "") {
		return stepf("%s is go1.%d%s, older than go1.%d: install Go 1.%d or newer (brew upgrade go) or set HIVEMILL_GO=/path/to/go",
			goBin, minor, m[2], goMinMinor, goMinMinor)
	}
	return nil
}

// lastLine is the last non-empty line of out, trimmed.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// isExecFile reports whether path is a regular file with an executable bit, following symlinks.
func isExecFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

// LookGo finds every go on the real machine.
func (h *OSHost) LookGo() ([]string, error) { return FindGoAll(h.Env, h.HomeDir, isExecFile) }

// goEnv runs go with GOTOOLCHAIN=local, so a build uses the installed go and never downloads another; with no stale
// GOROOT of another install; and outside any go.work. env is called by its absolute path, so a minimal PATH without
// /usr/bin still finds it.
var goEnv = []string{"/usr/bin/env", "-u", "GOROOT", "GOTOOLCHAIN=local", "GOWORK=off"}

// goCmd is goBin args run under goEnv.
func goCmd(goBin string, args ...string) []string {
	return append(append(append([]string{}, goEnv...), goBin), args...)
}

// IsExecFile reports whether path is a regular file with an executable bit, following symlinks.
func IsExecFile(path string) bool { return isExecFile(path) }

// PickGo is the installer's go choice for another caller: FindGoAll's candidates, then the first whose
// `go version` runs and is new enough. run gets the version argv under goEnv. The error is the installer's one fix line.
func PickGo(env map[string]string, home string, isExec func(string) bool, run func(argv []string) (int, string)) (string, error) {
	cands, err := FindGoAll(env, home, isExec)
	if err != nil {
		return "", err
	}
	goBin, _, err := pickGo(cands, run)
	return goBin, err
}
