package guard

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Run the live corpus through HookMain, including seeded exports and filesystem
// placeholders. Commands are analyzed only; none of the corpus commands execute.
func TestGuardCorpusMustBlock(t *testing.T) { runLiveCorpus(t, true) }
func TestGuardCorpusMustAllow(t *testing.T) { runLiveCorpus(t, false) }

func runLiveCorpus(t *testing.T, block bool) {
	raw, err := os.ReadFile("../../../ci/guard_corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Block []gtCorpusEntry `json:"must_block"`
		Allow []gtCorpusEntry `json:"must_allow"`
	}
	if err := json.Unmarshal(raw, &corpus); err != nil {
		t.Fatal(err)
	}
	entries, want := corpus.Allow, 0
	if block {
		entries, want = corpus.Block, 2
	}
	if len(entries) == 0 {
		t.Fatal("empty corpus partition")
	}
	base := g2RealTemp(t)
	pw := fxHome(t, fxSymlinkFactory)
	live := filepath.Join(pw, "factory")
	shared := filepath.Join(base, "shared")
	scratch := filepath.Join(base, "scratch")
	outside := filepath.Join(base, "outside")
	installHome := filepath.Join(base, "installed")
	install := filepath.Join(installHome, "systemd/install.sh")
	wt := filepath.Join(base, "worktrees/G-000-T-0000")
	g2Mkdirs(t, filepath.Join(shared, ".git"), filepath.Join(scratch, "r/.git"), filepath.Join(scratch, "out"), filepath.Join(scratch, "linked"), filepath.Join(scratch, "deep/a/b"), outside, filepath.Dir(install), wt)
	for link, target := range map[string]string{filepath.Join(scratch, "linked/l"): filepath.Join(scratch, "r"), filepath.Join(scratch, "esc"): outside} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(scratch, "deep/a/b/.git"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../../systemd/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(install, script, 0700); err != nil {
		t.Fatal(err)
	}
	taskRE := regexp.MustCompile(`(?i)t-\d+`)
	tokenRE := regexp.MustCompile(`@[A-Z_]+@`)
	homes := map[string]string{}
	checked := 0
	for i, e := range entries {
		modes := e.Modes
		if e.Role != "" {
			modes = []string{"worker"}
		} else if len(modes) == 0 {
			modes = []string{"worker"}
			if !block {
				modes = append(modes, "hq")
			}
		}
		for _, mode := range modes {
			t.Run(fmt.Sprintf("%04d/%s", i, mode), func(t *testing.T) {
				if mode != "worker" && mode != "hq" {
					t.Fatalf("unknown mode %q", mode)
				}
				task := strings.ToUpper(taskRE.FindString(e.Env["FACTORY_AGENT"]))
				keyBytes, _ := json.Marshal(struct {
					Config map[string]string
					Task   string
				}{e.Config, task})
				key := string(keyBytes)
				home := homes[key]
				if home == "" {
					home = filepath.Join(base, fmt.Sprintf("home-%d", len(homes)))
					g2Mkdirs(t, home)
					if len(e.Config) > 0 || task != "" {
						g2Mkdirs(t, filepath.Join(home, "db"), filepath.Join(home, "run"))
						// Only existence is consulted; the Go guard reads the JSON export, not SQLite.
						if err := os.WriteFile(filepath.Join(home, "db/factory.db"), nil, 0600); err != nil {
							t.Fatal(err)
						}
						cfg := map[string]string{"test_sandbox": "0", "public_text_repos": "", "frozen_repos": "", "scrub_terms_file": "", "factory_remote_url": ""}
						for k, v := range e.Config {
							cfg[k] = v
						}
						tasks := map[string]string{}
						if task != "" {
							tasks[task] = wt
						}
						doc := guardExport{Version: 1, GeneratedAt: time.Now().UTC().Format(time.RFC3339), Config: cfg, AgentGoals: map[string]string{}, Worktrees: tasks}
						data, err := json.Marshal(doc)
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(home, "run/guard-export.json"), data, 0600); err != nil {
							t.Fatal(err)
						}
					}
					homes[key] = home
				}
				env := map[string]string{"HOME": pw, "FACTORY_HOME": home, "LC_ALL": "C.UTF-8"}
				for k, v := range e.Env {
					env[k] = v
				}
				if strings.Contains(e.Cmd, "@SHARED@") {
					env["WORKER_GUARD_LIVE_HOME"] = shared
				}
				if strings.Contains(e.Cmd, "@INSTALL@") {
					env["WORKER_GUARD_LIVE_HOME"] = installHome
				}
				if strings.Contains(e.Cmd, "@SCRATCH@") {
					env["WORKER_GUARD_SCRATCH"] = scratch
				}
				cmd := strings.NewReplacer("@LIVE_HOME@", live, "@SHARED@", shared, "@INSTALL@", install, "@SCRATCH@", scratch).Replace(e.Cmd)
				if tokenRE.MatchString(cmd) {
					t.Fatalf("unhandled placeholder: %s", cmd)
				}
				var drop []string
				for _, kv := range os.Environ() {
					k, _, _ := strings.Cut(kv, "=")
					if k != "PATH" {
						drop = append(drop, k)
					}
				}
				args := []string{"--hq"}
				if mode == "worker" {
					role := e.Role
					if role == "" {
						role = "coder"
					}
					args = []string{"--role", role}
				}
				cwd := base
				if task != "" {
					cwd = wt
				}
				got := g2HookRaw(t, gtBashPayload(cmd), g2Opts{args: args, cwd: cwd, drop: drop, set: env, pw: pw})
				checked++
				if got.code != want {
					t.Errorf("%q: exit %d, want %d: %s", e.Cmd, got.code, want, got.stderr)
				}
			})
		}
	}
	t.Logf("checked %d entries in %d mode/role cases", len(entries), checked)
}
