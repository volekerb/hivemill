package main

import (
	"fmt"
	"io"
	"strings"

	"factory/go/internal/hm"
)

// The commands a boss proposal (`hivemill ask add --action`) may carry, and how an approved one runs
// (hm/owner_approval.go). A proposal carries only an owner-only command that the owner may approve in plain words:
// a task budget above boss_budget_max_usd, a merge of a hold only the owner settles, a project's gate or required
// checks, a reserved config key, resume, a requeue of a cancelled task, a standing approval, a gate retry the boss
// already used at this head and the acceptance change of a task that has a run (the new criteria inline, so the owner
// approves exactly the text the question carries). Public releases ("release build N"), the guard and deny keys, the weekly usage halt and
// what the boss decides itself are never one.

// actionNoOverride are reserved config keys no proposal sets: the usage halt has no override, and the guard, merge-rule
// and alert keys stay with the owner's own command.
var actionNoOverride = map[string]bool{
	"max_seven_day_pct": true, "max_five_hour_pct": true, "usage_max_age_s": true, "usage_require_5h": true,
	"t3_auto_merge": true, "alert_cmd": true,
}

// actionWhy says why args is not a command a proposal may carry ("" = it may).
func actionWhy(r *hm.Runner, args []string) string {
	arg := func(i int) string {
		if len(args) > i {
			return args[i]
		}
		return ""
	}
	switch {
	case arg(0) == "release":
		return "a public release needs the owner's own words \"release build N\": it is never a proposal"
	case arg(0) == "merge" && len(args) == 2 && taskRe.MatchString(arg(1)):
		return r.MergeActionWhy(strings.ToUpper(arg(1)))
	case arg(0) == "gate" && arg(1) == "retry" && len(args) == 3 && taskRe.MatchString(arg(2)):
		return r.GateRetryActionWhy(strings.ToUpper(arg(2)))
	case arg(0) == "task" && arg(1) == "budget" && len(args) == 4 && taskRe.MatchString(arg(2)):
		usd, err := parseUSD(arg(3))
		if err != nil {
			return fmt.Sprintf("%q is not an amount", arg(3))
		}
		if r.BossBudgetWhy("", fmt.Sprint(usd)) == "" {
			return "up to boss_budget_max_usd a task budget is your own decision: `hivemill task budget " + strings.ToUpper(arg(2)) + " " + arg(3) + " --reason 'WHY'`"
		}
		if err := r.TaskBudgetRaise(strings.ToUpper(arg(2)), usd); err != nil {
			return err.Error()
		}
		return ""
	case arg(0) == "task" && arg(1) == "requeue" && len(args) == 3 && taskRe.MatchString(arg(2)):
		if t, err := r.Store.Task(strings.ToUpper(arg(2))); err != nil || t == nil || t.Status != "cancelled" {
			return "only the requeue of a cancelled task is the owner's; retry or requeue others yourself"
		}
		return ""
	case arg(0) == "task" && arg(1) == "update" && len(args) >= 4 && taskRe.MatchString(arg(2)) && setsAcceptance(args[3:]):
		if !inlineAcceptance(args[3:]) {
			return "a proposed acceptance change carries the new criteria inline and nothing else: `task update T --acceptance 'CRITERIA'` (no --acceptance-file: a file can change after the owner reads the question)"
		}
		if run, err := r.Store.Run(strings.ToUpper(arg(2))); err == nil && run == nil {
			return strings.ToUpper(arg(2)) + " has no run: change its acceptance yourself"
		}
		return ""
	case arg(0) == "project" && arg(1) == "gate" && len(args) >= 4:
		return ""
	case arg(0) == "project" && arg(1) == "checks" && len(args) >= 4:
		if _, _, parsed := parseChecksArgs(args[3:]); !parsed {
			return "usage: project checks ID --check CMD [--check CMD]... | --clear"
		}
		return ""
	case arg(0) == "config" && len(args) == 3:
		key := arg(1)
		_, factory := hm.FactoryKeys[key]
		switch {
		case !hm.BossConfigReserved(key):
			return "config " + key + " is not owner-reserved: set it yourself"
		case strings.Contains(key, "guard") || factory || actionNoOverride[key]:
			return "config " + key + " is never a proposal: the guard and factory keys, the usage halt (no override), t3_auto_merge and alert_cmd stay with the owner's own command"
		case key == "task_budget_usd" && r.BossBudgetWhy(key, arg(2)) == "":
			return "up to boss_budget_max_usd task_budget_usd is your own decision: `hivemill config task_budget_usd " + arg(2) + " --reason 'WHY'`"
		}
		return ""
	case arg(0) == "resume" && (len(args) == 1 || (len(args) == 3 && arg(1) == "--project")):
		return ""
	case arg(0) == "goal" && arg(1) == "approve" && len(args) == 4 && goalRe.MatchString(arg(2)) && strings.HasPrefix(arg(3), "--tasks="),
		arg(0) == "goal" && arg(1) == "approve" && len(args) == 5 && goalRe.MatchString(arg(2)) && arg(3) == "--tasks":
		return ""
	}
	return "not an owner-only command a proposal may carry: one of `task budget T USD` (above boss_budget_max_usd), `merge T` (a hold only the owner settles), " +
		"`project gate P ...`, `project checks P ...`, `config KEY VALUE` (a reserved key), `resume [--project P]`, `task requeue T` (a cancelled task), " +
		"`goal approve G-N --tasks T-1,T-2`, `gate retry T` (after your own retry at this head) or `task update T --acceptance 'CRITERIA'` (a task with a run)"
}

// inlineAcceptance reports whether the flags of a proposed `task update T` are exactly the new criteria given inline:
// --acceptance TEXT or --acceptance=TEXT, in either dash spelling, and no other flag.
func inlineAcceptance(flags []string) bool {
	switch len(flags) {
	case 1:
		return strings.HasPrefix(flags[0], "--acceptance=") || strings.HasPrefix(flags[0], "-acceptance=")
	case 2:
		return (flags[0] == "--acceptance" || flags[0] == "-acceptance") && strings.TrimSpace(flags[1]) != ""
	}
	return false
}

// runAction runs an approved proposal's command in this process with the owner's authority (r.OwnerApproved), never
// through the stable binary, after checking it again: what changed since the question was asked counts.
func runAction(r *hm.Runner, args []string, stdout, stderr io.Writer) error {
	if why := actionWhy(r, args); why != "" {
		return fmt.Errorf("%w: %s", hm.ErrRefused, why)
	}
	code := 0
	switch args[0] {
	case "merge":
		run, err := r.OwnerMergeTask(strings.ToUpper(args[1]))
		if run != nil {
			fmt.Fprintf(stdout, "%s: %s %s\n", run.Task, run.State, run.MergeHold)
		}
		return err
	case "gate":
		return r.RetryGate(strings.ToUpper(args[2]))
	case "resume":
		if len(args) == 1 {
			if err := r.SetDrain(false); err != nil {
				return err
			}
			fmt.Fprintln(stdout, "drain off: new runs may start")
			return nil
		}
		if err := r.SetProjectDrain(args[2], false); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "project %s: drain off\n", args[2])
		return nil
	case "task":
		code = cmdTask(r, args[1:], nil, stdout, stderr)
	case "project":
		code = cmdProject(r, args[1:], stdout, stderr)
	case "config":
		code = cmdConfig(r, args[1:], stdout, stderr)
	case "goal":
		code = cmdGoal(r, append(append([]string{}, args[1:]...), "--words", r.OwnerApproved.Message), nil, stdout, stderr)
	default:
		return fmt.Errorf("%w: %s cannot run as an approved proposal", hm.ErrRefused, args[0])
	}
	if code != 0 {
		return fmt.Errorf("exit %d", code)
	}
	return nil
}
