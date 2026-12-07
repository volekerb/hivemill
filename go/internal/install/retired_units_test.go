package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRetiredUnitCleanupPreservesForeignLinks(t *testing.T) {
	for _, tc := range []struct {
		user string
		dry  bool
	}{
		{"<unset>", true}, {"<unset>", false}, {"", true}, {"", false}, {"fixture-user", true}, {"fixture-user", false},
	} {
		dry := tc.dry
		name := "apply"
		if dry {
			name = "dry-run"
		}
		t.Run(name+"/user="+tc.user, func(t *testing.T) {
			root := t.TempDir()
			src := filepath.Join(root, "checkout", "systemd")
			dest := filepath.Join(root, "config", "systemd", "user")
			bin := filepath.Join(root, "bin")
			for _, p := range []string{src, bin, filepath.Join(dest, "default.target.wants"), filepath.Join(dest, "other.target.wants")} {
				if err := os.MkdirAll(p, 0700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(p, s string) {
				t.Helper()
				if err := os.WriteFile(p, []byte(s), 0700); err != nil {
					t.Fatal(err)
				}
			}
			link := func(target, p string) {
				t.Helper()
				if err := os.Symlink(target, p); err != nil {
					t.Fatal(err)
				}
			}
			script, err := os.ReadFile("../../../systemd/install.sh")
			if err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(src, "install.sh"), string(script))
			write(filepath.Join(bin, "id"), "#!/bin/sh\necho fixture-fallback\n")
			write(filepath.Join(bin, "loginctl"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$LOGIN_CALLS\"\necho yes\n")
			write(filepath.Join(bin, "systemctl"), "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$UNIT_CALLS\"\nexit 0\n")
			alias := filepath.Join(root, "alias")
			link(src, alias)
			unit := "factory-tick.service"
			own := filepath.Join(dest, unit)
			ownWant := filepath.Join(dest, "default.target.wants", unit)
			foreignWant := filepath.Join(dest, "other.target.wants", unit)
			foreign := filepath.Join(root, "foreign.service")
			write(foreign, "foreign\n")
			link(filepath.Join(alias, unit), own)
			link("../"+unit, ownWant)
			link(foreign, foreignWant)
			foreignUnit := filepath.Join(dest, "factory-up.service")
			link(foreign, foreignUnit)
			regularUnit := filepath.Join(dest, "herdr-server.service")
			write(regularUnit, "local unit\n")
			calls := filepath.Join(root, "calls")
			args := []string{filepath.Join(src, "install.sh")}
			if dry {
				args = append(args, "--dry-run")
			}
			for attempt := 0; attempt < 2; attempt++ {
				cmd := exec.Command("bash", args...)
				for _, item := range os.Environ() {
					if !strings.HasPrefix(item, "USER=") {
						cmd.Env = append(cmd.Env, item)
					}
				}
				if tc.user != "<unset>" {
					cmd.Env = append(cmd.Env, "USER="+tc.user)
				}
				cmd.Env = append(cmd.Env, "LOGIN_CALLS="+filepath.Join(root, "login-calls"), "HOME="+root, "XDG_CONFIG_HOME="+filepath.Join(root, "config"), "PATH="+bin+":"+os.Getenv("PATH"), "UNIT_CALLS="+calls)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("install: %v\n%s", err, out)
				}
				if !strings.Contains(string(out), "still loaded") {
					t.Fatalf("missing active-unit warning: %s", out)
				}
			}
			loginCalls, err := os.ReadFile(filepath.Join(root, "login-calls"))
			if err != nil {
				t.Fatal(err)
			}
			expectedUser := tc.user
			if expectedUser == "<unset>" || expectedUser == "" {
				expectedUser = "fixture-fallback"
			}
			expectedCall := "show-user " + expectedUser + " -p Linger --value\n"
			if string(loginCalls) != strings.Repeat(expectedCall, 2) {
				t.Fatalf("linger calls: %q, want two %q", loginCalls, expectedCall)
			}
			for _, p := range []string{foreignWant, foreignUnit, regularUnit} {
				if _, err := os.Lstat(p); err != nil {
					t.Errorf("removed unrelated entry %s: %v", p, err)
				}
			}
			for _, p := range []string{own, ownWant} {
				_, err := os.Lstat(p)
				if dry && err != nil {
					t.Errorf("dry-run changed %s: %v", p, err)
				}
				if !dry && !os.IsNotExist(err) {
					t.Errorf("retired entry remains %s: %v", p, err)
				}
			}
			b, err := os.ReadFile(calls)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(b), "\n") {
				for _, word := range strings.Fields(line) {
					if word == "stop" || word == "start" || word == "restart" || word == "--now" {
						t.Errorf("changed running services: %s", line)
					}
				}
			}
		})
	}
}
