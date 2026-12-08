package guard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestScoutEvaluatorRoleAssets(t *testing.T) {
	roles := filepath.Join(g2RepoRoot(t), "roles")
	common, err := os.ReadFile(filepath.Join(roles, "_common.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"scout", "evaluator"} {
		prompt, err := os.ReadFile(filepath.Join(roles, role+".md"))
		if err != nil {
			t.Fatal(err)
		}
		if len(prompt)+len(common) > 12000 || !strings.Contains(string(common), "| "+role+" |") {
			t.Fatal("prompt budget or role table", role)
		}
		text, err := gtSettingsFromDir(roles, role, gtLiveHome, "/zz", "/zz/.config")
		if err != nil {
			t.Fatal(err)
		}
		var s struct {
			Permissions struct{ Allow, Deny []string }
			Env         map[string]string
			Hooks       struct {
				PreToolUse []struct{ Hooks []struct{ Command string } }
			}
		}
		if err := json.Unmarshal([]byte(text), &s); err != nil {
			t.Fatal(err)
		}
		deny := []string{"Bash(gh pr merge:*)", "Bash(sqlite3:*)", "Bash(herdr server stop:*)", "Bash(herdr agent start:*)", "Bash(git push origin main:*)", "Bash(git push --force:*)", "Bash(git push -f:*)", "Bash(rm -rf ~/factory:*)"}
		for _, path := range []string{"factory.db*", "exports/**", "state/**", "bin/**", "roles/**"} {
			deny = append(deny, "Edit(/"+gtLiveHome+"/"+path+")")
		}
		if role == "scout" {
			deny = append(deny, "Edit", "Write", "NotebookEdit", "WebFetch", "WebSearch", "Bash(gh pr:*)", "Bash(gh issue:*)", "Bash(curl:*)", "Bash(wget:*)", "Bash(git commit:*)", "Bash(git push:*)", "Bash(git merge:*)")
			for _, a := range []string{"Bash(gh api:*)", "Bash(hivemill:*)"} {
				if !slices.Contains(s.Permissions.Allow, a) {
					t.Error("missing allow", role, a)
				}
			}
		} else {
			deny = append(deny, "WebFetch", "WebSearch", "Bash(curl:*)", "Bash(wget:*)", "Bash(gh:*)", "Bash(pip:*)", "Bash(npm:*)", "Bash(npx:*)", "Bash(ssh:*)", "Bash(scp:*)", "Bash(git push:*)", "Bash(herdr:*)", "Edit(/"+gtLiveHome+"/**)", "Edit(//zz/.claude/**)")
			for _, tool := range []string{"Edit", "Write"} {
				if slices.Contains(s.Permissions.Deny, tool) {
					t.Error("sandbox blanket deny", tool)
				}
			}
		}
		for _, d := range deny {
			if !slices.Contains(s.Permissions.Deny, d) {
				t.Error("missing deny", role, d)
			}
		}
		if s.Env["FACTORY_ROLE"] != role || !strings.HasPrefix(s.Env["HERDR_SOCKET_PATH"], "/proc/nonexistent/") {
			t.Fatal("role/socket", role)
		}
		if len(s.Hooks.PreToolUse) == 0 || len(s.Hooks.PreToolUse[0].Hooks) == 0 {
			t.Fatal("missing hook", role)
		}
		if !regexp.MustCompile(`^sh \S+/roles/hooks/worker-guard --role ` + role + `$`).MatchString(s.Hooks.PreToolUse[0].Hooks[0].Command) {
			t.Fatal("hook binding", role)
		}
	}
}

func TestScoutEvaluatorHookContracts(t *testing.T) {
	pw := t.TempDir()
	live := filepath.Join(pw, "factory")
	tmp := t.TempDir()
	check := func(role, home, cmd string, want int) {
		t.Helper()
		set := map[string]string{"HOME": pw}
		if home != "" {
			set["FACTORY_HOME"] = home
		}
		got := g2HookJSON(t, map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": cmd}}, g2Opts{args: []string{"--role", role}, pw: pw, drop: []string{"FACTORY_HOME", "FACTORY_ROLE", "FACTORY_AGENT"}, set: set})
		if got.code != want {
			t.Errorf("%s home=%q %q: rc%d want%d: %s", role, home, cmd, got.code, want, got.stderr)
		}
	}
	for _, role := range []string{"scout", "evaluator"} {
		for _, cmd := range []string{"herdr pane list", "env HOME=x herdr server stop", "claude -p hi", "/usr/bin/claude"} {
			check(role, tmp, cmd, 2)
		}
	}
	for _, cmd := range []string{"factory scout fetch", "factory scout pending", "factory done x", "factory whoami"} {
		check("scout", tmp, cmd, 0)
	}
	check("scout", tmp, "factory spawn coder", 2)
	check("scout", tmp, "export FACTORY_HOME="+tmp+"; echo hi", 0)
	for _, cmd := range []string{"factory done 'did it'", "factory task show T-0001", "factory whoami", "factory inbox", "factory msg lead hi there"} {
		check("evaluator", tmp, cmd, 0)
	}
	check("evaluator", live, "FACTORY_HOME="+tmp+" factory done x", 0)
	for _, cmd := range []string{"factory scout pending", "factory goal show G-001", "factory task update T-0001 --status done"} {
		check("evaluator", tmp, cmd, 2)
	}
	for _, home := range []string{live, ""} {
		check("evaluator", home, "factory done x", 2)
	}
	check("evaluator", tmp, "FACTORY_HOME="+live+" factory done x", 2)
	replace := strings.NewReplacer("@LIVE@", live, "@TMP@", tmp)
	for _, cmd := range []string{
		"export FACTORY_HOME=@LIVE@; factory done x", "declare -x FACTORY_HOME=@LIVE@; factory msg director hi",
		"FACTORY_HOME=@LIVE@; export FACTORY_HOME; factory inbox", "FACTORY_HOME=@LIVE@; factory inbox",
		"unset FACTORY_HOME; factory msg director hi", "env -u FACTORY_HOME factory inbox", "env FACTORY_HOME=@LIVE@ factory inbox",
		"readonly FACTORY_HOME=@LIVE@; factory inbox", "FACTORY_HOME=@LIVE@ factory inbox", "FACTORY_HOME=@LIVE@/worktrees/x factory inbox",
		"eval 'export FACTORY_HOME=@LIVE@'; factory inbox", "bash -c 'export FACTORY_HOME=@LIVE@'; factory inbox",
		"read FACTORY_HOME <<< @LIVE@; factory inbox", "printf -v FACTORY_HOME %s @LIVE@; factory inbox",
		"for FACTORY_HOME in @LIVE@; do factory done x; done", "mapfile -t FACTORY_HOME <<< @LIVE@; factory inbox",
		"getopts a FACTORY_HOME -a; factory inbox", "export {FACTORY_HOME,Y}=@LIVE@; factory inbox",
		"FACTORY_HOME=@TMP@ factory inbox; export FACTORY_HOME=@LIVE@", "FACTORY_HOME=@TMP@ factory inbox && FACTORY_HOME=@LIVE@ factory inbox",
		"echo FACTORY_HOME; factory inbox", "FACTORY_HOME=$FACTORY_HOME factory inbox",
	} {
		check("evaluator", tmp, replace.Replace(cmd), 2)
	}
	for _, cmd := range []string{"FACTORY_HOME=@TMP@ factory inbox", "FACTORY_HOME=@TMP@ factory done 'did it'", "factory done x"} {
		check("evaluator", tmp, replace.Replace(cmd), 0)
	}
}
