package workercred

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Session contains policy, never a token. Resolve executables and read credentials
// on the machine that actually runs the worker, including placed sessions.
type Session struct {
	Home, Agent, TokenPath string
	Repos                  []string
}

func sessionEnvironment(policy string, env map[string]string) (map[string]string, error) {
	var s Session
	d := json.NewDecoder(strings.NewReader(policy))
	d.DisallowUnknownFields()
	if len(policy) > 16384 || d.Decode(&s) != nil || d.Decode(new(any)) != io.EOF {
		return nil, ErrSetup
	}
	// Do not search another worker's credential shim, even through a PATH symlink.
	var dirs []string
	for _, dir := range filepath.SplitList(env["PATH"]) {
		if !filepath.IsAbs(dir) {
			return nil, ErrSetup
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			continue
		}
		if strings.Contains(filepath.ToSlash(real)+"/", "/ghcred/") {
			continue
		}
		dirs = append(dirs, dir)
	}
	path := strings.Join(dirs, string(os.PathListSeparator))
	gh, err := sessionExecutable(path, "gh")
	if err != nil {
		return nil, err
	}
	bin, err := os.Executable()
	if err != nil {
		return nil, ErrSetup
	}
	identity := func(key string) string {
		git, err := sessionExecutable(path, "git")
		if err != nil {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, git, "config", "--global", "--includes", "--get", key)
		cmd.Env = []string{"HOME=" + s.Home, "PATH=" + path, "GIT_CONFIG_NOSYSTEM=1"}
		b, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	prepared, err := Prepare(Setup{Home: s.Home, Agent: s.Agent, TokenPath: s.TokenPath,
		Repos: s.Repos, Binary: bin, GH: gh, Path: path, Name: identity("user.name"), Email: identity("user.email")})
	if err != nil {
		return nil, err
	}
	// The policy home and prepared credential settings win over launch overrides.
	env["HOME"] = s.Home
	for k, v := range prepared {
		env[k] = v
	}
	return env, nil
}

func sessionExecutable(path, name string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		p := filepath.Join(dir, name)
		real, err := filepath.EvalSymlinks(p)
		if err != nil || strings.Contains(filepath.ToSlash(real)+"/", "/ghcred/") {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0 {
			return p, nil
		}
	}
	return "", ErrSetup
}

func environmentList(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(keys))
	for _, k := range keys {
		result = append(result, k+"="+env[k])
	}
	return result
}
