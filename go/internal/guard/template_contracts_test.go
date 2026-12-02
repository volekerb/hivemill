package guard

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func templateContract(t *testing.T, role string) map[string]any {
	t.Helper()
	text, err := gtSettingsFromDir(filepath.Join(g2RepoRoot(t), "roles"), role, "/example/live", "/example/home", "/example/config")
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(text), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRetainedTemplateInventoryAndRendering(t *testing.T) {
	root := g2RepoRoot(t)
	want := []string{}
	for _, role := range retainedPluginRoles {
		want = append(want, "roles/settings/"+role+".json.in")
	}
	slices.Sort(want)
	files, err := filepath.Glob(filepath.Join(root, "roles/settings/*.json.in"))
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, f := range files {
		rel, err := filepath.Rel(root, f)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, filepath.ToSlash(rel))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("template inventory %v", got)
	}
	t.Run("tracked", func(t *testing.T) {
		if _, err := os.Stat(filepath.Join(root, ".git")); os.IsNotExist(err) {
			t.Skip("archive has no index")
		}
		cmd := exec.Command("git", "-C", root, "ls-files", "-z", "roles/settings")
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "GIT_") {
				cmd.Env = append(cmd.Env, kv)
			}
		}
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"); !slices.Equal(got, want) {
			t.Fatalf("tracked settings %v", got)
		}
	})
	for _, role := range retainedPluginRoles {
		raw := roleAsset(t, "roles/settings/"+role+".json.in")
		requirePluginText(t, raw, "@FACTORY_LIVE_HOME@")
		absentPluginText(t, raw, "/ho"+"me/")
		expected := strings.NewReplacer("@FACTORY_LIVE_HOME@", "/example/live", "@FACTORY_HOME_DIR@", "/example/home", "@FACTORY_USER_CONFIG@", "/example/config").Replace(raw)
		var want map[string]any
		if err := json.Unmarshal([]byte(expected), &want); err != nil {
			t.Fatal(err)
		}
		got := templateContract(t, role)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: rendering changed template values", role)
		}
		encoded, _ := json.Marshal(got)
		absentPluginText(t, string(encoded), "@FACTORY_")
		attribution, ok := got["attribution"].(map[string]any)
		if !ok || attribution["pr"] != "" {
			t.Errorf("%s: PR attribution changed", role)
		}
	}
	settings := rolePermissionSettings(t)
	for role, d := range settings {
		if !slices.Contains(d.Permissions.Deny, "Edit(//example/live/run/settings/**)") {
			t.Errorf("%s: settings directory unprotected", role)
		}
		if slices.Contains([]string{"boss", "director", "lead"}, role) {
			continue
		}
		for _, tail := range []string{"", "/**", "/live_home"} {
			if !slices.Contains(d.Permissions.Deny, "Edit(//example/config/factory"+tail+")") {
				t.Errorf("%s: config%s unprotected", role, tail)
			}
		}
	}
}

func TestRetainedTemplateHookContracts(t *testing.T) {
	for _, role := range retainedPluginRoles {
		d := templateContract(t, role)
		hooks := d["hooks"].(map[string]any)["PreToolUse"].([]any)
		hq := slices.Contains([]string{"boss", "director", "lead"}, role)
		bash, other := 0, 0
		for _, g := range hooks {
			group := g.(map[string]any)
			for _, v := range group["hooks"].([]any) {
				hook := v.(map[string]any)
				command, _ := hook["command"].(string)
				if group["matcher"] == "Bash" {
					if strings.Contains(command, "worker-guard") {
						bash++
					}
				} else {
					other++
				}
				if !strings.Contains(command, "worker-guard") {
					continue
				}
				prefix := "sh /example/live/roles/hooks/worker-guard "
				if !strings.HasPrefix(command, prefix) {
					t.Errorf("%s: hook path %s", role, command)
				}
				args := strings.Fields(strings.TrimPrefix(command, prefix))
				if hq {
					if !slices.Contains(args, "--hq") {
						t.Errorf("%s missing HQ flag", role)
					}
					for _, k := range []string{"timeout", "onFailure"} {
						if _, ok := hook[k]; ok {
							t.Errorf("%s: unexpected %s", role, k)
						}
					}
				} else {
					if !strings.HasPrefix(command, prefix+"--role "+role) {
						t.Errorf("%s: role not pinned", role)
					}
					if hook["timeout"] != float64(120) || hook["onFailure"] != "block" {
						t.Errorf("%s: timeout must block", role)
					}
				}
			}
		}
		wantOther := 1
		if hq {
			wantOther = 0
		} else if slices.Contains([]string{"coder", "qa", "reviewer", "judge", "pm", "staff-engineer", "researcher"}, role) {
			wantOther = 2
		}
		if bash != 1 || other != wantOther {
			t.Errorf("%s: hook counts %d/%d", role, bash, other)
		}
	}
	// Real shell shim plus a stamped native binary, rather than obsolete Python fallback.
	h := newDockerHook(t, "go")
	args := dockerGuardArgs(t)
	for _, role := range []string{"coder", "lead"} {
		for command, want := range map[string]int{"sudo ls": 2, "ls": 0} {
			code, stderr, impl := h.run(t, args[role], command)
			if code != want || impl != "go" {
				t.Errorf("%s %s: %d %s %s", role, command, code, impl, stderr)
			}
		}
	}
}

func TestRetainedTemplateGoToolPermissions(t *testing.T) {
	all := rolePermissionSettings(t)
	shapes := []string{"go test", "go vet", "go build", "go run", "go list", "go env", "go version", "gofmt -l", "gofmt -d"}
	pre := "GOTOOLCHAIN=local GOFLAGS=-mod=mod GOPROXY=off GOMODCACHE=~/.local/lib/factory/go/mod "
	for _, role := range []string{"qa", "reviewer", "coder"} {
		allow := all[role].Permissions.Allow
		for _, shape := range shapes {
			for _, prefix := range []string{"", pre} {
				rule := "Bash(" + prefix + "~/.local/go/bin/" + shape + ":*)"
				if !slices.Contains(allow, rule) {
					t.Errorf("%s missing %s", role, rule)
				}
			}
		}
		for _, rule := range allow {
			for _, bad := range []string{"go mod download", "go get", "go install", "go env -w", "go clean", "gofmt -w", "go fmt"} {
				if strings.Contains(rule, bad) {
					t.Errorf("%s: broad Go allow %s", role, rule)
				}
			}
		}
	}
	for _, role := range []string{"pm", "judge", "cleaner", "lead"} {
		for _, rule := range all[role].Permissions.Allow {
			if strings.Contains(rule, ".local/go") {
				t.Errorf("%s: unexpected Go allow", role)
			}
		}
	}
}

func TestNativeTemplateCopiesAndPinnedDenials(t *testing.T) {
	for _, name := range []string{"planner", "task-judge", "task"} {
		a := roleAsset(t, "go/internal/hm/assets/"+name+".json.in")
		b := roleAsset(t, "roles/hivemill/"+name+".json.in")
		if a != b {
			t.Errorf("embedded %s differs", name)
		}
	}
	count := 0
	for _, line := range strings.Split(roleAsset(t, "go/internal/hm/testdata/settings_deny_paths.txt"), "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		count++
		name, paths, ok := strings.Cut(line, ": ")
		if !ok || len(strings.Fields(paths)) == 0 {
			t.Fatalf("bad pin %q", line)
		}
		d := pluginJSON(t, name)
		rules := d["permissions"].(map[string]any)["deny"].([]any)
		for _, p := range strings.Fields(paths) {
			if !slices.Contains(rules, any("Edit("+p+")")) {
				t.Errorf("%s: missing %s", name, p)
			}
		}
		for _, r := range rules {
			s := r.(string)
			if s == "MultiEdit" || s == "Advisor" || strings.HasPrefix(s, "Write(") || strings.HasPrefix(s, "MultiEdit(") || strings.HasPrefix(s, "NotebookEdit(") {
				t.Errorf("%s: no-op denial %s", name, s)
			}
		}
	}
	if count == 0 {
		t.Fatal("no pinned denials")
	}
}
