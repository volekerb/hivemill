package guard

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const setupSkillPath = "plugins/hivemill/skills/setup/SKILL.md"
const iosSkillPath = "plugins/hivemill/skills/ios-testflight-release/SKILL.md"
const iosReleasePath = "plugins/hivemill/scripts/ios-release"

func pluginJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(roleAsset(t, path)), &v); err != nil {
		t.Fatal(err)
	}
	return v
}
func requirePluginText(t *testing.T, text string, phrases ...string) {
	t.Helper()
	for _, p := range phrases {
		if !strings.Contains(text, p) {
			t.Errorf("missing %q", p)
		}
	}
}
func absentPluginText(t *testing.T, text string, phrases ...string) {
	t.Helper()
	for _, p := range phrases {
		if strings.Contains(text, p) {
			t.Errorf("unexpected %q", p)
		}
	}
}
func pluginLines(text, prefix string) []string {
	out := []string{}
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			out = append(out, line)
		}
	}
	return out
}
func TestHivemillPluginManifests(t *testing.T) {
	marketplace := pluginJSON(t, ".claude-plugin/marketplace.json")
	plugin := pluginJSON(t, "plugins/hivemill/.claude-plugin/plugin.json")
	entries, ok := marketplace["plugins"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatal("marketplace needs exactly one plugin")
	}
	entry, ok := entries[0].(map[string]any)
	if !ok {
		t.Fatal("invalid marketplace entry")
	}
	if marketplace["name"] != "hivemill" || entry["name"] != "hivemill" || entry["source"] != "./plugins/hivemill" || plugin["name"] != entry["name"] {
		t.Fatal("manifest identity/source mismatch")
	}
	for _, pair := range []struct {
		m   map[string]any
		key string
	}{{marketplace, "owner"}, {plugin, "author"}} {
		author, ok := pair.m[pair.key].(map[string]any)
		if !ok || author["name"] == nil || author["name"] == "" {
			t.Error("missing author/owner name")
		}
	}
	if desc, ok := plugin["description"].(string); !ok || desc == "" {
		t.Error("missing description")
	}
	for _, m := range []map[string]any{entry, plugin} {
		if _, ok := m["version"]; ok {
			t.Error("plugins track commits, not versions")
		}
	}
	for _, key := range []string{"hooks", "mcpServers"} {
		if _, ok := plugin[key]; ok {
			t.Errorf("unexpected %s", key)
		}
	}
	root := g2RepoRoot(t)
	if st, err := os.Stat(filepath.Join(root, "plugins/hivemill/scripts/install")); err != nil || !st.Mode().IsRegular() {
		t.Fatal("installer missing", err)
	}
	for _, p := range []string{"plugins/hivemill/hooks", "plugins/hivemill/.mcp.json", "plugins/hivemill/.claude-plugin/hooks.json", ".claude/skills"} {
		if _, err := os.Stat(filepath.Join(root, p)); !os.IsNotExist(err) {
			t.Errorf("unexpected path or inspection error %s: %v", p, err)
		}
	}
	for _, p := range []string{setupSkillPath, "plugins/hivemill/.claude-plugin/plugin.json", ".claude-plugin/marketplace.json"} {
		absentPluginText(t, roleAsset(t, p), "ghp_", "github_pat_", "sk-ant-")
	}
}

func TestHivemillPluginSetupSkill(t *testing.T) {
	text := roleAsset(t, setupSkillPath)
	if findings := lintSkillAsset(setupSkillPath, text); len(findings) != 0 {
		t.Fatal(findings)
	}
	for _, rule := range []string{"Never ask for, accept or repeat a token, password or API key in this chat.", "If the user pastes one, do not use it. Tell them to revoke it and create a new one in their own terminal.", "Do not run the setup steps yourself. The installer does them; if it fails, stop and report."} {
		if strings.Count(text, rule) != 1 {
			t.Errorf("required rule must occur once: %s", rule)
		}
	}
	forbidden := []string{"git clone", "factory init", "factory up", "systemctl", "curl", "--with-token", "GH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}
	absentPluginText(t, text, forbidden...)
	hits := []string{}
	for _, p := range forbidden {
		if strings.Contains(text+"\ncurl https://x\n", p) {
			hits = append(hits, p)
		}
	}
	if !slices.Equal(hits, []string{"curl"}) {
		t.Fatal("forbidden detector", hits)
	}
	flags := regexp.MustCompile(`(?:^|[^\w-])(--[a-z][a-z-]+)`).FindAllStringSubmatch(text, -1)
	installer := roleAsset(t, "go/internal/install/args.go")
	yes := false
	for _, m := range flags {
		requirePluginText(t, installer, "\""+m[1]+"\"")
		yes = yes || m[1] == "--yes"
	}
	if !yes {
		t.Error("missing --yes flag")
	}
	if len(strings.Split(strings.TrimSuffix(text, "\n"), "\n")) > 90 {
		t.Error("setup skill exceeds 90 lines")
	}
	if !slices.Equal(pluginLines(text, "allowed-tools:"), []string{"allowed-tools: Bash(${CLAUDE_PLUGIN_ROOT}/scripts/install *)"}) {
		t.Error("unexpected setup allowed tools")
	}
	requirePluginText(t, text, "separate terminal", "never through `!`", "`herdr` or `gh` `missing`", "the installer installs them", "not in the `--check` report")
	absentPluginText(t, text, "default yes", "the apt line the report printed")
	scout := []string{}
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "scout, the skills triage helper") {
			scout = append(scout, line)
		}
	}
	if len(scout) != 1 {
		t.Fatal("expected one scout default line")
	}
	requirePluginText(t, scout[0], "default off", "pass `--no-scout` unless")
}

func TestHivemillPluginIOSSkill(t *testing.T) {
	text := roleAsset(t, iosSkillPath)
	readme := roleAsset(t, iosReleasePath+"/README.md")
	if findings := lintSkillAsset(iosSkillPath, text); len(findings) != 0 {
		t.Fatal(findings)
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for _, rule := range []string{"Never ask for, accept or repeat an App Store Connect key, key id or issuer id in this chat.", "Never read, print or cat a credential file or a .p8 key.", "Always run --dry-run first and show its result before a real upload.", "Run a real upload only when the user asked for one in this conversation.", "Do not run xcodebuild or call the App Store Connect API yourself. release.sh does them; if it fails, stop and report the exit code.", "Report the final JSON summary line and the exit code; do not paste the full log."} {
		n := 0
		for _, line := range lines {
			if line == "- "+rule {
				n++
			}
		}
		if n != 1 {
			t.Errorf("required rule must occur once: %s", rule)
		}
	}
	if !slices.Equal(pluginLines(text, "allowed-tools:"), []string{"allowed-tools: Bash(bash ${CLAUDE_PLUGIN_ROOT}/scripts/ios-release/release.sh *)"}) {
		t.Error("unexpected release tools")
	}
	if len(lines) > 80 {
		t.Error("release skill exceeds 80 lines")
	}
	absentPluginText(t, text, "disable-model-invocation")
	requirePluginText(t, strings.ToLower(text), "beta app review")
	for _, s := range []string{text, readme} {
		absentPluginText(t, s, "ghp_", "github_pat_", "sk-ant-", "-----BEGIN")
	}
	codes := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\| (\d) \|`).FindAllStringSubmatch(readme, -1) {
		codes[m[1]] = true
	}
	for i := 0; i < 10; i++ {
		if !codes[strconv.Itoa(i)] {
			t.Errorf("missing exit code %d", i)
		}
	}
	requirePluginText(t, readme, "xcodeAccount", "apiKey", "Admin", "App Manager", "Cloud signing permission error", "/usr/bin:/bin:/usr/sbin:/sbin", "rsync", "forbiddenWorktrees", "heavySlotCommand", "{build}", "submitExternal", "hasAccessToAllBuilds", "beta app review", "An App Manager key cannot cloud-sign", "Settings > Accounts", "chmod 600", "security add-generic-password", "MISSING_EXPORT_COMPLIANCE", "--resume-build")
	absentPluginText(t, readme, "\"heavySlot\"")
	for key := range pluginJSON(t, iosReleasePath+"/ios-release.example.json") {
		requirePluginText(t, readme, key)
	}
	bash := pluginTestTool(t, "bash")
	out := runPluginTestCommand(t, time.Minute, bash, filepath.Join(g2RepoRoot(t), iosReleasePath, "release.sh"), "--help")
	flags := regexp.MustCompile(`--[a-z][a-z-]*`).FindAllString(out, -1)
	if !slices.Contains(flags, "--signing") || !slices.Contains(flags, "--dry-run") {
		t.Fatal("release help lacks required flags")
	}
	requirePluginText(t, readme, flags...)
}

func pluginTestTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is required in CI: %v", name, err)
		}
		t.Skipf("%s unavailable", name)
	}
	return p
}
func runPluginTestCommand(t *testing.T, limit time.Duration, exe string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = g2RepoRoot(t)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		if len(out) > 3000 {
			out = out[len(out)-3000:]
		}
		t.Fatalf("plugin test command failed: %v\n%s", err, out)
	}
	return string(out)
}
func TestHivemillPluginIOSNode(t *testing.T) {
	node := pluginTestTool(t, "node")
	version := strings.TrimSpace(runPluginTestCommand(t, 30*time.Second, node, "-p", "process.versions.node.split('.')[0]"))
	major, err := strconv.Atoi(version)
	if err != nil || major < 20 {
		if os.Getenv("CI") != "" {
			t.Fatalf("Node >=20 required, found %q", version)
		}
		t.Skip("Node >=20 required")
	}
	files, err := filepath.Glob(filepath.Join(g2RepoRoot(t), iosReleasePath, "test/*.test.mjs"))
	if err != nil || len(files) == 0 {
		t.Fatal("missing Node tests", err)
	}
	out := runPluginTestCommand(t, 5*time.Minute, node, append([]string{"--test", "--test-reporter=tap"}, files...)...)
	requirePluginText(t, out, "# fail 0")
}
