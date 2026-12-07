package workercred

import (
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
)

// Run is the database-free helper command. exec replaces the shim with the real
// gh process; tests inject it so no authenticated command is launched.
func Run(args []string, environ []string, in io.Reader, out, errOut io.Writer, exec func(string, []string, []string) error) int {
	env := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	if len(args) >= 2 && (args[0] == "session" || args[0] == "session-check") {
		if (args[0] == "session-check" && len(args) != 2) || (args[0] == "session" && len(args) < 3) {
			return 2
		}
		if args[0] == "session" && args[2] != "claude" {
			return 2
		}
		next, err := sessionEnvironment(args[1], env)
		if err != nil {
			fmt.Fprintln(errOut, "worker credentials unavailable: session not started")
			return 4
		}
		if args[0] == "session-check" {
			return 0
		}
		bin, err := sessionExecutable(next["PATH"], args[2])
		if err == nil {
			_ = exec(bin, append([]string{bin}, args[3:]...), environmentList(next))
		}
		fmt.Fprintln(errOut, "cannot run worker session executable")
		return 4
	}
	if len(args) == 3 && args[0] == "git-credential" {
		if err := GitCredential(args[1], args[2], env, in, out); err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		return 0
	}
	if len(args) >= 3 && args[0] == "gh-shim" {
		realGH, config := args[1], args[2]
		if !filepath.IsAbs(realGH) || !filepath.IsAbs(config) {
			fmt.Fprintln(errOut, "worker gh requires absolute executable and config paths")
			return 4
		}
		token, err := Token(env)
		if err != nil {
			fmt.Fprintln(errOut, "worker gh token unavailable: gh not run")
			return 4
		}
		for _, k := range []string{"GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN"} {
			delete(env, k)
		}
		env["GH_TOKEN"], env["GH_CONFIG_DIR"], env["GH_PROMPT_DISABLED"] = token, config, "1"
		keys := make([]string, 0, len(env))
		for k := range env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		nextEnv := make([]string, 0, len(keys))
		for _, k := range keys {
			nextEnv = append(nextEnv, k+"="+env[k])
		}
		argv := append([]string{realGH}, args[3:]...)
		_ = exec(realGH, argv, nextEnv)
		fmt.Fprintln(errOut, "cannot run worker gh executable")
		return 4 // successful exec never returns; never expose its error or argv
	}
	fmt.Fprintln(errOut, "usage: hivemill worker-credential git-credential REPOS get|store|erase | gh-shim GH CONFIG_DIR [args...]")
	return 2
}
