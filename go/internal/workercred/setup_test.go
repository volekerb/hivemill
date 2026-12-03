package workercred

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func setupOptions(t *testing.T) Setup {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "factory")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(dir, "worker-token")
	if err := os.WriteFile(token, []byte("zz-secret-only-in-input"), 0600); err != nil {
		t.Fatal(err)
	}
	return Setup{Home: home, Agent: "worker-1", TokenPath: token, Binary: "/opt/with space/hivemill", GH: "/opt/tools/gh", Path: "/usr/bin:/bin", Repos: []string{"org/repo"}, Name: "Worker", Email: "1+zz-test@users.noreply.github.com"}
}

func TestPrepareContainsPathsNotTokens(t *testing.T) {
	o := setupOptions(t)
	for i := 0; i < 2; i++ {
		env, err := Prepare(o)
		if err != nil {
			t.Fatal(err)
		}
		if env["FACTORY_GH_TOKEN_FILE"] != o.TokenPath || env["GH_TOKEN"] != "" || env["GIT_CONFIG_COUNT"] != "0" {
			t.Fatal("wrong environment")
		}
		root := filepath.Dir(env["GIT_CONFIG_GLOBAL"])
		for _, rel := range []string{"gitconfig", "bin/gh"} {
			p := filepath.Join(root, rel)
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(b), "zz-secret-only-in-input") || !strings.Contains(string(b), "worker-credential") {
				t.Fatal("unsafe generated file")
			}
			info, _ := os.Stat(p)
			want := os.FileMode(0600)
			if rel == "bin/gh" {
				want = 0700
			}
			if info.Mode().Perm() != want {
				t.Fatal("wrong file mode")
			}
		}
		for _, rel := range []string{".", "bin", "gh"} {
			info, err := os.Stat(filepath.Join(root, rel))
			if err != nil || info.Mode().Perm() != 0700 {
				t.Fatal("wrong directory mode")
			}
		}
	}
}

func TestPrepareRefusesDirectoryLinksAndReplacesFileLinks(t *testing.T) {
	for _, part := range []string{".local", ".local/state/hivemill/ghcred/worker-1", ".local/state/hivemill/ghcred/worker-1/bin", ".local/state/hivemill/ghcred/worker-1/gh"} {
		t.Run(part, func(t *testing.T) {
			o := setupOptions(t)
			path := filepath.Join(o.Home, part)
			outside := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
			if _, err := Prepare(o); err != ErrSetup {
				t.Fatal("directory link accepted")
			}
			files, _ := os.ReadDir(outside)
			if len(files) != 0 {
				t.Fatal("wrote through directory link")
			}
		})
	}
	o := setupOptions(t)
	env, err := Prepare(o)
	if err != nil {
		t.Fatal(err)
	}
	victim := tokenFile(t, "sentinel")
	p := env["GIT_CONFIG_GLOBAL"]
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, p); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(o); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(victim)
	if string(b) != "sentinel" {
		t.Fatal("followed config symlink")
	}
}

func TestPrepareRefusesUnscopedTokenAndInputs(t *testing.T) {
	for _, mutate := range []func(*Setup){
		func(o *Setup) { o.TokenPath = tokenFile(t, "zz-other") },
		func(o *Setup) { o.Path = "/usr/bin:" },
		func(o *Setup) { o.Agent = "../escape" }, func(o *Setup) { o.Repos = nil },
		func(o *Setup) { o.Repos = []string{"bad\nrepo"} }, func(o *Setup) { o.Binary = "relative" },
		func(o *Setup) { o.Email = "line\nbreak" },
	} {
		o := setupOptions(t)
		mutate(&o)
		if _, err := Prepare(o); err != ErrSetup {
			t.Fatal("unsafe setup accepted")
		}
		if _, err := os.Stat(filepath.Join(o.Home, ".local")); !os.IsNotExist(err) {
			t.Fatal("invalid inputs created setup")
		}
	}
}

func TestPreparedConfigParsesAndShimQuotesPaths(t *testing.T) {
	o := setupOptions(t)
	o.Binary = filepath.Join(o.Home, "with space", "hivemill")
	if err := os.MkdirAll(filepath.Dir(o.Binary), 0700); err != nil {
		t.Fatal(err)
	}
	// The fake binary reports only its argv; no credential lookup or network call.
	if err := os.WriteFile(o.Binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	env, err := Prepare(o)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "config", "--file", env["GIT_CONFIG_GLOBAL"], "--get", "credential.https://github.com.helper")
	cmd.Env = []string{"HOME=" + o.Home, "PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	b, err := cmd.Output()
	if err != nil || !strings.Contains(string(b), "worker-credential git-credential org/repo") {
		t.Fatal("generated git config did not parse")
	}
	shim := filepath.Join(filepath.Dir(env["GIT_CONFIG_GLOBAL"]), "bin", "gh")
	cmd = exec.Command(shim, "--help")
	cmd.Env = []string{"HOME=" + o.Home, "PATH=/usr/bin:/bin"}
	b, err = cmd.Output()
	want := "worker-credential\ngh-shim\n" + o.GH + "\n" + env["GH_CONFIG_DIR"] + "\n--help\n"
	if err != nil || string(b) != want {
		t.Fatalf("shim argv changed: %v", err)
	}
}
