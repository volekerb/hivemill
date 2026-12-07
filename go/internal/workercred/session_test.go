package workercred

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionCredentialEnforcement(t *testing.T) {
	o := setupOptions(t)
	bin := t.TempDir()
	for _, name := range []string{"gh", "claude"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	policy, _ := json.Marshal(Session{Home: o.Home, Agent: o.Agent, TokenPath: o.TokenPath, Repos: o.Repos})
	env := []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=/wrong", "GH_TOKEN=owner-token", "GITHUB_TOKEN=owner-token", "GIT_CONFIG_GLOBAL=/wrong", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=owner-helper"}
	var output bytes.Buffer
	called := 0
	run := func(mode string) int {
		args := []string{mode, string(policy)}
		if mode == "session" {
			args = append(args, "claude", "--resume", "session-1")
		}
		return Run(args, env, strings.NewReader(""), &output, &output, func(exe string, argv, got []string) error {
			called++
			m := map[string]string{}
			for _, v := range got {
				k, v, _ := strings.Cut(v, "=")
				m[k] = v
			}
			if exe != filepath.Join(bin, "claude") || strings.Join(argv[1:], " ") != "--resume session-1" {
				t.Fatal("wrong executable or arguments")
			}
			if m["HOME"] != o.Home || m["GH_TOKEN"] != "" || m["GITHUB_TOKEN"] != "" || m["GIT_CONFIG_COUNT"] != "0" || m["GIT_CONFIG_GLOBAL"] == "/wrong" {
				t.Fatal("owner credentials survived")
			}
			if m["FACTORY_GH_TOKEN_FILE"] != o.TokenPath || !strings.Contains(m["PATH"], "/ghcred/worker-1/bin:") {
				t.Fatal("worker credentials absent")
			}
			return nil
		})
	}
	if run("session-check") != 0 || called != 0 {
		t.Fatal("preflight launched a process")
	}
	// Exec normally never returns; the injected exec returns so Run refuses.
	if run("session") != 4 || called != 1 {
		t.Fatal("worker was not invoked")
	}
	if err := os.Remove(o.TokenPath); err != nil {
		t.Fatal(err)
	}
	if run("session") != 4 || called != 1 {
		t.Fatal("missing token fell back to owner")
	}
	if err := os.WriteFile(o.TokenPath, []byte("rotated-token"), 0600); err != nil {
		t.Fatal(err)
	}
	if run("session-check") != 0 {
		t.Fatal("rotated token rejected")
	}
	if err := os.Chmod(o.TokenPath, 0644); err != nil {
		t.Fatal(err)
	}
	if run("session-check") != 4 {
		t.Fatal("public token accepted")
	}
	if strings.Contains(output.String(), "owner-token") || strings.Contains(output.String(), o.TokenPath) {
		t.Fatal("credential details leaked")
	}
}

func TestSessionRejectsMalformedPolicyAndRelativePath(t *testing.T) {
	for _, policy := range []string{`{}`, `{"unknown":true}`, `{} {}`, strings.Repeat("x", 16385)} {
		if _, err := sessionEnvironment(policy, map[string]string{"PATH": ".:/usr/bin"}); err == nil {
			t.Fatal("unsafe policy accepted")
		}
	}
}

func TestSessionPreservesConditionalIdentityAndSkipsShim(t *testing.T) {
	o := setupOptions(t)
	bin := t.TempDir()
	shim := filepath.Join(o.Home, ".local/state/factory/ghcred/other/bin")
	if err := os.MkdirAll(shim, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shim, "gh"), []byte("#!/bin/sh\nexit 99\n"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(shim, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(git, "init", "--quiet", filepath.Join(o.Home, "repo"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	t.Chdir(filepath.Join(o.Home, "repo"))
	if err := os.WriteFile(filepath.Join(o.Home, "identity"), []byte("[user]\nname = Included Worker\n"), 0600); err != nil {
		t.Fatal(err)
	}
	realHome, err := filepath.EvalSymlinks(o.Home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(o.Home, ".gitconfig"), []byte("[includeIf \"gitdir:"+filepath.ToSlash(realHome)+"/repo/\"]\npath = identity\n"), 0600); err != nil {
		t.Fatal(err)
	}
	policy, _ := json.Marshal(Session{Home: o.Home, Agent: o.Agent, TokenPath: o.TokenPath, Repos: o.Repos})
	env, err := sessionEnvironment(string(policy), map[string]string{"PATH": alias + ":" + bin + ":" + filepath.Dir(git) + ":/usr/bin:/bin"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(env["GIT_CONFIG_GLOBAL"])
	if err != nil || !strings.Contains(string(b), "Included Worker") {
		t.Fatal("conditional Git identity lost", err)
	}
	if strings.Contains(env["PATH"], alias) {
		t.Fatal("old credential shim remains in PATH")
	}
}
