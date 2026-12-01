// Package cipolicy checks CI cost and fork-safety rules without the legacy harness.
// This preserves the existing line-based policy; it is not a general YAML parser.
package cipolicy

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var keyRE = regexp.MustCompile(`^(\s*)(?:-\s+)?["']?([A-Za-z_][\w-]*)["']?:\s*(.*)$`)
var wordRE = regexp.MustCompile(`[A-Za-z_][\w-]*`)
var itemRE = regexp.MustCompile(`^\s*-\s+([A-Za-z_][\w-]*)\s*$`)
var commentRE = regexp.MustCompile(`\s+#.*$`)
var bracketRE = regexp.MustCompile(`\[\s*['"]([\w-]+)['"]\s*\]`)
var dotRE = regexp.MustCompile(`\s*\.\s*`)
var forkRE = regexp.MustCompile(`github\.event\.pull_request\.|github\.event\.issue\.|github\.head_ref`)
var pinRE = regexp.MustCompile(`^(?:[0-9a-f]{40}|v\d+(?:\.\d+){0,2})$`)
var secretRE = regexp.MustCompile(`\bsecrets\b`)
var secretMemberRE = regexp.MustCompile(`^\s*\.\s*(\w+)`)

type row struct {
	n, indent int
	raw       string
}

func rows(text string) []row {
	var out []row
	for i, s := range strings.Split(text, "\n") {
		if v := strings.TrimSpace(s); v != "" && !strings.HasPrefix(v, "#") {
			out = append(out, row{i + 1, len(s) - len(strings.TrimLeft(s, " \t\r")), s})
		}
	}
	return out
}
func block(r []row, i int) int {
	j := i + 1
	for j < len(r) && r[j].indent > r[i].indent {
		j++
	}
	return j
}
func key(s string) (string, string) {
	m := keyRE.FindStringSubmatch(s)
	if m == nil {
		return "", ""
	}
	return m[2], strings.TrimSpace(m[3])
}
func clean(s string) string { return strings.Trim(commentRE.ReplaceAllString(s, ""), "'\"") }
func triggers(r []row) (map[string]int, map[string][]string) {
	found := map[string]int{}
	kids := map[string][]string{}
	for i, v := range r {
		k, value := key(v.raw)
		if v.indent != 0 || k != "on" {
			continue
		}
		if value != "" {
			for _, t := range wordRE.FindAllString(value, -1) {
				found[t] = v.n
			}
			return found, kids
		}
		end := block(r, i)
		base := 0
		if i+1 < end {
			base = r[i+1].indent
		}
		cur := ""
		for j := i + 1; j < end; j++ {
			w := r[j]
			k, _ := key(w.raw)
			item := itemRE.FindStringSubmatch(w.raw)
			if w.indent == base && item != nil {
				found[item[1]] = w.n
			} else if w.indent == base && k != "" {
				cur = k
				found[cur] = w.n
				kids[cur] = nil
			} else if cur != "" && k != "" {
				kids[cur] = append(kids[cur], k)
			}
		}
	}
	return found, kids
}
func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}
func writeOK(found map[string]int, kids map[string][]string) bool {
	for t := range found {
		if t == "workflow_dispatch" {
			continue
		}
		if t == "push" && contains(kids[t], "tags") && !contains(kids[t], "branches") {
			continue
		}
		return false
	}
	return true
}
func forkText(s string) bool {
	i := strings.Index(s, "${{")
	if i < 0 {
		return false
	}
	s = bracketRE.ReplaceAllString(s[i+3:], ".$1")
	return forkRE.MatchString(dotRE.ReplaceAllString(s, "."))
}
func usesProblem(ref string) string {
	ref = clean(ref)
	if strings.HasPrefix(ref, "./") {
		return ""
	}
	i := strings.LastIndex(ref, "@")
	if strings.Contains(ref, "://") || i < 0 {
		return fmt.Sprintf("'%s' must be OWNER/REPO[/path]@<tag or sha>", ref)
	}
	owner := strings.SplitN(ref[:i], "/", 2)[0]
	if !contains([]string{"actions", "github", "volekerb"}, owner) {
		return fmt.Sprintf("'%s': owner '%s' is not allowed (actions, github, volekerb)", ref, owner)
	}
	if !pinRE.MatchString(ref[i+1:]) {
		return fmt.Sprintf("'%s' is not pinned (use a version tag like v4 or a full commit sha, not '%s')", ref, ref[i+1:])
	}
	return ""
}

// Workflow returns file:line diagnostics for one workflow.
func Workflow(path, text string) []string {
	out := []string{}
	r := rows(text)
	found, kids := triggers(r)
	write := writeOK(found, kids)
	add := func(n int, s string) { out = append(out, fmt.Sprintf("%s:%d: %s", path, n, s)) }
	for _, t := range []string{"pull_request_target", "schedule", "workflow_run"} {
		if n, ok := found[t]; ok {
			why := "runs with a write token / secrets on fork code"
			if t == "schedule" {
				why = "burns minutes unattended"
			}
			add(n, fmt.Sprintf("trigger '%s' not allowed (%s)", t, why))
		}
	}
	top := false
	for i, v := range r {
		k, value := key(v.raw)
		if k == "runs-on" {
			s := clean(value)
			if !contains([]string{"ubuntu-latest", "ubuntu-24.04", "ubuntu-22.04"}, s) {
				add(v.n, fmt.Sprintf("runs-on '%s' is not a free standard runner (ubuntu-22.04, ubuntu-24.04, ubuntu-latest)", s))
			}
		}
		if k == "permissions" {
			if v.indent == 0 {
				top = true
			}
			type entry struct {
				n           int
				name, level string
			}
			var entries []entry
			if value != "" {
				entries = append(entries, entry{v.n, "", value})
			}
			for j := i + 1; j < block(r, i); j++ {
				name, level := key(r[j].raw)
				if name != "" {
					entries = append(entries, entry{r[j].n, name, level})
				}
			}
			for _, e := range entries {
				if !strings.Contains(e.level, "write") {
					continue
				}
				if v.indent > 0 && e.name == "contents" && e.level == "write" && write {
					continue
				}
				add(e.n, fmt.Sprintf("permissions grant '%s' (read-only only; contents: write needs a push-tags or workflow_dispatch workflow)", e.level))
			}
		}
		if k == "run" {
			var body []row
			if value != "" && !strings.ContainsAny(value[:1], "|>") {
				body = append(body, v)
			}
			indent := v.indent
			if strings.HasPrefix(strings.TrimSpace(v.raw), "-") {
				indent += 2
			}
			for j := i + 1; j < len(r) && r[j].indent > indent; j++ {
				body = append(body, r[j])
			}
			for _, b := range body {
				if forkText(b.raw) {
					add(b.n, "fork-controlled expression inside run: (move it to env:)")
				}
			}
		}
		for _, loc := range secretRE.FindAllStringIndex(v.raw, -1) {
			tail := v.raw[loc[1]:]
			if strings.HasPrefix(strings.TrimSpace(tail), ":") {
				continue
			}
			m := secretMemberRE.FindStringSubmatch(tail)
			if m == nil || m[1] != "GITHUB_TOKEN" {
				add(v.n, "secret reference not allowed (only secrets.GITHUB_TOKEN or github.token)")
			}
		}
		if k == "uses" {
			if why := usesProblem(value); why != "" {
				add(v.n, "uses "+why)
			}
		}
		if k == "secrets" && clean(value) == "inherit" {
			add(v.n, "'secrets: inherit' not allowed")
		}
	}
	if !top {
		add(1, "no top-level permissions: block (add 'permissions: {contents: read}')")
	}
	return out
}

// Dependabot retains the weekly, Actions-only update policy.
func Dependabot(path, text string) []string {
	out := []string{}
	seen := 0
	for _, r := range rows(text) {
		k, v := key(r.raw)
		msg := ""
		if k == "package-ecosystem" {
			seen++
			if strings.Trim(v, "'\"") != "github-actions" {
				msg = "only the github-actions ecosystem is allowed"
			}
		}
		if k == "interval" && strings.Trim(v, "'\"") != "weekly" {
			msg = "interval must be weekly"
		}
		if msg != "" {
			out = append(out, fmt.Sprintf("%s:%d: %s", path, r.n, msg))
		}
	}
	if seen == 0 {
		out = append(out, path+":1: no package-ecosystem entry")
	}
	return out
}

// Check scans both repository workflows and an optional public overlay.
// Missing primary workflows or Dependabot configuration is an error.
func Check(root string) ([]string, error) {
	var out []string
	for i, dir := range []string{".github/workflows", "ci/public-overlay/.github/workflows"} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			if i == 1 && os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		count := 0
		for _, e := range entries {
			ext := filepath.Ext(e.Name())
			if ext != ".yml" && ext != ".yaml" {
				continue
			}
			count++
			rel := filepath.ToSlash(filepath.Join(dir, e.Name()))
			b, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil {
				return nil, err
			}
			out = append(out, Workflow(rel, string(b))...)
		}
		if i == 0 && count == 0 {
			return nil, fmt.Errorf("no workflows in %s", dir)
		}
	}
	dep := "ci/public-overlay/.github/dependabot.yml"
	_, err := os.Stat(filepath.Join(root, dep))
	if os.IsNotExist(err) {
		dep = ".github/dependabot.yml"
	} else if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(root, dep))
	if err != nil {
		return nil, err
	}
	out = append(out, Dependabot(dep, string(b))...)
	sort.Strings(out)
	return out, nil
}
