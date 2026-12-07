package hm

import (
	"net/http"
	"strings"
	"unicode/utf8"
)

// /settings/search (docs/design/obs-gap-list.md W1 "Search across settings"): a GET form on every settings page that
// finds a setting by its key, label or description and links to the page and anchor that shows it. The index is
// built from the same definitions the pages render (limitDefs, the Owner only keys, the Agents, Review bot, Machines,
// Guardrails and Notifications rows) plus each page's sections, so it needs no store read and runs no command. A
// result never carries a value.

// settingsSearchMax caps the query, in characters.
const settingsSearchMax = 100

// settingHit is one entry of the index: a setting (Key set) or a section of a page (Key empty).
type settingHit struct {
	Page, Href, Section string // the page's name, the link (path and anchor) and the section's name
	Key, Label, Help    string
}

// setSearch is the model of /settings/search.
type setSearch struct {
	Query   string
	TooLong bool
	Hits    []settingHit
	Total   int // entries in the index
}

// settingsIndex lists every setting and section of the settings pages, in page order.
func settingsIndex() []settingHit {
	var out []settingHit
	sec := func(page, href, name, help string) {
		out = append(out, settingHit{Page: page, Href: href, Section: name, Label: name, Help: help})
	}
	row := func(page, href, section, key, label, help string) {
		out = append(out, settingHit{Page: page, Href: href, Section: section, Key: key, Label: label, Help: help})
	}

	const lim = "Limits"
	for _, g := range limitDefs {
		sec(lim, "/settings/limits#lim-"+g.id, g.name, "")
		for _, d := range g.defs {
			row(lim, "/settings/limits#set-"+d.key, g.name, d.key, d.name, d.help)
		}
	}
	sec(lim, "/settings/limits#lim-owner", "Owner only", "Owner-reserved keys, read-only on this page.")
	for _, k := range consoleOwnerKeys {
		row(lim, "/settings/limits#set-"+k, "Owner only", k, k, consoleOwnerWhy[k])
	}

	sec("Projects", "/settings/projects#prj-h", "Projects a plain run picks from", "Turn a registered project on or off (config projects).")

	const ag = "Agents"
	for _, r := range [][3]string{{"boss", "Boss", "boss_model,boss_effort"}, {"planner", "Planner", "planner_model,planner_effort"},
		{"task", "Worker", "model,risk_model,effort"}, {"task-judge", "Judge", ""}} {
		href := "/settings/agents#agent-" + r[0]
		sec(ag, href, r[1], "Session, model, effort, concurrency and role prompt.")
		for _, k := range csv(r[2]) {
			row(ag, href, r[1], k, agentCfgKeys[k].name, agentCfgKeys[k].effect)
		}
	}

	sec("Models", "/settings/models#models-h", "Models", "The model catalog with prices, read-only.")

	const rv = "Review bot"
	sec(rv, "/settings/review#rv-rounds", "Rounds before a task fails", "")
	for _, k := range reviewRoundKeys {
		d := limitDefFor(k)
		row(rv, "/settings/review#rv-rounds", "Rounds before a task fails", k, d.name, d.help)
	}
	sec(rv, "/settings/review#rv-judge", "Judge", "The judge's model and the risk model.")
	sec(rv, "/settings/review#rv-merge", "Merging", "")
	row(rv, "/settings/review#rv-merge", "Merging", "t3_auto_merge", "Merge T3 on a judge MERGE", consoleOwnerWhy["t3_auto_merge"])
	row(rv, "/settings/review#rv-merge", "Merging", "auto_revert", "Revert a merge that turns main red", consoleOwnerWhy["auto_revert"])
	sec(rv, "/settings/review#rv-tiers", "Who merges each tier", "")
	sec(rv, "/settings/review#rv-rules", "Tier rules", "")
	sec(rv, "/settings/review#rv-timing", "CI and merge timing", "")
	for _, d := range reviewTimingKeys {
		row(rv, "/settings/review#rv-timing", "CI and merge timing", d.key, d.name, d.help)
	}

	const mc = "Machines"
	sec(mc, "/settings/machines#cap-h", "Capacity", "")
	for _, k := range machineCapKeys(true) {
		t := machineCapText[k]
		row(mc, "/settings/machines#cap-h", "Capacity", k, t[0], t[1])
	}
	sec(mc, "/settings/machines", "Machines", "Each machine's mode, label (the Herdr app's name) and whether it takes task sessions (session_machines).")
	sec(mc, "/settings/machines#add-h", "Add a machine", "The hivemill machine add checklist.")

	sec("Skills & plugins", "/settings/skills#sk-h", "Third-party skills", "Registered skills, their pins and install commands.")
	sec("Skills & plugins", "/settings/skills#rp-h", "Role plugins", "")
	sec("Skills & plugins", "/settings/skills#kp-h", "Kit plugins", "")
	sec("Connectors / MCP", "/settings/mcp#mr-h", "Effective session configuration", "Loaded MCP servers and role connector settings.")
	sec("Connectors / MCP", "/settings/mcp#ms-h", "Declared servers (inactive)", "Declared MCP servers are not loaded into sessions.")

	const gr = "Guardrails"
	sec(gr, "/settings/guardrails#g-modes", "Permission mode per role", "")
	sec(gr, "/settings/guardrails#g-add", "Add a deny rule", "Add a deny rule for every role; rules only tighten here.")
	sec(gr, "/settings/guardrails#g-deny", "Deny rules", "")
	sec(gr, "/settings/guardrails#g-allow", "Allow rules", "")
	sec(gr, "/settings/guardrails#g-guard", "Worker guard", "Protected trees, privilege words, push pin, public text, fail closed.")
	sec(gr, "/settings/guardrails#g-stops", "Usage stops", "")
	for _, k := range guardStopKeys {
		d := limitDefFor(k)
		row(gr, "/settings/guardrails#g-stops", "Usage stops", k, d.name, d.help)
	}
	for _, k := range guardUsageKeys {
		t := guardUsageText[k]
		row(gr, "/settings/guardrails#g-stops", "Usage stops", k, t[0], t[1])
	}

	sec("API keys & secrets", "/settings/keys", "API keys & secrets", "The secrets the factory uses, by name: GitHub token, alert_cmd, ntfy topic, App Store Connect; add or replace a secret.")

	const nt = "Notifications"
	sec(nt, "/settings/notifications#n-ch", "Channels", "alert_cmd and the ntfy topic.")
	sec(nt, "/settings/notifications#n-ev", "Events that alert", "")
	sec(nt, "/settings/notifications#n-int", "How often", "")
	for _, d := range notifyKeys {
		row(nt, "/settings/notifications#n-int", "How often", d.key, d.name, d.help)
	}
	sec(nt, "/settings/notifications#n-int2", "Integrations", "")

	sec("Audit", "/settings/audit#aud-h", "Changes made from this page", "Every console change: who, what, old and new.")
	return out
}

// searchSettings returns the index entries that hold every word of q in their key, label, description, section or
// page. Case and underscores do not count: "stuck ci" finds obs_stuck_ci_min.
func searchSettings(q string) []settingHit {
	words := strings.Fields(strings.ToLower(strings.ReplaceAll(q, "_", " ")))
	if len(words) == 0 {
		return nil
	}
	var out []settingHit
	for _, h := range settingsIndex() {
		text := strings.ToLower(strings.Join([]string{h.Key, strings.ReplaceAll(h.Key, "_", " "), h.Label, h.Help, h.Section, h.Page}, " "))
		ok := true
		for _, w := range words {
			ok = ok && strings.Contains(text, w)
		}
		if ok {
			out = append(out, h)
		}
	}
	return out
}

// searchConsole answers GET /settings/search.
func (s *obsServer) searchConsole(w http.ResponseWriter, req *http.Request, cv *consoleView) {
	cv.Tab = "search"
	q := strings.TrimSpace(req.URL.Query().Get("q"))
	v := &setSearch{Query: q, Total: len(settingsIndex())}
	if utf8.RuneCountInString(q) > settingsSearchMax {
		v.TooLong, v.Query = true, string([]rune(q)[:settingsSearchMax])
	} else {
		v.Hits = searchSettings(q)
	}
	cv.Search = v
	renderObs(w, req, s.tmpl, s.consoleShell(w, req, "Settings: search", cv), http.StatusOK)
}
