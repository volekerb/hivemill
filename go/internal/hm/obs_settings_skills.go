package hm

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Settings, Skills & plugins (/settings/skills): the third-party skills of kit/skills.json with their author, pin and
// licence (kit/skills/THIRD_PARTY.md), whether each is installed on this machine at its pin, and the role and kit
// plugins in the repo. It only reads. Installing runs third-party code, so it stays the owner's command (the page shows
// it), and adding a skill stays a PR to kit/skills.json.

// skillEntry is one entry of kit/skills.json.
type skillEntry struct {
	Name, Description, UseWhen, Repo, Commit, Path, License, Install string
}

func (e *skillEntry) UnmarshalJSON(b []byte) error {
	var raw struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		UseWhen     string `json:"use_when"`
		Repo        string `json:"repo"`
		Commit      string `json:"commit"`
		Path        string `json:"path"`
		License     string `json:"license"`
		Install     string `json:"install"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*e = skillEntry{raw.Name, raw.Description, raw.UseWhen, raw.Repo, raw.Commit, raw.Path, raw.License, raw.Install}
	return nil
}

// setSkill is one skill row.
type setSkill struct {
	Name, Description, UseWhen string
	DescriptionMore            string
	Roles                      string
	Author, Repo               string
	Commit, Short              string
	License                    string
	LicSrc                     setSrc
	State, Tone, Why           string
	Install                    string // shown when it is not installed at the pin
	Unlink                     string // run first when another pin is linked
}

// setPlugin is one plugin found in the repo.
type setPlugin struct {
	Name, Description, Version, Where string
	Skills                            int
}

// setSkills is the model of /settings/skills.
type setSkills struct {
	Query        string
	Total        int
	Src          setSrc // where kit/skills.json was read
	Skills       []setSkill
	Missing      int
	RolePlugins  []setPlugin
	KitPlugins   []setPlugin
	NoRepo       bool // no repo checkout: the plugins cannot be listed
	ThirdPartyOK bool
}

var (
	srcRepoFile = setSrc{"project file", "Read from the repo checkout in the factory home"}
	srcBuiltIn  = setSrc{"built-in", "The copy built into this hivemill binary"}
)

// thirdParty reads the table of kit/skills/THIRD_PARTY.md: per skill, its author, pin and licence.
func thirdParty(home string) map[string][3]string {
	b, err := os.ReadFile(filepath.Join(home, "kit", "skills", "THIRD_PARTY.md"))
	if err != nil {
		return nil
	}
	out := map[string][3]string{}
	for _, ln := range strings.Split(string(b), "\n") {
		ln = strings.TrimSpace(ln)
		if !strings.HasPrefix(ln, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(ln, "|"), "|")
		if len(cells) < 4 {
			continue
		}
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		name := cells[0]
		if name == "" || name == "Skill" || strings.Trim(name, "-: ") == "" {
			continue
		}
		author, _, _ := strings.Cut(cells[1], " (")
		out[name] = [3]string{strings.TrimSpace(author), strings.Trim(cells[2], "` "), cells[3]}
	}
	return out
}

// skillState compares ~/.claude/skills/<name> with the pinned checkout the install command makes:
// ~/.local/share/hivemill/skills/<name>@<commit[:12]>/<path>, at the pinned commit.
func skillState(userHome string, e skillEntry) (state, tone, why string, otherPin bool) {
	link := filepath.Join(userHome, ".claude", "skills", e.Name)
	short := e.Commit
	if len(short) > 12 {
		short = short[:12]
	}
	dir := filepath.Join(userHome, ".local", "share", "hivemill", "skills", e.Name+"@"+short)
	want := filepath.Join(dir, filepath.FromSlash(e.Path))
	fi, err := os.Lstat(link)
	if err != nil {
		return "Not installed", "warn", "~/.claude/skills/" + e.Name + " does not exist.", false
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return "Not at the pin", "warn", "~/.claude/skills/" + e.Name + " is a folder, not the pinned checkout: its commit is unknown.", false
	}
	to, err := os.Readlink(link)
	if err != nil {
		return "Unreadable", "bad", "The link cannot be read.", false
	}
	if !filepath.IsAbs(to) {
		to = filepath.Join(filepath.Dir(link), to)
	}
	if to = filepath.Clean(to); to != want {
		pin := strings.TrimSuffix(to, string(filepath.Separator)+filepath.FromSlash(e.Path))
		if filepath.Dir(pin) == filepath.Dir(dir) && strings.HasPrefix(filepath.Base(pin), e.Name+"@") {
			return "Another pin", "warn", "The link points to " + filepath.Base(pin) + ", not " + e.Name + "@" + short + ".", true
		}
		return "Not at the pin", "warn", "The link points outside the pinned checkout: its commit is unknown.", false
	}
	if _, err := os.Stat(want); err != nil {
		return "Link broken", "bad", "The link points to the pinned checkout, which is missing.", true
	}
	if head, err := os.ReadFile(filepath.Join(dir, ".git", "HEAD")); err == nil {
		if h := strings.TrimSpace(string(head)); h != e.Commit {
			return "Checkout moved", "warn", "The pinned checkout is at another commit.", true
		}
	}
	return "Installed at the pin", "ok", "", false
}

// readSkillsJSON reads kit/skills.json from the repo checkout, else the built-in copy.
func readSkillsJSON(home string) ([]skillEntry, setSrc, error) {
	p := filepath.Join(home, "kit", "skills.json")
	src := srcRepoFile
	if _, err := os.Stat(p); err != nil {
		src = srcBuiltIn
	}
	b, err := readRoleFile(p)
	if err != nil {
		return nil, src, err
	}
	var reg struct {
		Skills []skillEntry `json:"skills"`
	}
	if err := json.Unmarshal(b, &reg); err != nil {
		return nil, src, err
	}
	return reg.Skills, src, nil
}

// findPlugins lists the plugins (a .claude-plugin/plugin.json) under root, up to depth levels down.
func findPlugins(home, root string, depth int) []setPlugin {
	var out []setPlugin
	base := filepath.Join(home, root)
	if real, err := filepath.EvalSymlinks(base); err == nil { // WalkDir does not enter a linked root
		base = real
	}
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(base, p)
		if d.IsDir() && rel != "." && strings.Count(rel, string(filepath.Separator)) >= depth {
			return fs.SkipDir
		}
		if !d.IsDir() || d.Name() != ".claude-plugin" {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(p, "plugin.json"))
		if err != nil {
			return fs.SkipDir
		}
		var man struct{ Name, Description, Version string }
		if json.Unmarshal(b, &man) != nil {
			return fs.SkipDir
		}
		dir := filepath.Dir(p)
		pl := setPlugin{Name: or(man.Name, filepath.Base(dir)), Description: man.Description, Version: man.Version}
		if r, err := filepath.Rel(base, dir); err == nil {
			pl.Where = filepath.ToSlash(filepath.Join(root, r))
		}
		if ents, err := os.ReadDir(filepath.Join(dir, "skills")); err == nil {
			for _, e := range ents {
				if _, err := os.Stat(filepath.Join(dir, "skills", e.Name(), "SKILL.md")); err == nil {
					pl.Skills++
				}
			}
		}
		out = append(out, pl)
		return fs.SkipDir
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Where < out[j].Where })
	return out
}

// settingsSkills builds the page.
func (s *obsServer) settingsSkills(query string) *setSkills {
	home, user := s.r.Env.Home, s.r.Env.UserHome
	v := &setSkills{Query: strings.TrimSpace(query)}
	entries, src, _ := readSkillsJSON(home)
	v.Src = src
	tp := thirdParty(home)
	v.ThirdPartyOK = tp != nil
	roleRules := s.skillRoleRules()
	for _, e := range entries {
		description := installedSkillDescription(user, e.Name)
		v.Total++
		if v.Query != "" && !strings.Contains(strings.ToLower(e.Name+" "+description), strings.ToLower(v.Query)) {
			continue
		}
		row := setSkill{Name: e.Name, Description: clip(description, 280), UseWhen: e.UseWhen, Repo: e.Repo, Commit: e.Commit,
			License: e.License, LicSrc: setSrc{"skills.json", "kit/skills/THIRD_PARTY.md was not found: the licence field of kit/skills.json"}}
		if row.Description != description {
			row.DescriptionMore = description
		}
		row.Short = e.Commit
		if len(row.Short) > 12 {
			row.Short = row.Short[:12]
		}
		if u, err := url.Parse(e.Repo); err == nil && u.Host == "github.com" {
			row.Author, _, _ = strings.Cut(strings.Trim(u.Path, "/"), "/")
		}
		if t, ok := tp[e.Name]; ok {
			row.Author, row.License = or(t[0], row.Author), or(t[2], row.License)
			row.LicSrc = setSrc{"THIRD_PARTY.md", "kit/skills/THIRD_PARTY.md, read at the pinned commit"}
			if t[1] != "" && t[1] != e.Commit {
				row.LicSrc = setSrc{"THIRD_PARTY.md, other pin", "THIRD_PARTY.md names " + t[1] + ": check the licence again for this pin"}
			}
		}
		var other bool
		if plainSkillName(e.Name) {
			row.State, row.Tone, row.Why, other = skillState(user, e)
			row.Roles = skillRoles(e.Name, roleRules)
		} else {
			row.State, row.Tone, row.Why = "Invalid name", "bad", "A skill name must be a single directory name."
			row.Roles = "Unknown"
		}
		if row.Tone != "ok" {
			v.Missing++
			if plainSkillName(e.Name) {
				row.Install = e.Install
			}
			if other {
				row.Unlink = "rm ~/.claude/skills/" + e.Name
			}
		}
		v.Skills = append(v.Skills, row)
	}
	if _, err := os.Stat(filepath.Join(home, "roles", "plugins")); err != nil {
		v.NoRepo = true
	}
	v.RolePlugins = findPlugins(home, filepath.Join("roles", "plugins"), 4)
	v.KitPlugins = findPlugins(home, "plugins", 2)
	return v
}

// skillsConsole is the GET of /settings/skills.
func (s *obsServer) skillsConsole(w http.ResponseWriter, req *http.Request, cv *consoleView) {
	cv.Tab = "skills"
	cv.Skills = s.settingsSkills(req.URL.Query().Get("q"))
	renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Skills & plugins", cv), http.StatusOK)
}
