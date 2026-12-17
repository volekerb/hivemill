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
		{totalBudgetKey, "Combined cost cap per task", "All coding, review and judge sessions across attempts. At the limit the runner stops the task and refuses further sessions.", "$"},
		{"task_budget_usd", "Cost cap per task", "A task whose coding sessions cost more is stopped and fails. Judge sessions have their own cap.", "$"},
		{"budget_warn_pct", "Budget warnings", "Parts of the task cap at which the task session is told to push and open its PR, then to wrap up. Each is sent once per run.", "%"},
		{"retry_min_headroom_pct", "Budget left for a retry", "A task with less of its cap left is not retried until its budget is raised.", "%"},
		{"judge_budget_usd", "Judge cost cap per task", "When the judge sessions of a task cost this much, no further judge starts and the run is held for you.", "$"},
		{"project_daily_budget_usd", "Daily cap per project", "No new run in a project that has spent this much today.", "$"},
		{"weekly_budget_usd", "Weekly cap", "No new run once all projects have spent this much in 7 days.", "$"},
	}},
	{"usage", "Claude usage", []limitDef{
		{"max_five_hour_pct", "Stop at 5-hour usage", "No new run while plan usage in the 5-hour window is at or over this.", "%"},
		{"max_seven_day_pct", "Stop at 7-day usage", "No new run while plan usage in the 7-day window is at or over this.", "%"},
		{"usage_max_age_s", "Oldest usage reading trusted", "An older reading counts as unknown and holds new runs.", "s"},
	}},
	{"capacity", "Capacity", []limitDef{
		{"max_concurrent", "Sessions at one time", "Working and judging runs, over all machines. Only decreases here; raising it adds cost, so raise it in the boss chat.", ""},
		{"max_waiting", "Runs waiting at one time", "Runs in CI, waiting to merge or held. Reached: no new run. Only decreases here; raise it in the boss chat.", ""},
		{"local_ci_jobs", "Local CI jobs per machine", "The rest queue.", ""},
		{"mem_floor_mb", "Memory floor", "No new run while less memory than this is available.", "MB"},
		{"disk_trim_pct", "Disk level that starts cleanup", "Above this, idle Go build caches are emptied. Only increases here, so cleanup starts later.", "%"},
	}},
	{"local-ci", "Local CI resources", []limitDef{
		{"local_ci_job_cpus", "CPUs reserved per CI job", "Used when Local CI jobs is auto. More reserved CPUs allow fewer jobs; only increases here.", ""},
		{"local_ci_job_mem_gb", "Memory reserved per CI job", "Used when Local CI jobs is auto. More reserved memory allows fewer jobs; only increases here.", "GB"},
		{"local_ci_jobs_max", "Automatic CI job cap", "Used when Local CI jobs is auto. Only decreases here.", ""},
	}},
	{"planner", "Planner queue and timing", []limitDef{
		{"planner_queue_min", "Ready tasks wanted per project", "For each active goal. 0 disables this queue target; event-driven planning continues.", ""},
		{"planner_min_gap_s", "Minimum time between planner wakes", "Owner answers and manual wakes bypass this delay. Only increases here; 0 means no delay. Uses the legacy wake gap until this key is saved.", "s"},
		{"planner_ack_s", "Redeliver unanswered work after", "After three unacknowledged deliveries the planner may be restarted.", "s"},
		{"planner_level_quiet_s", "Quiet period for repeated planner reasons", "Only increases here; 0 disables the quiet period. Disabling an active throttle stays in the boss chat.", "s"},
		{"planner_busy_max_s", "Longest busy planner with work due", "Then restart it within the existing restart limit. Only decreases here. 0 means no timeout. You can set a timeout here when it is off; removing an active timeout stays in the boss chat.", "s"},
	}},
	{"patience", "Patience", []limitDef{
		{"run_max_working_min", "Longest working time", "Per round, " + Defaults["run_max_working_min"] + " by default. Then one resume; at the round start plus the limit plus 30 minutes the branch is pushed and the run fails as timed out (an open PR at the head goes to evaluation instead), however late the runner looks.", "min"},
		{"obs_stuck_dispatched_min", "Building counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"obs_stuck_gate_min", "Gate fixing counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"obs_stuck_ci_min", "CI counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"obs_stuck_judge_min", "Judging counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"obs_stuck_merge_min", "Merging counts as stuck after", "Shown as trouble on the board and in the lists.", "min"},
		{"gate_hold_blocks", "Gate blocks before a hold", "Then corrective input is needed; 0 or a value at least the failure cap disables the early hold.", ""},
		{"gate_max_blocks", "Gate blocks per round", "Then the task fails for the owner.", ""},
		{"judge_rounds_max", "Judge rejections", "Then the task fails.", ""},
		{"ci_rounds_max", "Red CI rounds", "Sent back to the session this often, then the task fails.", ""},
		{"resume_max", "Lost sessions resumed", "Per run, then it fails as session lost.", ""},
		{"retry_max", "Retries per task", "After its first run; then the owner decides.", ""},
	}},
	{"models", "Models", []limitDef{
		{"model", "Task and judge model", "", ""},
		{"risk_model", "Model for risky tasks", "A sensitive path in scope or in the diff; also the judge of a T3 task.", ""},
		{"risk_model_tier", "T3 tasks use the risk model for", "judge: only the judge of a T3 task; all: its task session too. A sensitive path always picks it.", ""},
		{"effort", "Effort", "The effort of every session.", ""},
		{"planner_model", "Planner model", "", ""},
		{"planner_effort", "Planner effort", "", ""},
	}},
	{"housekeeping", "Housekeeping", []limitDef{
		{"backup_interval", "Backup every", "Off: only when asked.", ""},
		{"backup_keep", "Backups kept", "Only increases here, to retain more backups.", ""},
		{"worktree_keep_h", "Finished worktrees kept", "Only increases here, to keep worktrees longer.", "h"},
		{"spec_defect_grace", "Spec-defect PRs kept open", "A run that failed on a spec defect keeps its PR this long for the planner's retry; 0 or off closes it after 30 minutes.", "h"},
		{"transcript_keep_d", "Transcripts kept before they are compressed", "Only increases here, to delay compression.", "d"},
		{"clean_every_min", "Cleanup every", "", "min"},
		{"go_cache_max_gb", "Go build cache cap", "Only increases here; 0 or off disables cache trimming.", "GB"},
		{"clean_attic_after_d", "Ended worktrees saved to attic after", "Dirty or unmerged worktrees are saved after this age. Only increases here; off leaves them in place indefinitely.", "d"},
		{"clean_tmp_pressure_pct", "Temp disk level that starts cleanup", "Known build/test leftovers idle for two hours may be removed above this level. Only increases here; 0 or off disables this cleanup.", "%"},
	}},
	{"runtime", "Daemon and health", []limitDef{
		{"pass_interval_s", "Time between daemon passes", "The running daemon reads this before its next wait.", "s"},
		{"standby_check_days", "Check warm standby every", "Whole days, only decreases here. 0 disables checks; enabling is allowed, disabling stays in the boss chat. Requires a configured standby source.", "d"},
		{"health_max_age_s", "Oldest healthy pass trusted", "Older successful passes make the health check fail. Only decreases here.", "s"},
		{"goal_token_tally_s", "Refresh goal token totals every", "Scans local transcripts for cached token totals. 0 disables scans.", "s"},
	}},
	{"reports", "Display and reports", []limitDef{
		{"obs_label", "Factory name", "Shown in the page header and the API. One line, at most 40 characters; empty shows no name. Never a host name.", ""},
		{"obs_banner_polling_pct", "Warn when polling is above", "The Spend page warns when polling is above this share of spend.", "%"},
		{"obs_banner_rounds_pct", "Warn when review rounds are above", "The Flow page warns when more than this share of PRs needed two or more review rounds.", "%"},
		{"obs_banner_stage_pct", "Warn when one stage holds more than", "The Flow page warns when one stage holds more than this share of stage hours.", "%"},
		{"waste_every_min", "Waste report every", "The daemon writes the waste report this often. 0 turns the report off.", "min"},
		{"waste_window_h", "Waste report window", "The hours each waste report covers; also the rolling window with no outcome.", "h"},
		{"waste_held_h", "Held run counts as waste after", "A run held longer than this is a held-waiting finding.", "h"},
		{"waste_alert_usd", "Waste alert above", "One owner alert when waste in the window passes this many dollars (API prices) and nothing merged. Only decreases here.", "$"},
		{"waste_alert_pct", "Waste alert above share", "Or when waste is more than this share of the window's spend. Only decreases here.", "%"},
		{"obs_machine_labels", "Machine display names", "Names this page shows for machines, as name=Label pairs separated by commas: box-a=Studio,box-b=Build. Keys and links keep the machine names. Empty shows the names. Not the Herdr label of a machine, which is on Machines.", ""},
		{"herdr_spaces", "Herdr app labels", "On: sessions start with the Herdr app's space labels. Off: without them. Enter on or off.", ""},
	}},
	{"workflow", "Workflow limits", []limitDef{
		{"task_workflows", "Tasks using workflows", "Read-only: changes how task sessions delegate work; change it in the boss chat.", ""},
		{"task_workflow_agents", "Agents per workflow", "Read-only: changes task delegation capacity; change it in the boss chat.", ""},
		{"task_goal", "Start task sessions with a goal", "Read-only: changes session behavior; change it in the boss chat.", ""},
		{"task_goal_turns", "Turns per task goal", "Read-only: changes the task execution limit; change it in the boss chat.", ""},
		{"spec_max_criteria", "Most criteria per filed task", "A task filed with more is refused and must be split; tasks already filed still run. Read-only: loosening the spec gate is the owner's; change it in the boss chat.", ""},
		{"spec_max_files", "Most FILES: paths per filed task", "A task whose spec FILES: line lists more paths (a directory counts as one) is refused and must be split; tasks already filed still run. Read-only: loosening the spec gate is the owner's; change it in the boss chat.", ""},
		{"spec_manual_rule", "Manual criteria may not outnumber automatic ones", "On: a task filed with more manual: criteria than cmd:/test:/flow: ones, or with a manual: criterion asking for a head-bound review, an owner confirmation or a manual capture (unless marked [owner-checked at merge]), is refused; tasks already filed still run. Read-only: change it in the boss chat.", ""},
	}},
}

// limitShowKey is limitShow, except that a text setting shows "not set" when empty, not "off".
func limitShowKey(key, v, unit string) string {
	if key == "obs_label" || key == "obs_machine_labels" {
		return or(strings.TrimSpace(v), "not set")
	}
	return limitShow(v, unit)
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
			raw := s.limitValue(d.key)
			if raw == "" {
				raw = def
			}
			if !known && raw == "" {
				continue // not a key of this build
			}
			l := Setting{Key: d.key, Name: d.name, Help: d.help, Value: limitShowKey(d.key, raw, d.unit), Default: limitShowKey(d.key, def, d.unit)}
			l.Changed = l.Value != l.Default
			l.Cmd = "hivemill config " + d.key + " " + or(raw, "off")
			if d.key == "obs_label" {
				l.Cmd = "hivemill config obs_label " + strconv.Quote(or(raw, "NAME"))
			}
			if d.key == "obs_machine_labels" {
				l.Cmd = "hivemill config obs_machine_labels " + strconv.Quote(or(raw, "NAME=Label"))
			}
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
	if (key == "project_daily_budget_usd" || key == "weekly_budget_usd") && sum.Spend.UsageRead.Pending() {
		return sum.Spend.UsageRead.Waiting() + "; spend reading incomplete", nil
	}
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
