package hm

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const skillHeaderLimit = 16 << 10

func plainSkillName(name string) bool {
	return strings.TrimSpace(name) != "" && name != "." && !strings.Contains(name, "..") && !strings.ContainsAny(name, "/\\\x00")
}

// installedSkillDescription follows the installed link, including a linked SKILL.md, but never opens a file
// outside the two skill roots. OpenRoot also confines a path if a link changes after resolution.
func installedSkillDescription(user, name string) string {
	if !plainSkillName(name) {
		return ""
	}
	user, err := filepath.EvalSymlinks(user)
	if err != nil {
		return ""
	}
	roots := []string{filepath.Join(user, ".claude", "skills"), filepath.Join(user, ".local", "share", "hivemill", "skills")}
	real, err := filepath.EvalSymlinks(filepath.Join(roots[0], name, "SKILL.md"))
	if err != nil {
		return ""
	}
	for _, dir := range roots {
		rel, err := filepath.Rel(dir, real)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return ""
		}
		defer root.Close()
		info, err := root.Stat(rel)
		if err != nil || !info.Mode().IsRegular() {
			return ""
		}
		f, err := root.Open(rel)
		if err != nil {
			return ""
		}
		defer f.Close()
		return skillDescription(f)
	}
	return ""
}

// skillDescription reads only a bounded front-matter prefix. It accepts plain/quoted scalars and folded/literal
// multiline descriptions, never interprets Markdown or YAML objects, and requires a closing delimiter.
func skillDescription(r io.Reader) string {
	scan := bufio.NewScanner(io.LimitReader(r, skillHeaderLimit))
	scan.Buffer(make([]byte, 1024), skillHeaderLimit)
	if !scan.Scan() || strings.TrimSpace(strings.TrimPrefix(scan.Text(), "\ufeff")) != "---" {
		return ""
	}
	var parts []string
	found, collecting, closed := false, false, false
	for scan.Scan() {
		line := scan.Text()
		trim := strings.TrimSpace(line)
		if trim == "---" || trim == "..." {
			closed = true
			break
		}
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if collecting && len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			parts = append(parts, trim)
			continue
		}
		collecting = false
		value, ok := strings.CutPrefix(line, "description:")
		if !ok {
			continue
		}
		if found {
			return ""
		}
		found, collecting = true, true
		value = strings.TrimSpace(value)
		if value == "" || ((value[0] == '>' || value[0] == '|') && strings.Trim(value, ">|+-0123456789 ") == "") {
			continue
		}
		parts = append(parts, value)
	}
	if !closed || scan.Err() != nil {
		return ""
	}
	text := strings.Join(parts, " ")
	if strings.HasPrefix(text, `"`) {
		var err error
		text, err = strconv.Unquote(text)
		if err != nil {
			return ""
		}
	} else if strings.HasPrefix(text, "'") {
		if len(text) < 2 || !strings.HasSuffix(text, "'") {
			return ""
		}
		text = strings.ReplaceAll(text[1:len(text)-1], "''", "'")
	} else {
		text, _, _ = strings.Cut(text, " #")
		if strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{") || strings.HasPrefix(text, "&") || strings.HasPrefix(text, "*") || strings.HasPrefix(text, "!") {
			return ""
		}
	}
	return strings.Join(strings.Fields(text), " ")
}

type skillRoleRule struct {
	Name  string
	Deny  []string
	Known bool
}

func (s *obsServer) skillRoleRules() []skillRoleRule {
	denies, overlayErr := readGuardOverlay(s.r.Env.Home)
	var out []skillRoleRule
	for _, role := range []struct{ ID, Name string }{{"boss", "Boss"}, {"planner", "Planner"}, {"task", "Worker"}, {"task-judge", "Judge"}} {
		b, _ := s.roleFile(role.ID + ".json.in")
		var doc struct{ Permissions struct{ Deny []string } }
		known := json.Unmarshal(b, &doc) == nil && overlayErr == nil
		out = append(out, skillRoleRule{role.Name, append(doc.Permissions.Deny, denies...), known})
	}
	return out
}

func skillRoles(name string, rules []skillRoleRule) string {
	var allowed, unknown []string
	for _, role := range rules {
		if !role.Known {
			unknown = append(unknown, role.Name)
			continue
		}
		blocked := false
		for _, deny := range role.Deny {
			if deny == "Skill" {
				blocked = true
			}
			if pattern, ok := strings.CutPrefix(deny, "Skill("); ok && strings.HasSuffix(pattern, ")") {
				pattern = strings.TrimSuffix(pattern, ")")
				match, _ := filepath.Match(pattern, name)
				blocked = blocked || match
			}
		}
		if !blocked {
			allowed = append(allowed, role.Name)
		}
	}
	text := or(strings.Join(allowed, ", "), "None")
	if len(unknown) > 0 {
		text += "; unknown: " + strings.Join(unknown, ", ")
	}
	return text
}
