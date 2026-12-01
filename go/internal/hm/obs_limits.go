package hm

import (
	"fmt"
	"strconv"
	"strings"
)

// GET /api/obs/v1/limits: the settings an owner may want to adjust (spending caps, usage stops, capacity, patience,
// models, housekeeping), each with its value, its default, how close the factory is to it, and the command that
// changes it. Read only. Only the keys listed here are served: a key that can hold a path, a command or an address
// (alert_cmd, backup_target, otel_endpoint) is never in the answer.

// Setting is one setting.
type Setting struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Help    string `json:"help"`
	Value   string `json:"value"`             // as shown: "$18", "off", "92%", "16"
	Default string `json:"default"`           // the same form
	Changed bool   `json:"changed"`           // differs from the default
	Now     string `json:"now,omitempty"`     // what it is measured against, in words: "$104.80 spent today"
	Pct     *int   `json:"now_pct,omitempty"` // that reading as a share of the limit, 0-100, when both are numbers
	Cmd     string `json:"cmd"`               // hivemill config KEY VALUE, with the current value
}

// LimitGroup is the settings of one concern.
type LimitGroup struct {
	ID      string    `json:"id"` // money | usage | capacity | patience | models | housekeeping
	Name    string    `json:"name"`
	Changed int       `json:"changed"`
	Limits  []Setting `json:"limits"`
}

// Limits is the answer of /api/obs/v1/limits.
type Limits struct {
	API    int          `json:"api"`
	Runner RunnerInfo   `json:"runner"`
	Groups []LimitGroup `json:"groups"`
}

type limitDef struct {
	key, name, help string
	unit            string // "$" | "%" | "min" | "h" | "d" | "s" | "MB" | "GB" | ""
}

var limitDefs = []struct {
	id, name string
	defs     []limitDef
}{
	{"money", "Money", []limitDef{
		{"task_budget_usd", "Cost cap per task", "A task whose sessions cost more is stopped and fails.", "$"},
		{"project_daily_budget_usd", "Daily cap per project", "No new run in a project that has spent this much today.", "$"},
		{"weekly_budget_usd", "Weekly cap", "No new run once all projects have spent this much in 7 days.", "$"},
	}},
	{"usage", "Claude usage", []limitDef{
		{"max_five_hour_pct", "Stop at 5-hour usage", "No new run while plan usage in the 5-hour window is at or over this.", "%"},
		{"max_seven_day_pct", "Stop at 7-day usage", "No new run while plan usage in the 7-day window is at or over this.", "%"},
		{"usage_max_age_s", "Oldest usage reading trusted", "An older reading counts as unknown and holds new runs.", "s"},
	}},
	{"capacity", "Capacity", []limitDef{
		{"max_concurrent", "Sessions at one time", "Working and judging runs, over all machines.", ""},
		{"max_waiting", "Runs waiting at one time", "Runs in CI, waiting to merge or held. Reached: no new run.", ""},
		{"local_ci_jobs", "Local CI jobs per machine", "The rest queue.", ""},
		{"mem_floor_mb", "Memory floor", "No new run while less memory than this is available.", "MB"},
		{"disk_trim_pct", "Disk level that starts cleanup", "Above this, idle Go build caches are emptied.", "%"},
	}},
	{"patience", "Patience", []limitDef{
		{"run_max_working_min", "Longest working time", "Per round. Then one resume; 30 minutes later the run fails as timed out.", "min"},
		{"obs_stuck_dispatched_min", "Building counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"obs_stuck_gate_min", "Gate fixing counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"obs_stuck_ci_min", "CI counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"obs_stuck_judge_min", "Judging counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"obs_stuck_merge_min", "Merging counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"gate_max_blocks", "Gate blocks per round", "Then the task fails for the owner.", ""},
		{"judge_rounds_max", "Judge rejections", "Then the task fails.", ""},
		{"ci_rounds_max", "Red CI rounds", "Sent back to the session this often, then the task fails.", ""},
		{"resume_max", "Lost sessions resumed", "Per run, then it fails as session lost.", ""},
		{"retry_max", "Retries per task", "After its first run; then the owner decides.", ""},
	}},
	{"models", "Models", []limitDef{
		{"model", "Task and judge model", "", ""},
		{"risk_model", "Model for risky tasks", "A sensitive path in scope, or tier T3.", ""},
		{"effort", "Effort", "The effort of every session.", ""},
		{"planner_model", "Planner model", "", ""},
		{"planner_effort", "Planner effort", "", ""},
	}},
	{"housekeeping", "Housekeeping", []limitDef{
		{"backup_interval", "Backup every", "Off: only when asked.", ""},
		{"backup_keep", "Backups kept", "", ""},
		{"worktree_keep_h", "Finished worktrees kept", "", "h"},
		{"transcript_keep_d", "Transcripts kept before they are compressed", "", "d"},
		{"clean_every_min", "Cleanup every", "", "min"},
		{"go_cache_max_gb", "Go build cache cap", "", "GB"},
	}},
}

// limitShow writes a raw config value in the form the page shows.
func limitShow(v, unit string) string {
	v = strings.TrimSpace(v)
	if v == "" || v == "off" || (v == "0" && unit != "") {
		return "off"
	}
	if _, err := strconv.ParseFloat(v, 64); err != nil {
		return v
	}
	switch unit {
	case "$":
		return "$" + v
	case "%":
		return v + "%"
	case "":
		return v
	}
	return v + " " + unit
}

func pctOf(now, limit float64) *int {
	if limit <= 0 {
		return nil
	}
	p := int(now * 100 / limit)
	p = max(0, min(100, p))
	return &p
}

func (s *obsServer) limits(sum *Summary) *Limits {
	r := s.r
	out := &Limits{API: ObsAPI, Runner: RunnerInfo{ID: r.RunnerID(), Label: strings.TrimSpace(r.Store.Cfg("obs_label")), Version: buildVersion(), Projects: []string{}}}
	for _, g := range limitDefs {
		grp := LimitGroup{ID: g.id, Name: g.name, Limits: []Setting{}}
		for _, d := range g.defs {
			def, known := Defaults[d.key]
			raw := strings.TrimSpace(r.Store.Cfg(d.key))
			if raw == "" {
				raw = def
			}
			if !known && raw == "" {
				continue // not a key of this build
			}
			l := Setting{Key: d.key, Name: d.name, Help: d.help, Value: limitShow(raw, d.unit), Default: limitShow(def, d.unit)}
			l.Changed = l.Value != l.Default
			l.Cmd = "hivemill config " + d.key + " " + or(raw, "off")
			if n, err := strconv.ParseFloat(raw, 64); err == nil && sum != nil {
				l.Now, l.Pct = limitNow(d.key, n, sum)
			} else if sum != nil {
				l.Now, _ = limitNow(d.key, 0, sum)
			}
			if l.Changed {
				grp.Changed++
			}
			grp.Limits = append(grp.Limits, l)
		}
		out.Groups = append(out.Groups, grp)
	}
	return out
}

// limitNow is what a limit is measured against right now, from the summary.
func limitNow(key string, limit float64, sum *Summary) (string, *int) {
	switch key {
	case "project_daily_budget_usd":
		return fmt.Sprintf("$%.2f spent today, all projects", sum.Spend.TodayUSD), nil
	case "weekly_budget_usd":
		return fmt.Sprintf("$%.2f in the last 7 days", sum.Spend.WeekUSD), pctOf(sum.Spend.WeekUSD, limit)
	case "max_five_hour_pct":
		if p := sum.Budget.Usage5hPct; p != nil {
			return fmt.Sprintf("reading %.0f%%", *p), pctOf(*p, limit)
		}
		return "no reading", nil
	case "max_seven_day_pct":
		if p := sum.Budget.Usage7dPct; p != nil {
			return fmt.Sprintf("reading %.0f%%", *p), pctOf(*p, limit)
		}
		return "no reading", nil
	case "max_concurrent":
		return fmt.Sprintf("%d working now", sum.Counts.Working), pctOf(float64(sum.Counts.Working), limit)
	case "max_waiting":
		n := sum.Counts.CI + sum.Counts.Merge + sum.Counts.Held
		return fmt.Sprintf("%d waiting now", n), pctOf(float64(n), limit)
	}
	return "", nil
}
