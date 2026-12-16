package hm

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Usage is the plan usage the old pipeline's gate reads (~/.claude/usage-limits.json, written by the status line).
type Usage struct {
	FiveHour, SevenDay *float64
	Found              bool // the file exists and parses
	AgeS               int  // seconds since updated_at; -1 unknown
	// FiveHourReset and SevenDayReset are when each window resets, from the reading (zero when it has none).
	FiveHourReset, SevenDayReset time.Time
}

func pctField(v any) *float64 {
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case string:
		var err error
		if f, err = strconv.ParseFloat(strings.TrimSpace(x), 64); err != nil {
			return nil
		}
	default:
		return nil
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

// ReadUsage parses the usage file the status line writes (the old pipeline's source). Claude Code puts
// rate_limits.five_hour in the status line input only while the API reports a 5-hour window, so the field can be empty.
func ReadUsage(userHome string, now time.Time) Usage {
	u, _ := localUsage(userHome, now)
	return u
}

// localUsage is ReadUsage plus whether the file has an updated_at.
func localUsage(userHome string, now time.Time) (Usage, bool) {
	b, err := os.ReadFile(filepath.Join(userHome, ".claude", "usage-limits.json"))
	if err != nil {
		return Usage{AgeS: -1}, false
	}
	return parseUsage(b, now)
}

// parseUsage parses the content of one usage file; dated says whether it has an updated_at.
func parseUsage(b []byte, now time.Time) (u Usage, dated bool) {
	var m map[string]any
	if json.Unmarshal(b, &m) != nil {
		return Usage{AgeS: -1}, false
	}
	u = Usage{FiveHour: pctField(m["five_hour_pct"]), SevenDay: pctField(m["seven_day_pct"]), Found: true, AgeS: -1}
	// Keep the reported percentage even after expiry. Only the stale-probe
	// decision may disregard it, and only if there is no recorded hold.
	if r := pctField(m["seven_day_resets_at"]); r != nil && *r > 0 {
		u.SevenDayReset = time.Unix(int64(*r), 0)
	}
	if r := pctField(m["five_hour_resets_at"]); r != nil && *r > 0 {
		u.FiveHourReset = time.Unix(int64(*r), 0)
	}
	ts := pctField(m["updated_at"])
	if ts != nil {
		u.AgeS = int(now.Sub(time.Unix(int64(*ts), 0)).Seconds())
	}
	return u, ts != nil
}

// remoteSkewS is how far ahead of now a remote reading's updated_at may be (clock skew between machines).
const remoteSkewS = 60

// usageReadings keeps the older samples too. A fresher timestamp can contain
// a lower percentage for the same provider window. Local wins timestamp ties.
func (r *Runner) usageReadings(now time.Time) []Usage {
	local, dated := localUsage(r.Env.UserHome, now)
	if dated && local.AgeS < 0 && local.AgeS >= -remoteSkewS {
		local.AgeS = 0
	}
	var readings []Usage
	for _, b := range r.remoteUsageFiles() {
		u, dated := parseUsage(b, now)
		if !dated || u.AgeS < -remoteSkewS {
			continue
		}
		u.AgeS = max(u.AgeS, 0)
		readings = append(readings, u)
	}
	if len(readings) == 0 || local.AgeS >= 0 {
		readings = append(readings, local)
	}
	slices.SortStableFunc(readings, func(a, b Usage) int { return cmp.Compare(b.AgeS, a.AgeS) })
	return readings
}

func (r *Runner) newestUsage(now time.Time) Usage {
	readings := r.usageReadings(now)
	return readings[len(readings)-1]
}

// MemAvailableMB is the free memory of this machine in MB (-1 when it cannot be read): MemAvailable of /proc/meminfo
// on Linux; on macOS (free + inactive + speculative) pages of vm_stat, and 0 while the memory pressure level is not
// normal (the old pipeline's rule), so the mem floors hold there too instead of reading -1 and being skipped.
var MemAvailableMB = func() int {
	if runtime.GOOS == "darwin" {
		return darwinHostMemMB()
	}
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return -1
	}
	return linuxMemMB(string(b))
}

// darwinHostMemMB fails closed like the old pipeline: a reading it cannot take is 0 MB, so the floor holds.
func darwinHostMemMB() int {
	lvl, err := exec.Command("/usr/sbin/sysctl", "-n", "kern.memorystatus_vm_pressure_level").Output()
	if err != nil {
		return 0
	}
	vm, err := exec.Command("/usr/bin/vm_stat").Output()
	if err != nil {
		return 0
	}
	return max(0, darwinMemMB("pressure="+strings.TrimSpace(string(lvl))+"\n"+string(vm)))
}

func cfgFloat(s Store, key string) (float64, bool) {
	v := strings.TrimSpace(s.Cfg(key))
	if v == "" || v == "off" {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	return f, err == nil && f > 0
}

// Caps is the state of every dispatch cap at one moment.
type Caps struct {
	runError                  error
	daily                     dailyUsage
	expiredShort, expiredWeek bool
	Usage                     Usage
	Active                    int  // unfinished runs now (Active)
	Probe                     bool // set by DispatchBlock: the usage reading is stale, but one probe run may refresh it
	MemMB, MemMin             int
	TodayUSD                  map[string]float64 // per project, sessions started today (local time)
	WeekUSD                   float64            // all projects, sessions started in the last 7 days
	DayCap, WeekCap           float64
	HasDay, HasWeek           bool
}

// ReadCaps gathers usage, memory and spend. Spend sums the session transcripts at API prices.
func (r *Runner) ReadCaps(now time.Time) Caps {
	readings := r.usageReadings(now)
	u := readings[len(readings)-1]
	c := Caps{Usage: u, MemMB: MemAvailableMB(), MemMin: cfgInt(r.Store, "mem_floor_mb"),
		TodayUSD: map[string]float64{}}
	c.daily = usageAt(r.Store, now, readings...)
	c.expiredWeek = u.SevenDay != nil && !u.SevenDayReset.IsZero() && !u.SevenDayReset.After(now)
	c.expiredShort = u.FiveHour != nil && !u.FiveHourReset.IsZero() && !u.FiveHourReset.After(now)
	c.DayCap, c.HasDay = cfgFloat(r.Store, "project_daily_budget_usd")
	c.WeekCap, c.HasWeek = cfgFloat(r.Store, "weekly_budget_usd")
	runs, err := r.Store.Runs()
	if err != nil {
		c.runError = fmt.Errorf("run state unreadable: %w", err)
		return c
	}
	project := map[string]string{}
	for _, x := range runs {
		project[x.Task] = x.Project
		if Active(x.State) {
			c.Active++
		}
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	week := now.Add(-7 * 24 * time.Hour)
	var ids []string
	type ss struct {
		task string
		at   time.Time
	}
	sess := map[string]ss{}
	for _, x := range runs {
		list, _ := r.Store.Sessions(x.Task)
		for _, s := range list {
			at, err := time.Parse(time.RFC3339, s.Started)
			if err != nil || at.Before(week) {
				continue
			}
			ids = append(ids, s.SID)
			sess[s.SID] = ss{x.Task, at}
		}
	}
	if len(ids) == 0 {
		return c
	}
	for sid, usd := range SessionCosts(r.Env.UserHome, ids) {
		c.WeekUSD += usd
		if s := sess[sid]; !s.at.Before(day) {
			c.TodayUSD[project[s.task]] += usd
		}
	}
	return c
}

// Compare the saved peak as well as the latest raw reading. Do not copy a
// peak into an empty field or give it the timestamp of a more recent sample.
func (c Caps) quotaBlock(s Store) string {
	for _, w := range []struct {
		pct       *float64
		peak      *usagePeak
		expired   bool
		name, key string
	}{
		{c.Usage.FiveHour, c.daily.Short, c.expiredShort, "5h", "max_five_hour_pct"},
		{c.Usage.SevenDay, c.daily.Week, c.expiredWeek, "7d", "max_seven_day_pct"},
	} {
		if (w.pct == nil || w.expired) && w.peak == nil {
			continue
		}
		pct := 0.0
		if w.pct != nil && !w.expired {
			pct = *w.pct
		}
		if w.peak != nil {
			pct = max(pct, w.peak.Pct)
		}
		if pct >= float64(cfgInt(s, w.key)) {
			return fmt.Sprintf("usage: %s at %.0f%% (cap %s%%)", w.name, pct, s.Cfg(w.key))
		}
	}
	return ""
}

// DispatchBlock says why no new run may start now ("" = it may). Active runs are never stopped by these caps.
func (c *Caps) DispatchBlock(s Store, project string) string {
	c.Probe = false
	if c.runError != nil {
		return c.runError.Error()
	}
	if why := c.daily.block(); why != "" {
		return why
	}
	if why := c.UsageUnknown(s); why != "" {
		if c.probeAllowed(s) {
			c.Probe = true // one run may start; it renders a status line and so refreshes the reading
		} else {
			return "usage unknown: " + why
		}
	}
	if why := c.quotaBlock(s); why != "" {
		return why
	}
	// with placement, Start applies the floor when the pick is local; a probe always runs here, so it is applied now
	if c.MemMB >= 0 && c.MemMB < c.MemMin && (!placementOn(s) || c.Probe) {
		return fmt.Sprintf("memory: %d MB available, floor %d MB", c.MemMB, c.MemMin)
	}
	if c.HasWeek && c.WeekUSD >= c.WeekCap {
		return fmt.Sprintf("budget: $%.2f in 7 days reached weekly_budget_usd $%.2f", c.WeekUSD, c.WeekCap)
	}
	if c.HasDay && project != "" && c.TodayUSD[project] >= c.DayCap {
		return fmt.Sprintf("budget: project %s spent $%.2f today, project_daily_budget_usd $%.2f", project, c.TodayUSD[project], c.DayCap)
	}
	return ""
}

// Header is the one-line cap summary of `hivemill report`.
func (c Caps) Header(s Store) string {
	pct := func(p *float64) string {
		if p == nil {
			return "n/a"
		}
		return fmt.Sprintf("%.0f%%", *p)
	}
	usage := fmt.Sprintf("usage 5h %s / 7d %s (caps %s%%/%s%%", pct(c.Usage.FiveHour), pct(c.Usage.SevenDay), s.Cfg("max_five_hour_pct"),
		s.Cfg("max_seven_day_pct"))
	if why := c.UsageUnknown(s); why != "" {
		usage += ", UNKNOWN: " + why + "; dispatch held"
	}
	usage += ")"
	if why := c.quotaBlock(s); why != "" {
		usage += ", dispatch held by " + why
	}
	if c.daily.limit > 0 {
		if c.daily.Ready {
			usage += fmt.Sprintf(", daily usage %.1f / %.1f percentage points", c.daily.points(), c.daily.limit)
		} else {
			usage += ", daily usage: waiting for baseline"
		}
	}
	if c.daily.problem != "" {
		usage += ", daily usage: " + c.daily.problem
	}
	today := 0.0
	for _, v := range c.TodayUSD {
		today += v
	}
	day := fmt.Sprintf("today $%.2f", today)
	if c.HasDay {
		day += fmt.Sprintf(" (cap $%.2f per project)", c.DayCap)
	}
	week := fmt.Sprintf("7d $%.2f", c.WeekUSD)
	if c.HasWeek {
		week += fmt.Sprintf(" of $%.2f", c.WeekCap)
	}
	mem := "unknown"
	if c.MemMB >= 0 {
		mem = fmt.Sprintf("%.1f GB", float64(c.MemMB)/1024)
	}
	return fmt.Sprintf("%s, %s, %s, task cap $%s, mem %s free (floor %.1f GB)", usage, day, week, s.Cfg("task_budget_usd"),
		mem, float64(c.MemMin)/1024)
}

// taskSpend is the estimated spend of every recorded session of a task, including earlier attempts, split by role:
// Judge is the judge's (and a reviewer's) sessions, which have their own limit (judge_budget_usd); Coding is every other
// session, which counts against the task's limit (taskLimit). These are transcript costs at model prices, not an
// invoice total. err is set when the session history cannot be read.
type taskSpend struct {
	Coding, Judge float64
	err           error
}

// judgeSession: a session of the review layer, whose cost is not the task's coding spend (report.go splits the same way).
func judgeSession(role string) bool { return role == "judge" || role == "reviewer" || role == "review" }

func (r *Runner) taskSpendOf(task string) taskSpend {
	sess, err := r.Store.Sessions(task)
	if err != nil {
		return taskSpend{err: err}
	}
	ids := make([]string, 0, len(sess))
	judge := map[string]bool{}
	for _, s := range sess {
		ids = append(ids, s.SID)
		judge[s.SID] = judgeSession(s.Role)
	}
	var sp taskSpend
	for sid, v := range SessionCosts(r.Env.UserHome, ids) {
		if judge[sid] {
			sp.Judge += v
		} else {
			sp.Coding += v
		}
	}
	return sp
}

// taskBudgetReason checks combined spend before the coding-only cap.
func (r *Runner) taskBudgetReason(task string) string {
	if why := r.totalBudgetReason(task); why != "" {
		return why
	}
	limit, own, ok := r.taskLimit(task)
	if !ok {
		return ""
	}
	return codingBudgetReason(r.taskSpendOf(task), limit, own)
}

func codingBudgetReason(sp taskSpend, limit float64, own *TaskBudget) string {
	if sp.err != nil {
		return "budget: cannot read the task's session history: " + sp.err.Error()
	}
	if sp.Coding <= limit {
		return ""
	}
	source := "task_budget_usd"
	if own != nil {
		source = "the task's own budget"
	}
	return fmt.Sprintf("budget: task sessions across attempts cost an estimated $%.2f, over %s $%.2f (judge sessions not counted)",
		sp.Coding, source, limit)
}

// overBudget stops a task that exceeded its cumulative budget across attempts. The runner checks it on every pass of an
// active run, so a session is stopped mid-run once the task's coding spend passes its limit (taskLimit): a run in working
// has its branch pushed first (the work stays on the branch and its PR), then the session is stopped and the run fails
// "budget". A run past working is not pushed: its PR holds the head the gate and the judge read. Under the limit, the
// session is warned once at each budget_warn_pct (budgetWarn).
func (r *Runner) overBudget(run *Run) bool {
	if why, waiting := r.totalBudgetCheck(run.Task, run); waiting || r.failTotalBudget(run, why) {
		return true
	}
	limit, own, ok := r.taskLimit(run.Task)
	if !ok {
		return false
	}
	sp := r.taskSpendOf(run.Task)
	why := codingBudgetReason(sp, limit, own)
	if why == "" {
		r.budgetWarn(run, sp.Coding, limit)
		return false
	}
	if run.State == Working {
		why = stopReason(why, r.pushRunBranch(run))
	}
	// one automatic extension when the work is saved in an open PR (budget_extend.go); the retry follows the step
	extended, noExt := r.autoExtension(run, limit)
	if noExt != "" {
		why += "; " + noExt
	}
	if run.Eval {
		r.closeSessions(run) // fail saves, then closes the sessions of a non-eval run itself
	}
	r.fail(run, why)
	if extended > 0 {
		if err := r.autoExtendBudget(run, limit, extended); err != nil {
			r.printf("%s: automatic budget extension: %v\n", run.Task, err)
		}
	}
	return true
}

// UsageUnknown says why the usage reading cannot be trusted ("" = it can). The gate fails closed: no reading, a reading
// older than usage_max_age_s, an empty 7-day field, or an empty 5-hour field (unless usage_require_5h is off) holds
// new runs.
func (c Caps) UsageUnknown(s Store) string {
	u := c.Usage
	if why := UsageStale(u, s); why != "" {
		return why
	}
	switch {
	case c.expiredWeek || c.expiredShort:
		return "waiting for a reading after the quota reset"
	case u.SevenDay == nil:
		return "the 7-day field is empty"
	case u.FiveHour == nil && s.Cfg("usage_require_5h") != "off":
		return "the 5-hour field is empty (the API reports no 5-hour window; usage_require_5h=off accepts that)"
	}
	return ""
}

// UsageStale is the age half of UsageUnknown: why a reading is too old (or undated, or absent) to trust ("" = fresh).
// The spawn gate and every console meter take freshness from here.
func UsageStale(u Usage, s Store) string {
	switch {
	case !u.Found:
		return "no usage reading (~/.claude/usage-limits.json is missing or unreadable)"
	case u.AgeS < 0:
		return "the usage reading has no updated_at"
	case u.AgeS > cfgInt(s, "usage_max_age_s"):
		return fmt.Sprintf("the usage reading is %ds old (usage_max_age_s %s)", u.AgeS, s.Cfg("usage_max_age_s"))
	}
	return ""
}

// probeAllowed: the reading exists but is stale, no run is active, and its last values were under the caps. Then
// exactly one run may start (the effective max_concurrent is 1 until a fresh reading arrives), because only a running
// session refreshes the reading. A missing reading, an over-cap last reading or an empty required field stays closed.
func (c Caps) probeAllowed(s Store) bool {
	u := c.Usage
	if !u.Found || u.AgeS <= cfgInt(s, "usage_max_age_s") || c.Active > 0 || u.SevenDay == nil ||
		c.quotaBlock(s) != "" {
		return false
	}
	if u.FiveHour == nil {
		return s.Cfg("usage_require_5h") == "off"
	}
	return true
}

// UsageHopeless: dispatch is held on usage and waiting will not help: no reading has ever existed, or the last
// reading is over a cap.
func (c Caps) UsageHopeless(s Store) bool {
	u := c.Usage
	if !u.Found {
		return true
	}
	return c.quotaBlock(s) != ""
}
