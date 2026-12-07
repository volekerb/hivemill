package install

import (
	"os"
	"path/filepath"
	"strings"
)

// goNotFound is the one fix line printed when no go binary is found.
const goNotFound = "go not found: install Go 1.27 or newer (brew install go, or https://go.dev/dl) or set HIVEMILL_GO=/path/to/go"

// goFallbacks are the usual install places of go that are often missing from PATH: Homebrew on Apple silicon, the
// go.dev tarball, Homebrew on Intel Macs. FindGo also tries ~/.local/go/bin/go.
var goFallbacks = []string{"/opt/homebrew/bin/go", "/usr/local/go/bin/go", "/usr/local/bin/go"}

// FindGo returns the go binary to build with: $HIVEMILL_GO when set, then go on PATH (with ~/.local/bin first, as
// the installer's children see it), then the fallbacks above, then ~/.local/go/bin/go. isExec reports whether a path
// is an executable file. When none is found the error is goNotFound.
func FindGo(env map[string]string, home string, isExec func(string) bool) (string, error) {
	if p := strings.TrimSpace(env["HIVEMILL_GO"]); p != "" {
		if isExec(p) {
			return p, nil
		}
		return "", stepf("HIVEMILL_GO=%s is not an executable file; point it at a go binary or unset it", p)
	}
	pathVar, ok := env["PATH"]
	if !ok {
		pathVar = defaultPathSetting
	}
	var cands []string
	for _, dir := range strings.Split(filepath.Join(home, ".local", "bin")+":"+pathVar, ":") {
		if dir == "" {
			dir = "."
		}
		cands = append(cands, filepath.Join(dir, "go"))
	}
	cands = append(cands, goFallbacks...)
	cands = append(cands, filepath.Join(home, ".local", "go", "bin", "go"))
	for _, c := range cands {
		if isExec(c) {
			return c, nil
		}
	}
	return "", stepf("%s", goNotFound)
}

// isExecFile reports whether path is a regular file with an executable bit, following symlinks.
func isExecFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0
}

// LookGo finds go on the real machine.
func (h *OSHost) LookGo() (string, error) { return FindGo(h.Env, h.HomeDir, isExecFile) }

// goCmd is a go command run with GOTOOLCHAIN=local, so a build uses the installed go and never downloads another.
func goCmd(goBin string, args ...string) []string {
	return append([]string{"env", "GOTOOLCHAIN=local", goBin}, args...)
}
