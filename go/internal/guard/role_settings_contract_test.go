package guard

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type rolePermissionContract struct {
	Env         map[string]string
	Permissions struct{ Allow, Deny, Ask []string }
	AutoMode    struct{ Environment, Allow []string }
}

func rolePermissionSettings(t *testing.T) map[string]rolePermissionContract {
	t.Helper()
	root := filepath.Join(g2RepoRoot(t), "roles")
	files, err := filepath.Glob(filepath.Join(root, "settings/*.json.in"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 12 {
		t.Fatal("expected at least twelve settings templates")
	}
	out := map[string]rolePermissionContract{}
	for _, p := range files {
		role := strings.TrimSuffix(filepath.Base(p), ".json.in")
		text, err := gtSettingsFromDir(root, role, "/example/live", "/example/home", "/example/config")
		if err != nil {
			t.Fatal(err)
		}
		var d rolePermissionContract
		if err := json.Unmarshal([]byte(text), &d); err != nil {
			t.Fatal(err)
		}
		out[role] = d
	}
	return out
}
func invalidPermissionNames(allow, deny []string) []string {
	bad := []string{}
	rule := regexp.MustCompile(`^[A-Z][A-Za-z]*(\(|$)`)
	for _, rules := range [][]string{allow, deny} {
		for _, r := range rules {
			if !strings.HasPrefix(r, "mcp__") && !rule.MatchString(r) {
				bad = append(bad, r)
			}
		}
	}
	return bad
}
func TestRoleSettingsPermissionNames(t *testing.T) {
	if got := invalidPermissionNames([]string{"read"}, []string{"advisor", "bash(ls)"}); !slices.Equal(got, []string{"read", "advisor", "bash(ls)"}) {
		t.Fatal(got)
	}
	if got := invalidPermissionNames([]string{"Read", "mcp__x__y"}, []string{"Advisor", "Bash(sudo:*)"}); len(got) != 0 {
		t.Fatal(got)
	}
	for role, d := range rolePermissionSettings(t) {
		if got := invalidPermissionNames(d.Permissions.Allow, d.Permissions.Deny); len(got) != 0 {
			t.Errorf("%s: %v", role, got)
		}
	}
}
func TestRoleSettingsRequiredPermissions(t *testing.T) {
	all := rolePermissionSettings(t)
	for role, want := range map[string][]string{
		"director": {"Bash(hivemill run T-*)", "Bash(hivemill task retry *)", "Bash(hivemill run stop *)"},
		"judge":    {"Bash(git merge-base --is-ancestor origin/main *)", "Bash(git fetch origin)"},
		"cleaner":  {"Bash(hivemill clean)", "Bash(hivemill clean --dry-run)", "Bash(git worktree list)", "Bash(df -h *)", "Bash(du -sh *)"},
	} {
		d, ok := all[role]
		if !ok {
			t.Fatalf("missing role %s", role)
		}
		for _, rule := range want {
			if !slices.Contains(d.Permissions.Allow, rule) {
				t.Errorf("%s: missing %s", role, rule)
			}
		}
		if len(d.AutoMode.Environment) == 0 || d.AutoMode.Environment[0] != "$defaults" || len(d.AutoMode.Allow) < 2 || d.AutoMode.Allow[0] != "$defaults" {
			t.Errorf("%s: auto mode defaults lost", role)
		}
	}
	// Owner-approved migration: unsupported operations must stay absent, rather
	// than requiring permissions for commands removed with the Python CLI.
	for role, obsolete := range map[string][]string{
		"director": {"spawn cleaner", "spawn cleaner *", "project update * --gh *", "config nudge_cooldown_s *", "judge * --record-merged *", "relaunch *"},
		"judge":    {"judge * --merge *", "judge * --reject *"},
		"cleaner":  {"clean --remote-branch factory/*"},
	} {
		for _, command := range obsolete {
			for _, cli := range []string{"factory", "hivemill"} {
				rule := "Bash(" + cli + " " + command + ")"
				if slices.Contains(all[role].Permissions.Allow, rule) {
					t.Errorf("%s: obsolete permission %s", role, rule)
				}
			}
		}
	}
	for _, flag := range []string{"--gate*", "-gate*", "--rep*", "--path*"} {
		if !slices.Contains(all["director"].Permissions.Ask, "Bash(hivemill project * "+flag+")") {
			t.Errorf("missing host-steering ask %s", flag)
		}
	}
}
func TestRoleSettingsOwnerCaps(t *testing.T) {
	// Historical OWNER_CAP_KEYS copied before retiring the old CLI test import.
	// These remain prohibited in retained role assets; this is not the native config inventory.
	keys := []string{"max_live_agents", "max_total_claude", "min_mem_available_mb", "max_five_hour_pct", "max_seven_day_pct", "gate_max_load_ratio", "tmp_max_pct", "max_live_leads", "reserved_worker_slots", "lead_parking", "max_live_judges"}
	for role, d := range rolePermissionSettings(t) {
		for _, rule := range d.Permissions.Allow {
			if strings.HasPrefix(rule, "Bash(rm") || (rule == "Bash(factory config *)" || rule == "Bash(hivemill config *)") {
				t.Errorf("%s: broad allow %s", role, rule)
			}
			for _, key := range keys {
				if strings.Contains(rule, "factory config "+key) || strings.Contains(rule, "hivemill config "+key) {
					t.Errorf("%s: owner cap allow %s", role, rule)
				}
			}
		}
	}
}
func TestRoleSettingsPushBoundaries(t *testing.T) {
	all := rolePermissionSettings(t)
	coder, ok := all["coder"]
	if !ok {
		t.Fatal("missing coder")
	}
	pushes := []string{}
	readonly := regexp.MustCompile(`Bash\(gh pr (view|diff|checks):`)
	for _, r := range coder.Permissions.Allow {
		if strings.HasPrefix(r, "Bash(git push") {
			pushes = append(pushes, r)
		}
		if strings.Contains(r, "git -C") || strings.HasPrefix(r, "Bash(gh pr") && !readonly.MatchString(r) {
			t.Errorf("unsafe coder allow %s", r)
		}
	}
	if !slices.Equal(pushes, []string{"Bash(git push origin HEAD:factory/*)"}) {
		t.Errorf("push allows %v", pushes)
	}
	for _, want := range []string{"Bash(git push origin main:*)", "Bash(git push origin HEAD:main:*)", "Bash(git push --force:*)", "Bash(git push -f:*)", "Bash(git push origin HEAD:factory/* *)"} {
		count := 0
		for _, r := range coder.Permissions.Deny {
			if r == want {
				count++
			}
		}
		if count != 1 {
			t.Errorf("deny %s occurs %d times", want, count)
		}
	}
	if slices.Contains(coder.Permissions.Allow, "Bash(git push origin HEAD:factory/* *)") {
		t.Error("extra refspec allowed")
	}
	mutation := regexp.MustCompile(`git push|gh pr (create|ready)`)
	for _, role := range []string{"pm", "qa", "reviewer", "judge", "director", "lead"} {
		d, ok := all[role]
		if !ok {
			t.Fatalf("missing role %s", role)
		}
		for _, r := range d.Permissions.Allow {
			if mutation.MatchString(r) {
				t.Errorf("%s: mutation allow %s", role, r)
			}
		}
	}
}

func TestRoleSettingsPRWrapperBoundary(t *testing.T) {
	p := rolePermissionSettings(t)["coder"].Permissions
	for _, rule := range []string{"Bash(hivemill pr create *)", "Bash(hivemill pr ready)"} {
		if !slices.Contains(p.Allow, rule) {
			t.Errorf("missing wrapper permission %q", rule)
		}
	}
	for _, rule := range []string{"Bash(gh pr create*)", "Bash(gh pr ready*)"} {
		if !slices.Contains(p.Deny, rule) || slices.Contains(p.Allow, rule) {
			t.Errorf("raw PR mutation not denied: %q", rule)
		}
	}
}
