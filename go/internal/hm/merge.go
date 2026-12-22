package hm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/citools/risktier"
)

// MergeInput is everything the merge decision reads. Merge decides from it alone (fixtures: testdata/merge_cases.json).
type MergeInput struct {
	PRState        string   `json:"pr_state"` // OPEN | MERGED | CLOSED
	Draft          bool     `json:"draft"`
	Mergeable      string   `json:"mergeable"` // MERGEABLE | CONFLICTING | UNKNOWN
	Head           string   `json:"head"`
	LaneVerdict    string   `json:"lane_verdict"` // newest task-judge verdict on Head: pass | fail | ""
	CI             string   `json:"ci"`           // green | red | pending
	MissingChecks  []string `json:"missing_checks"`
	Required       []string `json:"required_checks,omitempty"`
	Tier           string   `json:"tier"` // T0..T3, "" = cannot classify
	Behind         bool     `json:"behind"`
	MergeClean     bool     `json:"merge_clean"`
	BehindOK       bool     `json:"behind_ok"` // stale_policy behind_ok holds: merge behind main without a refresh (docs/stale-policy.md)
	Frozen         bool     `json:"frozen"`
	RedMain        bool     `json:"red_main"`
	FixTask        bool     `json:"fix_task"`          // this task is the named red-main fix task
	MainCI         bool     `json:"main_ci,omitempty"` // the red-main record is from gate_cmd on main
	MainRun        string   `json:"main_run"`          // newest main push run for main's head: green | red | pending | none | unknown
	IdentityOK     bool     `json:"identity_ok"`
	PublicTextOK   bool     `json:"public_text_ok"`
	PublicTextNote string   `json:"public_text_note,omitempty"`
	Train          bool     `json:"train,omitempty"`         // this merge may go out while main's push run is pending
	Files          []string `json:"files,omitempty"`         // the files the PR changes, for the merge train
	TierApproved   bool     `json:"tier_approved,omitempty"` // the owner approved the tier hold of this head
	T3Auto         bool     `json:"t3_auto,omitempty"`       // t3_auto_merge is on and the task has no manual: criterion
	StaleGate      bool     `json:"stale_gate,omitempty"`    // the task text changed after the gate (staleGate)
	Unrerun        []int    `json:"unrerun,omitempty"`       // cmd:/test: criteria with no passing gate rerun on Head
	FactoryDraft   bool     `json:"factory_draft,omitempty"` // the draft PR was opened by the factory for this run (prOpenedByRun)
	Unreleased     bool     `json:"unreleased,omitempty"`    // a keep-draft task whose Head no external handoff covers
	Standing       int64    `json:"standing,omitempty"`      // the owner's standing approval that covers the tier hold of this head

	standing *StandingApproval // the record Standing names
}

// MergeDecision is what to do now.
type MergeDecision struct {
	Action string `json:"action"` // merge | done | hold | refresh | resume | rejudge | ready | handoff | block
	Why    string `json:"why"`
}

// MaxMechTier is the highest risk tier the runner merges on Decide alone. T3 above it merges without the owner only
// with MergeInput.T3Auto, and then only past Check's hard limits (merguard.go).
const MaxMechTier = "T2"

// Decide reproduces the safety checks of the old mechanical merger: open, not draft, not frozen, a judge MERGE on this
// exact head on an unchanged task with a gate rerun of every cmd:/test: criterion, no conflict, fresh against main, green and complete checks, tier at most T2, main not red (unless this is
// the fix task), main's own push run finished green (or the merge train allows a pending one), noreply identity and clean
// public text. T3Auto, an owner approval of the tier hold or a standing approval lets T3 through (Check's hard limits
// still apply).
func Decide(in MergeInput) MergeDecision {
	switch {
	case in.PRState == "MERGED":
		return MergeDecision{"done", "the PR is merged"}
	case in.PRState != "OPEN":
		return MergeDecision{"block", "the PR is " + strings.ToLower(in.PRState)}
	case in.Unreleased && in.Draft:
		return MergeDecision{"hold", draftHold + " until an external handoff (`hivemill run handoff`)"}
	case in.Unreleased:
		return MergeDecision{"handoff", "no external handoff covers this head of a keep-draft task"}
	case in.Draft:
		return decideDraft(in)
	case in.Frozen:
		return MergeDecision{"block", "the repo is frozen (frozen_repos)"}
	case in.LaneVerdict == "fail":
		return MergeDecision{"block", "the judge rejected this head"}
	case in.LaneVerdict != "pass":
		return MergeDecision{"rejudge", fmt.Sprintf("no judge MERGE on head %.8s (the head moved after the verdict)", in.Head)}
	case in.StaleGate:
		return MergeDecision{"resume", staleGateWhy}
	case in.Mergeable == "CONFLICTING" || (in.Behind && !in.MergeClean):
		return MergeDecision{"resume", conflictWhy}
	case in.CI == "red":
		return MergeDecision{"resume", ciRed}
	case len(in.Unrerun) > 0:
		return MergeDecision{"resume", unrerunWhy(in.Unrerun)}
	case in.CI != "green":
		// before a refresh: a refresh restarts CI and cancels the run in flight, so a PR behind a fast-moving main never
		// finished CI (2026-11-26). Refresh once the current head is green, then CI runs once on the combined tree.
		return MergeDecision{"hold", ciPending}
	case in.Behind && !in.BehindOK && in.RedMain && !in.FixTask:
		// a red main merges nothing, so a refresh now only spends a CI run and one of merge_refresh_max: every direct
		// push to main refreshed all waiters again while main stayed red for 25 h (2026-12-09); hold as below instead
		return redMainHold(in)
	case in.Behind && !in.BehindOK:
		return MergeDecision{"refresh", "the head does not contain the base branch; a merge of it is clean"}
	case len(in.MissingChecks) > 0:
		return MergeDecision{"hold", "required checks missing: " + strings.Join(in.MissingChecks, ", ")}
	case in.Tier == "":
		return MergeDecision{"block", "the risk tier cannot be decided; the owner merges"}
	case tierAbove(in.Tier, MaxMechTier) && !(in.Tier == "T3" && (in.T3Auto || in.TierApproved || in.Standing != 0)):
		return MergeDecision{"block", "tier " + in.Tier + " is above " + MaxMechTier + "; the owner merges"}
	case in.RedMain && !in.FixTask:
		return redMainHold(in)
	case (in.MainRun == "pending" && !in.Train) || in.MainRun == "unknown":
		return MergeDecision{"hold", "main's push run for its head is " + in.MainRun}
	case in.MainRun == "red" && !in.FixTask:
		return MergeDecision{"hold", "main's push run for its head failed"}
	case !in.IdentityOK:
		return MergeDecision{"block", "a commit is not authored and committed with the configured noreply_email"}
	case !in.PublicTextOK:
		return MergeDecision{"block", "public text: " + in.PublicTextNote}
	}
	return MergeDecision{"merge", "all checks pass"}
}

// draftHold starts the why of a draft PR's hold; Merge holds the run with an owner question on it.
const draftHold = "the PR is a draft"

// decideDraft is the decision on a draft PR: never a merge and never a failure. A draft the factory opened for this run
// that passes every other merge check is marked ready (gh pr ready), and the next pass decides again from fresh PR
// data. Any other draft (not the factory's, or a gate or judge that did not pass) holds for the owner.
func decideDraft(in MergeInput) MergeDecision {
	ready := in
	ready.Draft = false
	d := Decide(ready)
	switch {
	case in.FactoryDraft && d.Action == "merge":
		return MergeDecision{"ready", "the PR is a draft the factory opened and every merge check passes: mark it ready"}
	case !in.FactoryDraft:
		return MergeDecision{"hold", draftHold + " the factory did not open; mark it ready or merge it by hand"}
	}
	return MergeDecision{"hold", draftHold + " and not ready to merge: " + d.Why}
}

func tierAbove(t, max string) bool { return t > max } // T0 < T1 < T2 < T3 sorts as text

// gatherMerge reads the PR, git and GitHub state for Decide.
func (r *Runner) gatherMerge(run *Run) (MergeInput, *PR, error) {
	in := MergeInput{}
	pr, err := r.prView(run)
	if err != nil {
		return in, nil, err
	}
	in.PRState, in.Draft, in.Mergeable, in.Head = pr.State, pr.IsDraft, pr.Mergeable, pr.HeadRefOid
	if pr.State != "OPEN" {
		return in, pr, nil
	}
	in.FactoryDraft = pr.IsDraft && r.prOpenedByRun(run, pr)
	in.LaneVerdict, _, _ = r.Store.LaneVerdict(run.Task, pr.HeadRefOid)
	none, err := r.ciMode(run.Project)
	if err != nil {
		return in, nil, err
	}
	if none {
		cmd, limit, e := r.readPRGate(run.Project)
		if e != nil {
			return in, nil, e
		}
		in.CI = "pending"
		if run.LocalCI.matches(pr.HeadRefOid, cmd, limit) || run.LocalCI.blocked(pr.HeadRefOid) {
			in.CI, _ = run.LocalCI.verdict(pr.HeadRefOid)
		} // read only: a changed command is pending; Merge requests its new job
	} else {
		in.CI, _ = CIVerdict(pr.Checks)
		in.Required, in.MissingChecks = r.missingChecks(run.Task, pr.Checks) // required checks are PR checks
	}
	t, _ := r.Store.Task(run.Task)
	slug := strings.ToLower(run.Repo)
	for _, f := range csv(r.Store.FactoryCfg("frozen_repos")) {
		in.Frozen = in.Frozen || strings.EqualFold(f, slug)
	}
	if st, red := r.Store.RedMain(slug); red && r.Store.FactoryCfg("red_main_freeze") == "1" {
		in.RedMain = true
		in.FixTask = fmt.Sprint(st["task"]) == run.Task
		in.MainCI = st["by"] == mainCIBy || st["main_failures"] != nil
	}
	wt, base := run.coordWT(), run.Base
	r.Tools.Git(wt, "fetch", "-q", "origin", base)
	_, local, _ := r.Tools.Git(wt, "rev-parse", "HEAD")
	if local != pr.HeadRefOid {
		r.Tools.Git(wt, "fetch", "-q", "origin", run.Branch)
		r.Tools.Git(wt, "checkout", "-q", "-B", run.Branch, pr.HeadRefOid)
	}
	if rc, _, _ := r.Tools.Git(wt, "merge-base", "--is-ancestor", "origin/"+base, pr.HeadRefOid); rc != 0 {
		in.Behind = true
		rc, _, _ := r.Tools.Git(wt, "merge-tree", "--write-tree", "origin/"+base, pr.HeadRefOid)
		in.MergeClean = rc == 0
		if in.MergeClean && pr.Mergeable == "MERGEABLE" {
			in.BehindOK = r.behindOK(run.Repo, wt, base, pr.HeadRefOid)
		}
	}
	in.TierApproved = run.TierApproved != "" && run.TierApproved == pr.HeadRefOid
	if t != nil {
		in.StaleGate = staleGate(run, t)
		if keepsDraft(t) && !run.Eval {
			ok, err := r.released(run, pr.HeadRefOid)
			if err != nil {
				return in, nil, err
			}
			in.Unreleased, in.FactoryDraft = !ok, false // the runner never marks such a draft ready on its own
		}
		if in.Unrerun, err = r.unrerun(run, Criteria(t.Acceptance), pr.HeadRefOid); err != nil {
			return in, nil, err
		}
		in.Tier = r.tierOf(t.Project, wt, base, pr.HeadRefOid)
		auto, err := r.Store.CfgErr("t3_auto_merge")
		in.T3Auto = err == nil && auto == "on" // an unreadable config holds the PR
		for _, c := range Criteria(t.Acceptance) {
			in.T3Auto = in.T3Auto && c.Kind != "manual" // a manual: criterion is the owner's to check
		}
	}
	if rc, out, _ := r.Tools.Git(wt, "diff", "--name-only", "--no-renames", "origin/"+base+"..."+pr.HeadRefOid); rc == 0 {
		in.Files = strings.Fields(out)
		// a T3 tier hold the owner's standing approval covers: listed task, judge MERGE on this head, own diff in FILES
		if in.Tier == "T3" && !in.T3Auto && !in.TierApproved {
			if sa := r.standingCovers(t, in.LaneVerdict, in.Files); sa != nil {
				in.Standing, in.standing = sa.ID, sa
			}
		}
	}
	_, mainHead, _ := r.Tools.Git(wt, "rev-parse", "origin/"+base)
	in.MainRun, in.Train = r.trainState(run.Repo, base, strings.TrimSpace(mainHead), r.mainRun(slug, wt, base), in.Files)
	rc, logs, _ := r.Tools.Git(wt, "log", "--format=%ae%x09%ce", "origin/"+base+".."+pr.HeadRefOid)
	if rc != 0 {
		return in, pr, fmt.Errorf("cannot read commit identities (git log exit %d)", rc)
	}
	in.IdentityOK = true
	for _, ln := range strings.Split(strings.TrimSpace(logs), "\n") {
		if ln == "" {
			continue // a range with no commits has no identities to check
		}
		f := strings.Split(ln, "\t")
		if len(f) != 2 {
			return in, pr, fmt.Errorf("cannot read commit identities: malformed git log record")
		}
		if !r.isNoreply(f[0]) || !r.isNoreply(f[1]) {
			in.IdentityOK = false
		}
	}
	in.PublicTextOK, in.PublicTextNote = r.publicText(run.Repo, wt, base, pr)
	return in, pr, nil
}

func (r *Runner) projectRequired(project string) string {
	if s, ok := r.Store.(*SQLite); ok {
		var v string
		_ = s.db.QueryRow(`SELECT required_checks FROM projects WHERE id=?`, project).Scan(&v)
		return v
	}
	return ""
}

func (r *Runner) tierOf(project, wt, base, head string) string {
	rules, _, err := r.TierRules(project)
	if err != nil {
		return "" // cannot decide: Decide blocks, never merges
	}
	tier, _, err := risktier.ClassifyRange(wt, "origin/"+base, head, rules)
	if err != nil {
		return ""
	}
	return tier
}

// mainRun is the newest tests.yml push run on main for main's current head: green, red, pending, none (no such
// workflow in the repo) or unknown (gh failed).
func (r *Runner) mainRun(slug, wt, base string) string {
	_, head, _ := r.Tools.Git(wt, "rev-parse", "origin/"+base)
	if r.poll != nil {
		b := r.poll.bases[baseKey(slug, base)]
		if b == nil {
			return "unknown"
		}
		head = strings.TrimSpace(head)
		state := b.mainState(head)
		// "pending" with no run for the head, or only a cancelled one: a disabled tests.yml will never add another
		if s := b.pushState(head); state == "pending" && (s == "" || s == "cancelled") && r.poll.testsOff(r.Tools, slug) {
			return "none"
		}
		return state
	}
	rc, out, errs := r.Tools.GH("", "run", "list", "-R", slug, "--workflow", "tests.yml", "--branch", base, "--event", "push",
		"--limit", "10", "--json", "status,conclusion,headSha")
	if rc != 0 {
		if strings.Contains(strings.ToLower(errs), "not found") {
			return "none"
		}
		return "unknown"
	}
	var runs []struct{ Status, Conclusion, HeadSha string }
	if json.Unmarshal([]byte(out), &runs) != nil {
		return "unknown"
	}
	for _, x := range runs {
		if x.HeadSha != head {
			continue
		}
		if x.Status != "completed" {
			return "pending"
		}
		if x.Conclusion == "success" {
			return "green"
		}
		if x.Conclusion == "cancelled" || x.Conclusion == "skipped" {
			continue
		}
		return "red"
	}
	if len(runs) == 0 {
		return "none"
	}
	// No run for main's head while tests.yml is switched off (gh workflow disable, as during the 2026-11-26 local-CI
	// period): nothing will ever run, so it counts as a repo without the workflow, not as pending forever.
	if workflowDisabled(r.Tools, slug, "tests.yml") {
		return "none"
	}
	return "pending"
}

// workflowDisabled reports whether the repo's workflow is disabled (disabled_manually or disabled_inactivity).
// Any error answers false: an unknown state keeps the old "pending" behaviour.
func workflowDisabled(t Tools, slug, file string) bool {
	rc, out, _ := t.GH("", "api", "repos/"+slug+"/actions/workflows/"+file, "--jq", ".state")
	return rc == 0 && strings.HasPrefix(strings.TrimSpace(out), "disabled")
}

// approvalWait is the hold of an approved run whose approval could not be checked on this pass; the next pass checks it
// once more before the owner is asked again.
const approvalWait = "hold: cannot check the owner's approval yet: "

// Merge is one merge attempt of a run in state merging.
func (r *Runner) Merge(run *Run) {
	defer func() {
		if run.State != Merging && run.State != Gated {
			r.endCIWait(run) // `hivemill merge T` has no Advance around it to close the wait's alert
		}
	}()
	if run.Eval {
		run.MergeHold = "eval run: never merged"
		r.fail(run, "eval run reached the merge step: refused, eval runs are never merged")
		return
	}
	prev := run.MergeHold // the last pass's hold: a failure that repeats is not passing
	in, pr, err := r.gatherMerge(run)
	if err != nil {
		run.MergeHold = err.Error()
		return
	}
	run.pr, run.prRead = pr, true
	if pr.State == "OPEN" && r.stopOverruled(run, in.Head, nil) { // a later answer took the approval back
		return
	}
	if pr.State == "OPEN" && r.blockMissingRequiredChecks(run, in.Head) {
		return
	}
	if in.StaleGate && r.invalidateStaleGate(run) { // `hivemill merge T` has no Advance around it
		return
	}
	// an approved tier hold (the owner's answer or merge command) follows a head that only merged the base in (T-2283):
	// a refresh makes a new head every time main moves, and the same change is not asked about twice
	// only a head the judge passed takes it: one without a verdict is judged first, and a rejected one stays rejected
	if run.TierApproved != "" && pr.State == "OPEN" && !in.TierApproved && in.LaneVerdict == "pass" {
		ok, err := r.mainMergeOnly(run, run.TierApproved, in.Head)
		const compareWait = "cannot compare the head with the approved one: "
		if err != nil && !strings.HasPrefix(prev, compareWait) { // a passing git failure: compare once more
			run.MergeHold = compareWait + err.Error()
			return
		} // twice in a row: decide without the approval, so a tier hold goes back to the owner
		if ok {
			_ = r.Log.Emit("run.approved", run, Event{Data: map[string]any{"head": in.Head, "pr": run.PRURL, "approved_head": run.TierApproved, "why": "tier hold carried over: main merge only"}})
			run.TierApproved, in.TierApproved = in.Head, true
			if r.stopOverruled(run, in.Head, nil) { // the carried approval counts at this head only now
				return
			}
		}
	}
	// at the refresh limit a clean head merges behind main instead of refreshing again (never a hold for the owner)
	limitMerge := r.mergeBehindAtLimit(run, &in)
	d := Decide(in)
	if limitMerge && d.Action == "merge" {
		_ = r.Log.Emit("run.refresh_limit_merge", run, Event{Data: map[string]any{"head": in.Head, "pr": run.PRURL, "refreshes": run.Refreshes}})
	}
	run.MergeHold = d.Action + ": " + d.Why
	run.mergeStage = mergeStageOf(in, d)
	if in.Unreleased && pr.State == "OPEN" { // no CI, refresh or question about a head nobody released
		r.parkHandoff(run, in.Head)
		return
	}
	if pr.State == "OPEN" && r.ciNone(run.Project) {
		if d.Why == ciPending {
			// a new head (a refresh, a revert): run gate_cmd now and decide on the next pass from fresh PR data
			if err := r.localCI(run, in.Head); err != nil {
				run.MergeHold = err.Error()
				r.localCIWaits(run, in.Head, time.Now())
				return
			}
		}
		if run.LocalCI != nil && run.LocalCI.Head == in.Head {
			r.endCIWait(run) // the result is in, whoever read it
		}
		r.postLocalCI(run)
		if run.LocalCI.blocked(in.Head) {
			r.holdGateTimeout(run)
			return
		}
		if d.Why == ciPending {
			return
		}
	}
	// before the T3 limits: a flaky red is re-run, and only a red that stays sends a T3 run to the owner
	if d.Action == "resume" && d.Why == ciRed && !r.ciNone(run.Project) {
		if _, failed := ciRows(pr.Checks); r.flakyRerun(run, in.Head, failed) {
			run.MergeHold, run.mergeStage = "re-running failed jobs that passed on "+run.Base+" in the last 24 h", flowStageCI
			return
		}
	}
	if d.Why == ciPending && !r.ciNone(run.Project) {
		r.rerunCancelled(run, pr.Checks)
	}
	// Readiness is permitted only when draft is the sole remaining obstacle,
	// including the diff-based hard limits checked outside Decide.
	guardDecision := d
	if guardDecision.Action == "ready" {
		guardDecision.Action = "merge"
	}
	mergeAllowed := guardDecision.Action == "merge"
	guarded, limits, notes, wait := r.t3Guard(run, in, guardDecision)
	if wait != "" {
		run.MergeHold = "hold: " + wait
		return
	}
	if pr.State == "OPEN" && len(limits) > 0 && run.HeldApproval != nil && r.stopOverruled(run, in.Head, limits) {
		return // before the approval carries over to a newer head
	}
	approved := false
	// a conflict alone is mechanical, not the owner's decision: the task session merges the base in (T-2416), up to
	// conflictRoundsMax times; then the owner decides. An approved held run has no live session here: it is held again,
	// and an answer resumes it through answerHeld, with its session, worktree and dispatch checks
	conflict := d == (MergeDecision{"resume", conflictWhy}) && conflictOnly(limits) && conflictRounds(run) < conflictRoundsMax &&
		run.HeldApproval == nil
	// a red CI is the coder's to fix, not the owner's decision: when no other T3 limit stands in the way (none, or all
	// approved), the task session gets the failing tail and the approval stays for the next head (T-2467)
	redResume := false
	if guarded && d == (MergeDecision{"resume", ciRed}) && len(limits) > 0 {
		var others []Limit
		for _, l := range limits {
			if !isCILimit(l) {
				others = append(others, l)
			}
		}
		if len(others) == 0 {
			redResume = true
		} else if run.HeldApproval != nil && len(others) < len(limits) {
			ok, _, err := r.limitsApproved(run, in.Head, others)
			if err != nil { // a passing failure keeps the owner's approval: the next pass checks it once more
				if !strings.HasPrefix(prev, approvalWait) {
					run.MergeHold = approvalWait + err.Error()
					return
				}
			}
			redResume = ok && err == nil
		}
	}
	if guarded {
		r.guardedEvent(run, in.Head, limits)
		if len(limits) > 0 && !conflict && !redResume {
			var retry error
			why := "the merge decision is " + d.Action + ": " + d.Why // an approval lets limits pass only on a merge
			if mergeAllowed {
				approved, why, retry = r.limitsApproved(run, in.Head, limits)
			}
			if retry != nil { // a passing failure keeps the owner's approval: the next pass checks it once more
				if !strings.HasPrefix(prev, approvalWait) {
					run.MergeHold = approvalWait + retry.Error()
					return
				}
				why = "the approval could not be checked on two passes in a row: " + retry.Error()
			}
			if !approved {
				ha := run.HeldApproval
				r.holdLimits(run, limits) // alerts the owner
				// a new approval of this head merges it when only the approval stood in the way
				r.afterApproval(run, in.Head, ha, why, false, mergeAllowed)
				return
			}
		}
	}
	if mergeAllowed {
		r.recordMergeNotes(run, in.Head, notes)
	}
	switch d.Action {
	case "done":
		if run.Car == nil { // merged by another hand; Car marks the runner's own attempt, confirmed only now
			run.OwnerMerge = ""
		}
		r.finish(run, pr)
	case "hold":
		if strings.HasPrefix(d.Why, draftHold) {
			r.holdDraft(run, d.Why)
		}
	case "ready":
		r.markReady(run, in.Head, prev)
	case "block":
		if OwnerMerges(d.Why) {
			ha := run.HeldApproval
			r.hold(run, d.Why)
			r.afterApproval(run, in.Head, ha, d.Why, true, tierHoldReason(d.Why)) // a tier approval of the new head helps
			return
		}
		r.fail(run, "merge blocked: "+d.Why)
	case "rejudge":
		// a head another hand pushed is judged anew and the approval is never carried over to it; the runner's own refresh
		// head (run.Head, or one whose push reported a failure but landed: only a main merge of the approved head) that
		// lost its carried verdict keeps the approval, which a merge carries over as usual
		if ha := run.HeldApproval; ha != nil && in.Head != run.Head {
			if ok, err := r.mainMergeOnly(run, ha.Head, in.Head); !ok {
				if err != nil && !strings.HasPrefix(prev, approvalWait) { // a passing failure: one more pass
					run.MergeHold = approvalWait + err.Error()
					return
				}
				r.retireApproval(run, in.Head, ha)
			}
		}
		run.Head, run.State, run.OwnerMerge = in.Head, Gated, ""
	case "resume":
		run.OwnerMerge = "" // new work: the owner's words were for the held head
		if conflict {
			run.History = append(run.History, fmt.Sprintf("round %d: %s", run.Round, d.Why))
			r.resume(run, mergeMainKickoff(run.Base, ""))
			return
		}
		if ha := run.HeldApproval; ha != nil && !redResume { // an approved held run gets no coding session here: the owner decides again
			r.reholdApproved(run, in.Head, ha, "it needs a fix: "+d.Why)
			return
		}
		if d.Why == ciRed && r.ciNone(run.Project) && run.LocalCI != nil {
			_, failed := run.LocalCI.verdict(in.Head)
			r.redCI(run, failed)
			return
		}
		if _, failed := ciRows(pr.Checks); redResume && len(failed) > 0 && !r.ciNone(run.Project) {
			r.ciRed(run, failed) // the failed jobs, their log tails and the round cap
			return
		}
		if redResume { // a red without a failed job row: the round cap of redCI applies all the same
			run.CIRounds++
			if run.CIRounds > cfgInt(r.Store, "ci_rounds_max") {
				r.fail(run, fmt.Sprintf("CI red %d times", run.CIRounds))
				return
			}
		}
		run.History = append(run.History, fmt.Sprintf("round %d: %s", run.Round, d.Why))
		r.resume(run, d.Why+". Fix it (`git fetch origin && git merge origin/"+run.Base+"` for a conflict), "+pushAndStop+".")
	case "refresh":
		// before the slot: a run that cannot refresh must not take it
		if r.queueSlow {
			run.MergeHold = "refresh: held while a PR waits for a CI runner over its budget"
			return
		}
		if h := r.refreshHolder(run); h != "" {
			run.MergeHold = "hold: waiting for " + h + " to merge (one refresh at a time per repo)"
			return
		}
		old := run.Head
		r.refresh(run)
		if run.HeldApproval == nil {
			return
		}
		if ha := run.HeldApproval; run.Head == old {
			// a failed push, or a failed merge that is no conflict, keeps the approval for one more try; a conflict, or the
			// same failure on the next pass, holds the run again for the owner, with no coding session
			label, _, _ := strings.Cut(run.MergeHold, ":")
			passing := strings.HasPrefix(run.MergeHold, "refresh push failed") || !r.refreshConflicts(run)
			if passing && !strings.HasPrefix(prev, label+":") {
				return
			}
			r.reholdApproved(run, old, ha, "it did not refresh onto "+run.Base+": "+run.MergeHold)
			return
		}
		// the approval stays on the old head: the merge decision carries it over once the gate passed on the new one
		_ = r.Log.Emit("run.refreshed", run, Event{Data: map[string]any{"from": old, "head": run.Head, "pr": run.PRURL, "why": "approved held run"}})
	case "merge":
		// A refreshed head may return to the worker or gate for exact-head checks. Keep other merges from
		// moving its base while those checks finish, including PRs that did not need a refresh themselves, unless
		// the merge shares no file with the refreshing run (refreshbeside.go): then the refreshed head stays fresh.
		if h := r.refreshHolder(run); h != "" {
			if hold := r.besideRefresh(run, in, h); hold != "" {
				run.MergeHold = hold
				return
			}
		}
		// kept on the run: a merge confirmed by a later pass joins the train too
		run.Car, run.Rode = &trainCar{Files: in.Files}, in.MainRun == "pending"
		if in.standing != nil && guarded && len(limits) == 0 {
			r.standingApproved(run, in.Head, in.standing)
			approved = true // the owner approved it beforehand: not a T3 merge without them
		}
		r.mergeNow(run, in.Head, guarded && !approved && run.OwnerMerge == "") // an approved hold is merged with the owner
		if run.State == Merged {
			_ = r.Store.PutRun(run) // before the next run of the pass reads the train
		}
	}
}

// readyFailed starts the merge hold of a `gh pr ready` that failed; a second failure in a row holds the run.
const readyFailed = "ready: gh pr ready failed: "

// markReady marks the factory's own draft PR ready for review. The merge itself waits for the next pass, which reads
// the PR again and runs Decide on it. A failure is retried once on the next pass, then the run is held for the owner.
func (r *Runner) markReady(run *Run, head, prev string) {
	if err := prReady(r.Tools, run.PRURL); err != nil {
		if strings.HasPrefix(prev, readyFailed) {
			r.holdDraft(run, draftHold+" the factory opened, and gh pr ready failed twice: "+err.Error())
			return
		}
		run.MergeHold = readyFailed + err.Error()
		return
	}
	run.MergeHold = "ready: marked the factory's draft PR ready; the next pass decides the merge"
	_ = r.Store.Event(r.actor(), "task", run.Task, "pr-ready", run.Repo+" "+run.Branch)
	_ = r.Log.Emit("run.pr_ready", run, Event{Data: map[string]any{"head": head, "pr": run.PRURL}})
}

// holdDraft holds a run on a draft PR for the owner, with one owner question that names the PR and why, and one alert.
// A draft never fails the task: its dependents wait on the owner instead of being stranded.
func (r *Runner) holdDraft(run *Run, why string) {
	r.hold(run, why)
	if s, err := r.sq(); err == nil {
		r.fileHeldAsk(s, run, truncate(why, 1500))
	}
	r.ownerAlert("hivemill-draft-held", fmt.Sprintf("%s is held for you: %s. PR %s", run.Task, truncate(why, 500), or(run.PRURL, "-")))
}

// redMainHold is the hold of a run that waits for main to turn green.
func redMainHold(in MergeInput) MergeDecision {
	if in.MainCI {
		return MergeDecision{"hold", "main is red; merges wait for a green gate_cmd run on main or the `hivemill redmain fix` task"}
	}
	return MergeDecision{"hold", "main is red; merges wait for a green push run"}
}

// mergeStageOf is the flow state a merge decision leaves the run in.
func mergeStageOf(in MergeInput, d MergeDecision) string {
	switch {
	case d.Why == ciPending || (d.Action == "hold" && len(in.MissingChecks) > 0 && in.CI == "green"):
		return flowStageCI
	case d.Action == "refresh":
		return FlowRefresh
	case d.Action == "hold":
		return FlowMainWait
	}
	return FlowMergeReady
}

// t3Guard runs the hard limits when a T3 merge is up for decision: Decide would merge, or sends the run back for red CI
// or a conflict (limit e: a judged T3 run goes to the owner instead). A hold on missing required checks is also looked
// at, since a PR that removes or renames the job would wait for ever: only a limit c makes that a decision. guarded is
// false when no T3 decision is due; wait names why one cannot be taken yet. Below T3 only limit f is checked, since the
// gate's own files are not sensitive paths of the tier rules.
func (r *Runner) t3Guard(run *Run, in MergeInput, d MergeDecision) (guarded bool, limits, notes []Limit, wait string) {
	if d.Action == "merge" && !tierAbove(in.Tier, MaxMechTier) {
		diff, err := r.readDiff(run.Worktree, run.Base, in.Head)
		if err != nil {
			return false, nil, nil, "the merge guard cannot read the diff: " + err.Error()
		}
		var all []Limit
		for _, l := range Check(diff, PRStatus{CI: "green", Mergeable: "MERGEABLE"}) {
			if l.Rule == "f" {
				all = append(all, l)
			}
		}
		limits, notes = splitLimits(all)
		return len(limits) > 0, limits, notes, ""
	}
	// only the session can produce a missing rerun: an owner's approval cannot, so asking for one would loop
	if len(in.Unrerun) > 0 && d == (MergeDecision{"resume", unrerunWhy(in.Unrerun)}) {
		return false, nil, nil, ""
	}
	missing := d.Action == "hold" && in.CI == "green" && len(in.MissingChecks) > 0
	// a standing approval covers a merge only: a red CI or a conflict goes back to the coder as it would without it. A
	// missing required check is guarded too, so a removed required job reaches limit c and the owner.
	standing := in.Standing != 0 && (d.Action == "merge" || missing)
	if in.Tier != "T3" || !(in.T3Auto || in.TierApproved || standing) || in.PRState != "OPEN" || in.LaneVerdict != "pass" || (d.Action != "merge" && d.Action != "resume" && !missing) {
		return false, nil, nil, ""
	}
	st := PRStatus{CI: in.CI, Mergeable: in.Mergeable, Required: in.Required}
	if in.Behind && !in.MergeClean {
		st.Mergeable = "CONFLICTING"
	}
	if d.Action == "merge" && st.Mergeable != "MERGEABLE" && st.Mergeable != "CONFLICTING" {
		return false, nil, nil, "GitHub has not decided yet whether the PR is mergeable"
	}
	// off the merge path only a definite state is a limit: pending CI and undecided mergeability just wait
	if d.Action != "merge" {
		if st.CI != "red" {
			st.CI = "green"
		}
		if st.Mergeable != "CONFLICTING" {
			st.Mergeable = "MERGEABLE"
		}
	}
	diff, err := r.readDiff(run.Worktree, run.Base, in.Head)
	if err != nil {
		return false, nil, nil, "the T3 guard cannot read the diff: " + err.Error()
	}
	limits, notes = splitLimits(Check(diff, st))
	if st.CI == "red" && r.ciNone(run.Project) && run.LocalCI != nil {
		for i, l := range limits {
			if isCILimit(l) {
				limits[i].Why = localGateWhy(run.LocalCI, in.Head)
			}
		}
	}
	if missing && !slices.ContainsFunc(limits, func(l Limit) bool { return l.Rule == "c" }) {
		return false, nil, nil, ""
	}
	return true, limits, notes, ""
}

// ciLimitPrefix starts the why of limit e's red-CI limit (Check); the local gate's wording keeps it.
const ciLimitPrefix = "CI is not all green"

// isCILimit reports the red-CI part of limit e, which the task session fixes, as against a conflict.
func isCILimit(l Limit) bool {
	return l.Rule == "e" && (strings.HasPrefix(l.Why, ciLimitPrefix) || strings.HasPrefix(l.Why, localGateLimitPrefix))
}

const localGateLimitPrefix = "local gate_cmd exit "

var failTestRe = regexp.MustCompile(`--- FAIL: (\S+)`)

// localGateWhy names the local gate's red result for limit e: its exit code and the first failing test.
func localGateWhy(c *LocalCI, head string) string {
	if c == nil || c.Head != head {
		return ciLimitPrefix + " (red)"
	}
	why := fmt.Sprintf("%s%d", localGateLimitPrefix, c.RC)
	if m := failTestRe.FindStringSubmatch(c.Tail); m != nil {
		why += ": " + truncate(m[1], 80)
	}
	return why
}

// guardedEvent records a T3 decision once per head and result, not again on each retry of a failed merge.
func (r *Runner) guardedEvent(run *Run, head string, limits []Limit) {
	list := limitList(limits)
	if key := head + " " + strings.Join(list, "; "); run.Guarded != key {
		run.Guarded = key
		_ = r.Log.Emit("merge.guarded", run, Event{Data: map[string]any{"head": head, "pr": run.PRURL, "limits": list}})
	}
}

// conflictWhy is the merge decision's why for a PR that conflicts with its base branch.
const conflictWhy = "the branch conflicts with the base branch"

// conflictLimit is the T3 hard limit of a PR that conflicts with its base (Check, rule e).
var conflictLimit = Limit{Rule: "e", Why: "the PR is not mergeable (CONFLICTING)"}

// conflictOnly reports that a merge conflict is the only T3 hard limit: the run goes back to its task session, not to
// the owner (T-2416). Every other limit, alone or next to the conflict, still holds the run for the owner.
func conflictOnly(limits []Limit) bool { return len(limits) == 1 && limits[0] == conflictLimit }

// conflictRoundsMax bounds the conflict rounds a run is sent back for before a T3 conflict holds for the owner.
const conflictRoundsMax = 3

// conflictRounds counts the rounds this run was sent back to merge its base in (the History lines of resume).
func conflictRounds(run *Run) int {
	n := 0
	for _, h := range run.History {
		if strings.HasSuffix(h, ": "+conflictWhy) {
			n++
		}
	}
	return n
}

// conflictOnlyHold reports a run held on the merge conflict alone (by an older binary, or past conflictRoundsMax): a
// non-approving answer to its question sends it back to the task session to merge the base in (answerHeld); an
// approval moves it to merging, where a conflict that remains holds it again for such an answer (Merge).
func conflictOnlyHold(hold string) bool {
	return baseHold(hold) == limitHoldPrefix+conflictLimit.String()
}

// mergeMainKickoff is the prompt that sends a conflicting PR back to its task session; note, when set, leads it.
func mergeMainKickoff(base, note string) string {
	base = or(base, "main")
	text := "The PR conflicts with " + base + ". Run `git fetch origin && git merge origin/" + base + "`, resolve the " +
		"conflicts, rerun every acceptance criterion and update .hivemill/evidence.json, then " + pushAndStop +
		". The gate and the judge run again on the new head."
	if note != "" {
		text = note + "\n\n" + text
	}
	return text
}

// holdLimits holds a T3 run for the owner: one owner question that lists the limits, and one alert.
func (r *Runner) holdLimits(run *Run, limits []Limit) {
	why := "T3 hard limits: " + strings.Join(limitList(limits), "; ")
	r.hold(run, why)
	if s, err := r.sq(); err == nil {
		r.fileHeldAsk(s, run, truncate(why, 1500))
	}
	r.ownerAlert("hivemill-t3-held", fmt.Sprintf("%s is held for you: %s. PR %s", run.Task, truncate(why, 500), run.PRURL)) // a T3 hold is rare: the owner is told at once, whoever settles it
}

// overruleWait starts the merge hold of a pass that could not look for a later answer (overruledApproval).
const overruleWait = "hold: cannot check for an answer that overrules the approval yet: "

// overruledBy is the verdict summary that takes back the pass an overruled approval recorded.
const overruledBy = "the approval of the hold was overruled: "

// noRecord says why an approval that an older binary stored without its question or time does not count.
const noRecord = "the approval of the merge has no record"

var (
	overruleNoteRe  = regexp.MustCompile(`; held again: (?:question #\d+ (?:\(answered by \S+\) overrules the approval(?: in question #\d+)?|approved the hold but no longer exists|no longer approves the hold)|` + noRecord + `)$`)
	holdApprovedRe  = regexp.MustCompile(`^the hold was approved \(question #(\d+), by (\S+)\)`)
	verdictCarryRe  = regexp.MustCompile(`^carried from (\S{1,12}): `)
	heldQuestionFor = regexp.MustCompile(`^\S+ is held for (?:you|the boss|the planner): `)
)

// baseHold is a hold without the note an overruled approval added to it (holdOverruled): the hold itself is the same.
func baseHold(hold string) string { return overruleNoteRe.ReplaceAllString(hold, "") }

// givenApproval is one approval a merge rests on: the hold it approved, when, and the question (0 = a merge command that
// had no question to answer).
type givenApproval struct {
	Ask  int64
	Ref  string
	Hold string
	At   time.Time // zero when it cannot be read: every answer then counts as later
	By   string    // who gave the merge command, "" for an answer to the question alone
	Bad  string    // why the approval does not stand by itself: its question is gone, open again or not approving now
	Open bool      // its question is open again: only an answer to it settles that
}

// kind is the kind of hold the approval covers; a merge command without a question has its own.
func (p givenApproval) kind() string {
	if p.Ask == 0 && p.Bad == "" {
		return "command"
	}
	return holdKind(p.Hold)
}

// rank is the order in which withdrawn approvals are asked for again: judge, then tier or command, then limits.
func (p givenApproval) rank() int {
	switch p.kind() {
	case judgeKind:
		return 0
	case "limits":
		return 2
	}
	return 1
}

// renews reports whether p is of no account once q is given: q approves the same kind of hold, or it is a merge command
// of the owner, who settles every hold, or one of the boss, which settles only the tier.
func (q givenApproval) renews(p givenApproval) bool {
	if q.Bad != "" {
		return false
	}
	kind := p.kind()
	return q.kind() == kind || q.By == "owner" || (q.By != "" && (kind == "tier" || kind == "command"))
}

// overrule is an approval that a later answer on the same task took back, or one that does not stand any more (Bad).
type overrule struct {
	approval givenApproval
	by       Ask             // no ID when the approval is Bad
	all      []givenApproval // every approval the merge rested on: all of them are retired
	marked   bool            // the overruled pass is already taken back in the verdicts
}

// note names the overruling question in the hold text.
func (o *overrule) note() string {
	if o.by.ID == 0 {
		return "; held again: " + o.approval.Bad
	}
	s := fmt.Sprintf("; held again: question #%d (answered by %s) overrules the approval", o.by.ID, o.by.AnsweredBy)
	if o.approval.Ask != 0 {
		s += fmt.Sprintf(" in question #%d", o.approval.Ask)
	}
	return s
}

// judgeKind is the holdKind of a judge HOLD.
const judgeKind = "judge"

// holdKind tells the holds apart that are approved one by one: an approval of one kind does not renew another.
func holdKind(hold string) string {
	switch {
	case tierHoldReason(hold):
		return "tier"
	case strings.HasPrefix(hold, limitHoldPrefix):
		return "limits"
	case strings.HasPrefix(hold, commandHoldPrefix):
		return "command"
	}
	return judgeKind
}

// commandHoldPrefix starts the hold of a passing run whose merge command approval a later answer took back
// (holdOverruled): only the runner writes it, and an approving answer to its question releases the run (approveHeld).
// It differs from the "the merge was approved by command, " an older build put on every overruled refresh-limit hold,
// so a hold that build wrote keeps the kind and the rules it had.
const commandHoldPrefix = "the merge command was taken back, "

// findOverrule looks for an answer that takes back one of the approvals: to another question of the task, answered at
// the time of the newest approval that renews it or later, by someone who may approve the hold, and not approving it.
// Times are compared, not question numbers, and an answer time that cannot be read counts as later. A judge HOLD comes
// first: its pass must be taken back, and the other holds are found again once it is approved. Hard limits come last, as
// in Merge, so a new approval of one hold is not retired while the next one is asked about.
func findOverrule(task string, answered []Ask, approvals []givenApproval) *overrule {
	own := map[int64]bool{}
	for _, p := range approvals {
		if p.Bad == "" {
			own[p.Ask] = true
		}
	}
	var found *overrule
	for _, p := range approvals {
		if p.Bad != "" {
			continue // overruledApproval reports it
		}
		hold := &Run{MergeHold: p.Hold}
		if found != nil {
			if a, b := p.rank(), found.approval.rank(); a > b || (a == b && a != 0 && !p.At.After(found.approval.At)) {
				continue
			}
		}
		var newest time.Time
		for _, q := range approvals {
			if q.renews(p) && q.At.After(newest) {
				newest = q.At
			}
		}
		for _, b := range answered {
			if b.Task != task || own[b.ID] || ranMerge(b) || !mayApproveHold(b.AnsweredBy, hold) || (approves(b.Answer) && !(limitHeld(hold) && viaBossUnapproved(b))) {
				continue
			}
			if at, err := time.Parse(time.RFC3339, b.Answered); err == nil && at.Before(newest) {
				continue
			}
			found = &overrule{approval: p, by: b, all: approvals}
		}
	}
	return found
}

// ranMerge reports whether an answer is the owner's yes to a proposed merge command that ran: it is recorded after the
// approval that the command gave, and it does not take that approval back. Only the marker AnswerAction stores proves
// that; the answer's own text is the user's.
func ranMerge(a Ask) bool {
	args := ActionArgs(a)
	return len(args) > 1 && args[0] == "merge" && strings.EqualFold(args[1], a.Task) && a.AnsweredBy == "owner" && a.ActionRan != "" && a.ActionRan == a.Answer
}

// askApproval reads the approval an answered held question gave. hold is the hold it approved when the caller knows it
// whole; otherwise the question's own text names it.
func askApproval(a Ask, hold, prURL string) givenApproval {
	if hold == "" {
		hold = a.Question[len(heldQuestionFor.FindString(a.Question)):]
		hold, _, _ = strings.Cut(hold, ". PR "+or(prURL, "-")+". Merge it by hand") // as sameHold reads it
	}
	at, _ := time.Parse(time.RFC3339, a.Answered)
	return givenApproval{Ask: a.ID, Ref: a.Ref, Hold: hold, At: at}
}

// approvalsBehind collects the approvals a merge of head rests on, from the run's own record (the T3 hard-limit approval
// at head, or at any head when there are limits to approve, and the approval of the tier hold) and from the verdicts, so
// an approval is found whatever the run record still says (a restart, an older binary): an approval records its question
// in its pass verdict, and a carried verdict names the head it came from. One that does not stand any more is Bad.
// marked says that an overrule already took their pass back.
func (r *Runner) approvalsBehind(s *SQLite, run *Run, head string, limits bool) (out []givenApproval, marked bool, err error) {
	add := func(id int64, hold, by string) error { // hold is "" when only the question's text names it
		a, err := s.Ask(id)
		p := givenApproval{Ask: id, Hold: or(hold, "the approved hold can no longer be read"), By: by}
		switch {
		case err != nil && strings.HasPrefix(err.Error(), "no question"): // waiting does not bring it back
			p.Bad = fmt.Sprintf("question #%d approved the hold but no longer exists", id)
		case err != nil:
			return err
		default:
			p = askApproval(*a, hold, run.PRURL)
			p.By, p.Open = by, a.Status == "open"
			as := &Run{MergeHold: p.Hold}
			if a.Status != "answered" || !approves(a.Answer) || (limitHeld(as) && viaBossUnapproved(*a)) ||
				((hold != "" || !limitHeld(as)) && !mayApproveHold(a.AnsweredBy, as)) { // a hold cut short may miss an owner-only limit
				p.Bad = fmt.Sprintf("question #%d no longer approves the hold", id)
			}
		}
		// one question can approve two kinds: it is asked again for the limits after the judge HOLD
		if !slices.ContainsFunc(out, func(q givenApproval) bool { return q.Ask == id && q.kind() == p.kind() }) {
			out = append(out, p)
		}
		return nil
	}
	given := func(ha *HeldApproval) error { // a record without a question has only its own time
		if ha.Ask != 0 {
			return add(ha.Ask, ha.Hold, ha.By)
		}
		at, _ := time.Parse(time.RFC3339, ha.At)
		out = append(out, givenApproval{Hold: ha.Hold, At: at, By: ha.By})
		return nil
	}
	if ha := run.HeldApproval; ha != nil && (limits || ha.Head == head) {
		if err := given(ha); err != nil {
			return nil, false, err
		}
	}
	if ta := run.TierApproval; ta != nil && run.TierApproved == head {
		if err := given(ta); err != nil {
			return nil, false, err
		}
	}
	verdicts, err := s.laneVerdicts(run.Task)
	if err != nil {
		return nil, false, err
	}
	own := map[int64]bool{} // the run's own records are never replaced
	for _, p := range out {
		own[p.Ask] = true
	}
	var ids []int64
	at, judged := head, ""       // judged is the newest verdict below the approvals
	for _, v := range verdicts { // newest first
		if v.Head != at && (at == head || !strings.HasPrefix(v.Head, at)) {
			continue
		}
		if m := holdApprovedRe.FindStringSubmatch(v.Summary); m != nil && m[2] == v.Author {
			id, err := strconv.ParseInt(m[1], 10, 64)
			if err != nil {
				return nil, false, err
			}
			ids = append(ids, id)
			continue
		}
		if m := verdictCarryRe.FindStringSubmatch(v.Summary); m != nil && v.Author == "hivemill" {
			at = m[1]
			continue
		}
		if v.Author == "hivemill" && strings.HasPrefix(v.Summary, overruledBy) && len(ids) == 0 {
			marked = true // the approval below it is the overruled one
			continue
		}
		judged = v.Verdict
		break
	}
	for i, id := range ids {
		hold := ""
		if judged == "fail" && i == len(ids)-1 {
			// the approval that turned the fail into a pass is a judge HOLD's, whatever its question was asked again for
			if ja := run.JudgeApproval; ja != nil && ja.Ask == id {
				hold = ja.Hold
			} else if a, err := s.Ask(id); err != nil || holdKind(askApproval(*a, "", run.PRURL).Hold) != judgeKind {
				hold = fmt.Sprintf("judge HOLD (approved in question #%d)", id)
			}
		} else {
			for _, ha := range []*HeldApproval{run.HeldApproval, run.TierApproval} { // the question may show the hold cut short
				if ha != nil && ha.Ask == id {
					hold = ha.Hold
				}
			}
		}
		if err := add(id, hold, ""); err != nil {
			return nil, false, err
		}
	}
	if run.TierApproved == head && run.TierApproval == nil && !slices.ContainsFunc(out, func(p givenApproval) bool { return p.kind() == "tier" }) {
		out = append(out, givenApproval{Hold: "tier T3 is above " + MaxMechTier + "; the owner merges", Bad: noRecord})
	}
	// a newer approval replaces one that does not stand. The time a question was deleted is not known: then only a judge
	// HOLD's approval replaces a judge HOLD's. An open question has no answer time: only a newer record replaces it.
	renewed := func(i int, p givenApproval) bool {
		for j, q := range out {
			ok := false
			switch {
			case q.Bad != "" || p.Ask == 0:
			case p.Open: // the records before it are newer
				ok = j < i && q.kind() == p.kind()
			case p.Ref == "" && p.At.IsZero(): // gone
				ok = (judged != "fail" || q.kind() == judgeKind) && !own[p.Ask]
			default:
				ok = q.renews(p) && q.At.After(p.At)
			}
			if ok {
				return true
			}
		}
		return false
	}
	var stand []givenApproval
	for i, p := range out {
		if p.Bad == "" || !renewed(i, p) {
			stand = append(stand, p)
		}
	}
	return stand, marked, nil
}

// overruledApproval reports the overrule that stops a merge of head, nil when every approval behind it is in force.
func (r *Runner) overruledApproval(run *Run, head string, limits bool) (*overrule, error) {
	s, err := r.sq()
	if err != nil {
		return nil, err
	}
	approvals, marked, err := r.approvalsBehind(s, run, head, limits)
	if err != nil || len(approvals) == 0 {
		return nil, err
	}
	answered, err := s.AnsweredAsks(run.Task)
	if err != nil {
		return nil, err
	}
	o := findOverrule(run.Task, answered, approvals)
	for _, p := range approvals { // a judge HOLD first, as in findOverrule
		if p.Bad != "" && (o == nil || (p.kind() == judgeKind && o.approval.kind() != judgeKind)) {
			o = &overrule{approval: p, all: approvals}
		}
	}
	if o != nil {
		o.marked = marked
	}
	return o, nil
}

// stopOverruled holds a merging run again when a later answer overruled an approval it rests on, and reports whether
// the merge must stop. limits are the T3 hard limits of head when the caller knows them: the new question then names
// those. A check that cannot run stops this pass and keeps the approval for the next one.
func (r *Runner) stopOverruled(run *Run, head string, limits []Limit) bool {
	o, err := r.overruledApproval(run, head, len(limits) > 0)
	if err != nil {
		run.MergeHold = overruleWait + err.Error()
		return true
	}
	if o == nil {
		return false
	}
	if len(limits) > 0 && strings.HasPrefix(o.approval.Hold, limitHoldPrefix) {
		o.approval.Hold = limitHoldPrefix + strings.Join(limitList(limits), "; ")
	}
	r.holdOverruled(run, head, o)
	return true
}

// holdOverruled holds a run whose approval a later answer overruled: the same hold, with the overruling question named,
// and one fresh question. Every approval the merge rested on is retired (its ref no longer names a hold), so only a newer
// approval, or a new head that passes the gate and the judge, merges.
func (r *Runner) holdOverruled(run *Run, head string, o *overrule) {
	wait := func(err error) { // the next pass tries again; nothing merges meanwhile
		r.printf("%s: %s%v\n", run.Task, overruleWait, err)
		if run.State != Held { // a held run keeps the hold its next approval is for
			run.MergeHold = overruleWait + err.Error()
		}
	}
	s, err := r.sq()
	if err != nil {
		wait(err)
		return
	}
	hold := baseHold(o.approval.Hold) + o.note()
	// the pass of an approved judge HOLD came from the approval alone: the head is not passed any more. A tier or limit
	// hold keeps the verdict it was held with, which approveHeld needs to take a new approval of it, and so does a merge
	// command without a question, which only a head the judge passed can have.
	v, judged, err := r.Store.LaneVerdict(run.Task, head)
	switch {
	case strings.HasPrefix(hold, commandHoldPrefix):
	case err == nil && v == "pass" && o.approval.kind() == "command": // approveHeld takes a new approval of it
		hold = commandHoldPrefix + hold
	case strings.HasPrefix(hold, refreshLimitHold): // checkHeld releases such a hold of an older build by itself
		hold = "the merge was approved by command, " + hold
	}
	if err == nil && v == "pass" && !o.marked && o.approval.kind() == judgeKind {
		err = r.Store.Verdict(run.Task, run.PRURL, head, "fail", overruledBy+strings.TrimPrefix(o.note(), "; held again: "), "hivemill")
	}
	if err != nil {
		wait(err)
		return
	}
	// limits are withdrawn last (findOverrule), so a tier approval beside them is in force and is not asked for again
	tierStands := func(p givenApproval) bool {
		return o.approval.kind() == "limits" && p.Bad == "" && (p.kind() == "tier" || p.kind() == "command")
	}
	if !slices.ContainsFunc(o.all, tierStands) {
		run.TierApproved, run.TierApproval = "", nil
	}
	run.JudgeApproval = nil
	run.Car, run.Rode, run.Unattended = nil, false, false
	// no approval can be taken at a head without a verdict: it goes to the judge first (Decide), which asks again if needed
	rejudge := !judged && run.State != Held
	if rejudge {
		run.HeldApproval = nil
		run.MergeHold = "rejudge: " + hold
	} else {
		if judged {
			run.Head, run.JudgeHead = head, head // a new approval is taken at the judged head
		}
		r.hold(run, hold)
	}
	for _, p := range o.all {
		if p.Ask == 0 || tierStands(p) {
			continue
		}
		if _, err := s.db.Exec(`UPDATE hm_asks SET ref='superseded:' || id || ':' || ref WHERE id=? AND ref=? AND ref NOT LIKE 'superseded:%' AND status<>'open'`, p.Ask, p.Ref); err != nil {
			r.printf("%s: cannot retire question #%d: %v\n", run.Task, p.Ask, err)
		}
	}
	why := strings.TrimPrefix(o.note(), "; held again: ")
	r.printf("%s: held again: %s\n", run.Task, why)
	_ = r.Log.Emit("ask.superseded", run, Event{Data: map[string]any{"id": o.approval.Ask, "head": head, "overruled_by": o.by.ID, "why": why}})
	if rejudge {
		return
	}
	r.fileHeldAsk(s, run, hold)
	r.ownerAlert("hivemill-t3-held", fmt.Sprintf("%s is held again: %s. PR %s", run.Task, why, run.PRURL))
}

// HeldApproval is the owner's approval of a T3 hard-limit hold, as approveHeld accepted it: the hold it approved, the
// head it approved it at and the answered question. Merge lets exactly those limits pass at that head, or at a later
// head the approval carries over to; anything else holds the run and asks the owner again.
type HeldApproval struct {
	Head, Hold string
	Ask        int64
	Ref        string `json:",omitempty"` // the question's ref when it was answered: a later hold of the round changes heldRef
	At         string `json:",omitempty"` // when a merge command approved without a question (Ask 0)
	By         string `json:",omitempty"` // who gave the merge command, "" when only the question was answered
}

// ref is the ref the approving question was answered under.
func (ha *HeldApproval) ref(run *Run) string { return or(ha.Ref, heldRef(run)) }

// approvedHold reports whether the owner's approval covers these limits at head without a carry-over (the dry run).
func approvedHold(run *Run, head string, limits []Limit) bool {
	a := run.HeldApproval
	return a != nil && a.Head == head && baseHold(a.Hold) == "T3 hard limits: "+strings.Join(limitList(limits), "; ")
}

// limitsApproved reports whether the owner approved these T3 limits for head. An approval given at an earlier head
// carries over, as in approveHeld, when head only merged origin/<base> in with the same own diff, the limits are the
// ones the owner approved and the question showed them whole; the answer then moves to head. A no says why. An error
// is a check that could not run (git, the store, no clone): the approval stands and the next pass checks again.
func (r *Runner) limitsApproved(run *Run, head string, limits []Limit) (ok bool, why string, err error) {
	ha := run.HeldApproval
	if ha == nil {
		return false, "", nil
	}
	hold := "T3 hard limits: " + strings.Join(limitList(limits), "; ")
	if hold != baseHold(ha.Hold) {
		return false, "the limits changed since the approval", nil
	}
	if ha.Head == head {
		return true, "", nil
	}
	if run.coordWT() == "" {
		return false, "", fmt.Errorf("no clone to compare the heads in")
	}
	s, err := r.sq()
	if err != nil {
		return false, "", err
	}
	a, err := s.Ask(ha.Ask)
	if err != nil && !strings.HasPrefix(err.Error(), "no question") {
		return false, "", err
	}
	if err != nil || a.Status != "answered" || a.Ref != ha.ref(run) || (a.ApprovedHead != ha.Head && a.ApprovedHead != head) || !sameHold(*a, ha.Hold, run.PRURL) {
		return false, fmt.Sprintf("the approval (question #%d) no longer stands as given", ha.Ask), nil
	}
	if a.ApprovedHead == head { // carried over on a pass whose run record was not saved
		ha.Head = head
		return true, "", nil
	}
	if ok, err = r.mainMergeOnly(run, ha.Head, head); err != nil {
		return false, "", err
	}
	if !ok {
		return false, fmt.Sprintf("head %.12s is not shown to be only a main merge of the approved %.12s with the same own diff", head, ha.Head), nil
	}
	if err := s.CarryApproval(a.ID, ha.Head, head); err != nil {
		return false, "", err
	}
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-approved", fmt.Sprintf("the hold was approved (question #%d, by %s) at %.12s, carried over: main merge only", a.ID, a.AnsweredBy, ha.Head))
	_ = r.Log.Emit("run.approved", run, Event{Data: map[string]any{"head": head, "pr": run.PRURL, "ask": a.ID, "approved_head": ha.Head, "why": "carried over: main merge only"}})
	ha.Head = head
	return true, "", nil
}

// reaskApproval retires the approval a held run carried, when the run is held again, and files a fresh question for
// head: an answered question would otherwise keep the hold out of the owner's inbox.
func (r *Runner) reaskApproval(run *Run, head string, ha *HeldApproval, why string) bool {
	if ha == nil || run.State != Held {
		return false
	}
	s, err := r.sq()
	if err != nil {
		return false
	}
	a, err := s.Ask(ha.Ask)
	if err != nil || a.Status != "answered" || a.Ref != ha.ref(run) {
		return false
	}
	r.reaskDrifted(s, run, head, []Ask{*a}, why)
	return true
}

// noteReask adds to the fresh question of a run held again after the owner's approval what held it, so the owner sees
// that the question is not the one they answered and that approving again may not help until that is fixed.
func (r *Runner) noteReask(run *Run, why string, approvable bool) {
	s, err := r.sq()
	if err != nil {
		return
	}
	note := " Held again after your approval: " + truncate(why, 500) + "."
	if approvable {
		note += " Review the current head: approving it again merges it."
	} else {
		note += " Approving again does not merge it until that is fixed: answer with what to change, or merge or close it by hand."
	}
	if _, err := s.db.Exec(`UPDATE hm_asks SET question=question || ? WHERE ref=? AND status='open'`, note, heldRef(run)); err != nil {
		r.printf("%s: cannot add the reason to the question: %v\n", run.Task, err)
	}
}

// reholdApproved holds an approved run again on the hold the owner approved, so the owner can approve it once more, and
// tells the owner why in the log, the task events and the alert: the fresh question reads as the one they answered.
func (r *Runner) reholdApproved(run *Run, head string, ha *HeldApproval, why string) {
	r.hold(run, baseHold(ha.Hold))
	r.afterApproval(run, head, ha, why, true, false)
}

// afterApproval tells the owner that a run they approved (ha; nil = none) is held again and why: the log, the task
// events, the fresh question and, unless the hold alerted already, the owner alert. approvable says that a new approval
// of the current head would merge it.
func (r *Runner) afterApproval(run *Run, head string, ha *HeldApproval, why string, alert, approvable bool) {
	if ha == nil {
		return
	}
	r.printf("%s: the approved held run is held again (%s), asking again\n", run.Task, why)
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-reasked", "held again after the owner's approval: "+why)
	if r.reaskApproval(run, head, ha, why) {
		r.noteReask(run, why, approvable)
	}
	if alert {
		r.ownerAlert("hivemill-t3-held", fmt.Sprintf("%s is held for you again after your approval: %s. PR %s", run.Task, truncate(why, 500), run.PRURL))
	}
}

// retireApproval drops the approval of a run whose head moved by another hand: the answer keeps its text, author and
// time, but its ref no longer names the hold, so it cannot approve or carry over to the new head.
func (r *Runner) retireApproval(run *Run, head string, ha *HeldApproval) {
	run.HeldApproval = nil
	s, err := r.sq()
	if err != nil {
		return
	}
	res, err := s.db.Exec(`UPDATE hm_asks SET ref='superseded:' || id || ':' || ref WHERE id=? AND ref=? AND status='answered'`, ha.Ask, ha.ref(run))
	if err != nil {
		r.printf("%s: cannot retire question #%d: %v\n", run.Task, ha.Ask, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	r.printf("%s: the PR head moved to %.12s after the owner's approval at %.12s: judged again, the approval is retired\n", run.Task, head, ha.Head)
	_ = r.Log.Emit("ask.superseded", run, Event{Data: map[string]any{"id": ha.Ask, "approved_head": ha.Head, "head": head, "why": "the PR head moved after the approval"}})
}

// MergeTask is `hivemill merge T`: one merge step under the task lock, so no pass or stop works on the run meanwhile.
func (r *Runner) MergeTask(task string) (*Run, error) {
	l := r.lock(task, false)
	if l == nil {
		return nil, fmt.Errorf("%w: %s: another step of the task is running", ErrRefused, task)
	}
	defer l.Close()
	run, err := r.Store.Run(task)
	if err != nil || run == nil {
		return nil, fmt.Errorf("no run for %s", task)
	}
	if run.State != Merging {
		return nil, fmt.Errorf("%w: %s is %s, not merging", ErrRefused, task, run.State)
	}
	r.Merge(run)
	if run.State != Merging && run.Flow != nil {
		r.enterFlow(run, "", "") // merged or held by hand: close what the flow opened
	}
	return run, r.Store.PutRun(run)
}

// OwnerMerges reports whether a merge block only means the owner merges by hand (tier above the mechanical maximum
// or an unclassifiable diff), as opposed to a defect.
func OwnerMerges(why string) bool { return strings.HasSuffix(why, "the owner merges") }

// hold parks a judged run for the owner: the terminals close, the task waits on the owner, and each pass checks the PR
// once so a merge by hand finishes the run.
func (r *Runner) hold(run *Run, why string) {
	run.State, run.Outcome, run.MergeHold = Held, "held for owner", why
	if !strings.HasPrefix(why, "judge HOLD") {
		run.HoldReasons = nil // the judge reasons are kept only while a judge HOLD stands
	}
	run.HeldApproval = nil // an approval is for one hold: a new hold needs a new answer (reaskApproval)
	run.OwnerMerge, run.Handoff = "", ""
	run.HeldAt = time.Now().UTC().Format(time.RFC3339) // an owner merge takes only a message typed after this
	r.Close(run.Agent)
	for _, j := range run.Judges {
		r.Close(j)
	}
	_ = r.Store.TaskStatus(run.Task, "blocked", "owner")
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-held", why)
	_ = r.Log.Emit("run.held", run, Event{Data: map[string]any{"why": why, "pr": run.PRURL, "attempt": run.Dispatched}})
}

// ownerOnlyHold reports a hold only the owner settles: a T3 hard limit of rule a, b, c or d, or one whose rules cannot
// be read (t3OwnerOnly). The boss settles a T3 hard limit of rules e, f and g alone (owner 2026-12-09, narrowed 2026-12-10).
func ownerOnlyHold(x *Run) bool {
	return limitHeld(x) && t3OwnerOnly(x.MergeHold)
}

// heldForOwner: a held run, or a run failed by the older binary on an owner-only merge block.
func heldForOwner(x *Run) bool {
	return x.State == Held || (x.State == Failed && strings.HasPrefix(x.FailReason, "merge blocked: ") && OwnerMerges(x.FailReason))
}

var approvalRe = regexp.MustCompile(`(?i)^\s*(approved|merge it)\b`)

// approveHeld turns the owner's approval of a hold into a MERGE verdict: the held question of this run and round was
// answered by the owner with "approved..." or "merge it...", and the PR is still at the judged head. A newer head needs its own judge.
// An approval of an earlier head carries over when the head since only merged origin/<base> in, with the same own diff
// and the same hold (mainMergeOnly, sameHold); otherwise it is superseded and the owner is asked again. "Same own
// diff" is byte for byte, so a main change inside a file the PR touches asks the owner again. A tier hold's question
// is bound to its head (heldRef) and never carries over.
// Every other limit of the merge decision still applies.
func (r *Runner) approveHeld(run *Run, head string) {
	if run.State != Held || head != run.JudgeHead {
		return
	}
	r.reopenOwnerOnly(run)
	// a rejecting (HOLD) verdict needs the approval; so does a passing verdict held only for the tier. A run with a
	// pass held for another reason is not approved here.
	// So does a passing verdict held for T3 hard limits (t3_auto_merge): only the owner may approve that one.
	v, _, err := r.Store.LaneVerdict(run.Task, head)
	tierHold := v == "pass" && tierHoldReason(run.MergeHold)
	limitHold := v == "pass" && limitHeld(run)
	// and so does a passing verdict held again because a later answer took back its merge command (holdOverruled)
	commandHold := v == "pass" && holdKind(run.MergeHold) == "command"
	if err != nil || (v != "fail" && !tierHold && !limitHold && !commandHold) {
		return
	}
	s, err := r.sq()
	if err != nil {
		return
	}
	asks, err := s.AnsweredAsks(run.Task)
	if err != nil {
		return
	}
	since, err := time.Parse(time.RFC3339, run.Dispatched)
	if err != nil {
		return
	}
	// the planner's and the boss's approval covers a judge HOLD and a tier hold (owner 2026-12-02: the planner acts like
	// the old boss); a T3 hard limit is the owner's and the boss's (owner 2026-12-09), and one of rules a-d the owner's
	// alone (mayApproveHold; an owner decision the boss recorded with the owner's words is answered_by owner)
	limits := limitHeld(run)
	var taken *overrule // an approval a later answer took back
	var drifted []Ask   // approvals recorded at another judged head (or none) or for another hold: they do not count here
	why := ""           // why they do not, when it is not the head
	for _, a := range asks {
		// the ref repeats when a task is dispatched again: an answer to an earlier run's question is not for this one
		at, err := time.Parse(time.RFC3339, a.Answered)
		asked, askedErr := time.Parse(time.RFC3339, a.Asked)
		if a.Ref != heldRef(run) || !mayApproveHold(a.AnsweredBy, run) || !approves(a.Answer) || (limits && viaBossUnapproved(a)) || err != nil || askedErr != nil || asked.Before(since) || at.Before(asked) {
			continue
		}
		if o := findOverrule(run.Task, asks, []givenApproval{askApproval(a, run.MergeHold, run.PRURL)}); o != nil {
			taken = o
			continue
		}
		// a judge HOLD and a hard limit share the ref of their round: the answer that passed a judge HOLD does not approve
		// the limits the passed head is held for next
		if (limitHold || commandHold) && holdKind(askApproval(a, "", run.PRURL).Hold) != holdKind(run.MergeHold) {
			drifted, why = append(drifted, a), "the approval was given for another hold"
			continue
		}
		carried := ""
		if a.ApprovedHead != head {
			// the owner is not asked again when the head only merged origin/<base> in, the PR's own diff is the same and
			// the hold is the one the owner saw (new limits or new judge reasons ask again)
			if a.ApprovedHead == "" || !sameHold(a, run.MergeHold, run.PRURL) {
				drifted = append(drifted, a)
				continue
			}
			ok, err := r.mainMergeOnly(run, a.ApprovedHead, head)
			if err != nil { // a compare that fails asks the owner again: a carry needs proof, and a re-ask is safe
				r.printf("%s: cannot compare head %.12s with the approved %.12s, asking again: %v\n", run.Task, head, a.ApprovedHead, err)
			}
			if !ok {
				if err == nil {
					r.printf("%s: head %.12s is not shown to be only a main merge of the approved %.12s with the same own diff, asking again\n", run.Task, head, a.ApprovedHead)
				}
				drifted = append(drifted, a)
				continue
			}
			// the answer now approves the head it carried to, so the task page shows it as the approval being merged
			if err := s.CarryApproval(a.ID, a.ApprovedHead, head); err != nil {
				r.printf("%s: %v\n", run.Task, err) // the answer changed meanwhile: the next pass looks at it again
				continue
			}
			carried = a.ApprovedHead
		}
		why := fmt.Sprintf("the hold was approved (question #%d, by %s)", a.ID, a.AnsweredBy)
		if carried != "" {
			why += fmt.Sprintf(" at %.12s, carried over: main merge only", carried)
		}
		if err := r.Store.Verdict(run.Task, run.PRURL, head, "pass", why, a.AnsweredBy); err != nil {
			r.printf("%s: %v\n", run.Task, err)
			if carried != "" { // the run stays held: the answer goes back to the head it was given for
				if err := s.CarryApproval(a.ID, head, carried); err != nil {
					r.printf("%s: %v\n", run.Task, err)
				}
			}
			return
		}
		switch given := (&HeldApproval{Head: head, Hold: run.MergeHold, Ask: a.ID, Ref: a.Ref}); {
		case tierHold || commandHold: // as the merge command it replaces, it approves the tier too
			run.TierApproved, run.TierApproval = head, given
		case limits: // Merge lets exactly these limits pass at this head, or at a later head the approval carries over to
			run.HeldApproval = given
		default:
			run.JudgeApproval = given
		}
		run.State, run.Outcome, run.MergeHold, run.Head = Merging, "", "", head
		_ = r.Store.TaskStatus(run.Task, "in_review", "")
		_ = r.Store.Event(r.actor(), "task", run.Task, "run-approved", why)
		data := map[string]any{"head": head, "pr": run.PRURL, "ask": a.ID}
		if carried != "" {
			data["approved_head"], data["why"] = carried, "carried over: main merge only"
		}
		_ = r.Log.Emit("run.approved", run, Event{Data: data})
		return
	}
	if taken != nil { // no other approval stood
		for _, a := range drifted {
			taken.all = append(taken.all, askApproval(a, "", run.PRURL))
		}
		r.holdOverruled(run, head, taken)
		return
	}
	r.reaskDrifted(s, run, head, drifted, why)
}

// mainMergeOnly reports whether head differs from the approved head only by merges of origin/<base>: every commit on
// the first-parent path from approved to head is a two-parent merge whose other parent is on origin/<base>, and the
// either every one of those merges is git's own clean merge of its two parents (replayed with merge-tree, so no
// merge commit holds a hand-made change) or the PR's own diff against its merge base is byte-identical at both
// heads. A git failure is an error, which the caller logs;
// it does not carry the approval but asks the owner again.
func (r *Runner) mainMergeOnly(run *Run, approved, head string) (bool, error) {
	// an unset base is main, as the held question names it (fileHeldAsk)
	wt, branch := run.coordWT(), or(run.Base, "main")
	base := "origin/" + branch
	g := r.Tools.Git
	if wt == "" || approved == head {
		return false, nil
	}
	// --is-ancestor exits 1 for "no" and above 1 when git cannot answer
	ancestor := func(a, b string) (bool, error) {
		rc, _, errs := g(wt, "merge-base", "--is-ancestor", a, b)
		if rc > 1 {
			return false, fmt.Errorf("git merge-base --is-ancestor: %s", firstLine(errs))
		}
		return rc == 0, nil
	}
	if rc, out, _ := g(wt, "rev-parse", "--is-bare-repository"); rc != 0 || (out != "true" && out != "false") {
		return false, fmt.Errorf("no clone to compare in") // the check could not run
	}
	if rc, _, errs := g(wt, "fetch", "-q", "origin", branch, run.Branch); rc != 0 {
		return false, fmt.Errorf("git fetch: %s", firstLine(errs))
	}
	// after a good fetch, a head this clone cannot see (a force-push dropped it) is not carried over
	for _, x := range []string{approved, head} {
		if rc, _, _ := g(wt, "cat-file", "-e", x+"^{commit}"); rc != 0 {
			return false, nil
		}
	}
	if ok, err := ancestor(approved, head); !ok || err != nil {
		return false, err
	}
	rc, out, errs := g(wt, "rev-list", "--first-parent", "--parents", approved+".."+head)
	if rc != 0 {
		return false, fmt.Errorf("git rev-list: %s", firstLine(errs))
	}
	next := head
	var merges [][]string
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		merges = append(merges, f)
		if len(f) != 3 || f[0] != next { // a commit with one parent is the PR's own; an octopus is not a plain merge
			return false, nil
		}
		if ok, err := ancestor(f[2], base); !ok || err != nil {
			return false, err
		}
		next = f[1]
	}
	if next != approved {
		return false, nil
	}
	// every merge is git's own clean merge of its parents: its tree is what merge-tree writes for them, so no merge
	// commit holds a change of its own, and the approved changes reach head only through git's merge. This carries a
	// refresh whose main changes sit next to the PR's (a CHANGELOG entry, a file both touch), which the byte compare
	// below cannot: there main's blob ids and lines show inside the PR's own diff (2026-12-10, T-2407: four
	// approvals lost to refreshes). A merge git cannot replay cleanly, or a failed replay, falls to the byte compare.
	if mergesReplay(g, wt, merges) {
		return true, nil
	}
	tmp, err := os.MkdirTemp("", "hm-carry-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(tmp)
	// the diff goes to a file: the Git tool trims its output, and the compare is byte for byte
	own := func(x string) (string, error) {
		rc, mb, errs := g(wt, "merge-base", base, x)
		if rc != 0 || mb == "" {
			return "", fmt.Errorf("git merge-base: %s", firstLine(errs))
		}
		out := filepath.Join(tmp, x)
		if rc, _, errs := g(wt, "diff", "--no-ext-diff", "--no-textconv", "--submodule=short", "--no-color", "--no-renames", "--full-index", "--binary", "--output="+out, mb+".."+x); rc != 0 {
			return "", fmt.Errorf("git diff: %s", firstLine(errs))
		}
		d, err := os.ReadFile(out)
		return string(d), err
	}
	before, err := own(approved)
	if err != nil {
		return false, err
	}
	after, err := own(head)
	if err != nil {
		return false, err
	}
	return before == after, nil
}

// mergesReplay reports whether each merge (its sha, first and second parent) has exactly the tree git's clean merge of
// those parents writes. Any exit other than 0 (a conflict, an old git without --write-tree) or another tree is a no.
func mergesReplay(g func(string, ...string) (int, string, string), wt string, merges [][]string) bool {
	for _, m := range merges {
		rc, tree, _ := g(wt, "merge-tree", "--write-tree", "--no-messages", m[1], m[2])
		rc2, want, _ := g(wt, "rev-parse", m[0]+"^{tree}")
		if rc != 0 || rc2 != 0 || firstLine(tree) == "" || firstLine(tree) != firstLine(want) {
			return false
		}
	}
	return len(merges) > 0
}

// sameHold: the question the owner answered names the run's current hold word for word, as fileHeldAsk wrote it: the
// same T3 limits, or the same judge reasons (a judge that words its HOLD otherwise is asked again; the planner may answer
// a judge HOLD, so that does not reach the owner). A hold the question shows cut asks again.
func sameHold(a Ask, hold, prURL string) bool {
	if hold == "" {
		return false
	}
	// only a question that shows the hold whole: a cut one (holdLimits, syncHeldAsks) hides what changed past the cut
	for _, who := range []string{"you", "the boss", "the planner"} { // fileHeldAsk words it by addressee
		if strings.HasPrefix(a.Question, a.Task+" is held for "+who+": "+hold+". PR "+or(prURL, "-")+". Merge it by hand") {
			return true
		}
	}
	return false
}

// reaskDrifted retires approvals given for another judged head and files a fresh question for this one, so the hold
// is in the owner's inbox again instead of waiting on a question that is answered already. A retired answer keeps its
// text, author and time; only its ref changes, which frees the hold's ref (AddAsk dedups on it in every status).
// why is the callers' real reason; the "another judged head" text applies only where the approved head differs.
func (r *Runner) reaskDrifted(s *SQLite, run *Run, head string, drifted []Ask, why string) {
	retired := false
	for _, a := range drifted {
		res, err := s.db.Exec(`UPDATE hm_asks SET ref='superseded:' || id || ':' || ref WHERE id=? AND ref=? AND status='answered'`, a.ID, a.Ref)
		if err != nil {
			r.printf("%s: cannot retire question #%d: %v\n", run.Task, a.ID, err)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		retired = true
		reason := truncate(why, 200)
		if a.ApprovedHead != head { // the heads differ: that is the reason, the caller's text follows it
			reason = "the approval was given for another judged head"
			if why != "" {
				reason += " (" + truncate(why, 200) + ")"
			}
		} else if reason == "" {
			reason = "the approval no longer stands for this hold"
		}
		_ = r.Log.Emit("ask.superseded", run, Event{Data: map[string]any{"id": a.ID, "approved_head": a.ApprovedHead, "head": head,
			"why": reason}})
	}
	if retired {
		r.fileHeldAsk(s, run, run.MergeHold)
	}
}

// checkHeld finishes a held run whose PR the owner merged, fails one whose PR was closed, and sends an approved one on
// to the merge.
func (r *Runner) checkHeld(run *Run) {
	if run.PRURL == "" && run.LocalCI != nil && run.LocalCI.blocked(run.LocalCI.Head) {
		run.PRURL = r.headPR(run, run.LocalCI.Head) // not found when it was held; it may be merged or closed by now
	}
	if run.PRURL == "" {
		return
	}
	r.reopenOwnerOnly(run)
	pr, err := r.prView(run)
	if err != nil {
		return
	}
	if run.LocalCI != nil && run.LocalCI.blocked(run.LocalCI.Head) {
		r.postLocalCI(run) // posted once: this is for a post that failed, or had no PR yet
	}
	switch pr.State {
	case "MERGED":
		run.Unattended = false // merged by hand
		_ = r.Log.Emit("run.reconciled", run, Event{Data: map[string]any{"repaired": []string{"held PR merged by the owner"}}})
		r.finish(run, pr)
	case "CLOSED":
		r.fail(run, "the owner closed the held PR")
	case "OPEN":
		if r.reservedWork(run.Task) != "" { // outside ownership suspends approval and handoff automation
			return
		}
		if run.Handoff != "" {
			r.waitHandoff(run, pr)
			return
		}
		if strings.HasPrefix(run.MergeHold, refreshLimitHold) { // held so by an older build: the limit no longer asks the owner
			run.State, run.Outcome, run.MergeHold = Merging, "", ""
			_ = r.Store.TaskStatus(run.Task, "in_review", "")
			_ = r.Store.Event(r.actor(), "task", run.Task, "run-released", "held at the refresh limit: the merge decision takes it from here")
			return
		}
		if r.rejudgeMovedHold(run, pr.HeadRefOid) {
			return
		}
		r.approveHeld(run, pr.HeadRefOid)
	}
}

// rejudgeMovedHold sends a held judge-HOLD run whose open PR head another hand pushed (after the task was reserved and
// given back) to the gate and the judge again, as the rejudge merge decision does: no approval at the old head can apply
// to it, so the answered question of the hold is retired, and no coding session starts. A head that only merged the base
// into the judged one, a hold only the owner settles, a hold of a pass verdict and a compare that fails keep approveHeld.
// It reports whether the run moved.
func (r *Runner) rejudgeMovedHold(run *Run, head string) bool {
	if run.State != Held || run.JudgeHead == "" || head == "" || head == run.JudgeHead || head == run.Head || run.coordWT() == "" || limitHeld(run) || tierHoldReason(run.MergeHold) {
		return false
	}
	if v, _, err := r.Store.LaneVerdict(run.Task, run.JudgeHead); err != nil || v != "fail" {
		return false
	}
	ok, err := r.mainMergeOnly(run, run.JudgeHead, head)
	if err != nil {
		r.printf("%s: cannot compare held head %.12s with the judged %.12s: %v\n", run.Task, head, run.JudgeHead, err)
	}
	if ok || err != nil {
		return false
	}
	// the question of the old hold, answered or still open, keeps its text but frees the ref: the new head's hold is asked anew
	s, err := r.sq()
	if err != nil {
		return false
	}
	ref := heldRef(run)
	// only an answered question is retired (an open one is the owner's to answer or syncHeldAsks to withdraw)
	asks, err := s.Asks("answered")
	if err != nil {
		r.printf("%s: cannot read the held questions to rejudge head %.12s: %v\n", run.Task, head, err)
		return false
	}
	for _, a := range asks {
		if a.Ref != ref || !approves(a.Answer) { // an answer that is not an approval is the owner's words for the session
			continue
		}
		res, err := s.db.Exec(`UPDATE hm_asks SET ref='superseded:' || id || ':' || ref WHERE id=? AND ref=? AND status='answered'`, a.ID, a.Ref)
		if err != nil {
			r.printf("%s: cannot retire question #%d: %v\n", run.Task, a.ID, err)
			return false // the run moves only once the old approval cannot apply to the new head
		}
		if n, _ := res.RowsAffected(); n > 0 {
			_ = r.Log.Emit("ask.superseded", run, Event{Data: map[string]any{"id": a.ID, "approved_head": a.ApprovedHead, "head": head, "why": "the PR head moved after the approval"}})
		}
	}
	old := run.JudgeHead
	run.HeldApproval = nil
	run.State, run.Outcome, run.MergeHold, run.Head, run.OwnerMerge = Gated, "", "", head, ""
	_ = r.Store.TaskStatus(run.Task, "in_review", "")
	r.printf("%s: the held PR head moved to %.12s from the judged %.12s: gated and judged again\n", run.Task, head, old)
	_ = r.Store.Event(r.actor(), "task", run.Task, "run-rejudge", fmt.Sprintf("held head moved by another hand: %.12s -> %.12s", old, head))
	_ = r.Log.Emit("run.rejudge", run, Event{Data: map[string]any{"head": head, "from": old, "pr": run.PRURL}})
	return true
}

// refreshLimitHold starts the hold older builds gave a run that used its refreshes.
const refreshLimitHold = "refresh limit reached"

// refreshLimit is merge_refresh_max: the successful refreshes a run gets before it merges behind main.
func (r *Runner) refreshLimit() int {
	if n := cfgInt(r.Store, "merge_refresh_max"); n >= 1 {
		return n
	}
	return 4
}

// mergeBehindAtLimit lets a run that used its refreshes (merge_refresh_max) merge behind main when its head merges
// cleanly into the base, instead of refreshing once more: Decide gets BehindOK, so only its refresh clause is skipped
// and the judge, the gate, CI, tier and every other rule still apply. A head that does not merge cleanly goes to its
// coder with the conflict as before (Decide). It does nothing where GitHub requires an up-to-date branch or
// stale_policy is strict, since a merge behind main cannot happen there and the refresh stays the only way.
func (r *Runner) mergeBehindAtLimit(run *Run, in *MergeInput) bool {
	if !in.Behind || in.BehindOK || !in.MergeClean || in.Mergeable != "MERGEABLE" || run.Refreshes < r.refreshLimit() {
		return false
	}
	if strings.EqualFold(r.Store.FactoryCfg("stale_policy"), "strict") || !r.protectionNotStrict(run.Repo, run.Base) {
		return false
	}
	in.BehindOK = true
	return true
}

// refreshConflicts reports whether origin/<base> conflicts with the branch in the run's clone; a check that cannot run
// counts as a conflict, so the owner is asked at once.
func (r *Runner) refreshConflicts(run *Run) bool {
	rc, _, _ := r.Tools.Git(run.coordWT(), "merge-tree", "--write-tree", "HEAD", "origin/"+run.Base)
	return rc != 0
}

// pushLanded reports whether a push that reported a failure still moved the origin branch to the clone's HEAD.
func (r *Runner) pushLanded(wt, branch string) bool {
	rc, local, _ := r.Tools.Git(wt, "rev-parse", "HEAD")
	if rc != 0 {
		return false
	}
	rc, out, _ := r.Tools.Git(wt, "ls-remote", "origin", "refs/heads/"+branch)
	f := strings.Fields(out)
	return rc == 0 && len(f) > 0 && f[0] == strings.TrimSpace(local)
}

// refresh merges origin/<base> into the branch (a merge commit, never a force-push), pushes it and carries the judge's
// MERGE to the new head: the judged change is the same, and CI must go green again before the merge.
func (r *Runner) refresh(run *Run) {
	wt, base := run.coordWT(), run.Base
	email := r.Store.FactoryCfg("noreply_email")
	if rc, _, errs := gitAs(r.Env, email, wt, "merge", "--no-edit", "origin/"+base); rc != 0 {
		r.Tools.Git(wt, "merge", "--abort")
		run.MergeHold = "refresh failed: " + firstLine(errs)
		return
	}
	old := run.Head
	if rc, _, errs := r.Tools.Git(wt, "push", "-q", "origin", "HEAD:"+run.Branch); rc != 0 && !r.pushLanded(wt, run.Branch) {
		run.MergeHold = "refresh push failed: " + firstLine(errs)
		return
	}
	_, run.Head, _ = r.Tools.Git(wt, "rev-parse", "HEAD")
	run.JudgeHead = run.Head
	// An approval authorizes only its exact head here: TierApproved stays on the old head. (A held-question approval
	// carries over only in approveHeld and, for an approved T3 hard-limit hold, in limitsApproved, to a head that only
	// merged origin/<base> in and is held for the same reason.)
	run.Refreshes++
	if run.cloned() { // a resumed session must start from the refreshed head, and the worktree's removal looks for it
		at := r.at(run)
		rc, _, errs := at.git(run.Worktree, "fetch", "-q", "origin", run.Branch, base)
		if rc == 0 {
			rc, _, errs = at.git(run.Worktree, "merge", "-q", "--ff-only", "origin/"+run.Branch)
		}
		if rc != 0 {
			r.printf("%s: %s on %s stays behind the refreshed branch: %s\n", run.Task, run.Worktree, run.Machine, firstLine(errs))
		}
	}
	_ = r.Store.Verdict(run.Task, run.PRURL, run.Head, "pass", fmt.Sprintf("carried from %.12s: clean merge of origin/%s only", old, base), "hivemill")
	_ = r.Log.Emit("pr.refreshed", run, Event{Data: map[string]any{"head": run.Head, "from": old}})
}

func nameOf(email string) string {
	if i, j := strings.Index(email, "+"), strings.Index(email, "@"); i >= 0 && j > i {
		return email[i+1 : j]
	}
	return "hivemill"
}

// mergeNow merges under the merge lock with --match-head-commit, so a push after the checks cannot slip in. Never
// --admin or --auto. t3 marks a T3 merge, which the digest lists as merged without the owner.
func (r *Runner) mergeNow(run *Run, sha string, t3 bool) {
	l := r.lock("merge", true)
	if l != nil {
		defer l.Close()
	}
	// the last look and the merge call exclude recording an answer of this task (closeAskAt): an answer recorded first
	// is seen by the look, one that comes during the call waits for its end. No lock, no merge in this pass.
	al, err := r.lockErr(answerLockName(run.Task), false)
	if err != nil {
		run.Car, run.Rode = nil, false
		run.MergeHold = answerBusyHold + firstLine(err.Error())
		if !errors.Is(err, errLockBusy) { // not an answer: say what is wrong with the lock file
			run.MergeHold = "the answer lock of the task cannot be taken, no merge until it can: " + firstLine(err.Error())
		}
		return
	}
	defer al.Close()
	setMergeNote(al, mergeNoteLooking, sha) // a waiting answer sees the merge side, also in a slow last look
	// the last look, with nothing but the merge after it
	if r.stopOverruled(run, sha, nil) {
		run.Car, run.Rode = nil, false
		setMergeNote(al, mergeNoteOpen, sha)
		return
	}
	setMergeNote(al, mergeNoteCalling, sha) // left behind by a crash: the answer says the PR may have been merged
	run.Unattended = t3                     // kept when only a later pass confirms the merge
	rc, _, errs := r.Tools.GH("", "pr", "merge", run.PRURL, "--squash", "--delete-branch", "--match-head-commit", sha)
	pr, err := PRView(r.Tools, run.PRURL)
	switch {
	case err == nil && pr.State == "MERGED": // gh can also fail after the merge, on the branch delete
		setMergeNote(al, mergeNoteMerged, sha)
		al.Close() // the merge call is over: a waiting answer need not wait out the bookkeeping too
		r.finish(run, pr)
	case rc != 0:
		setMergeNote(al, mergeNoteCalled, sha) // the PR could not be read: the outcome is unknown
		if err == nil {
			setMergeNote(al, mergeNoteOpen, sha)
			run.Unattended = false // not merged: a later merge by hand is not the runner's
			run.Car, run.Rode = nil, false
		}
		run.MergeHold = "gh pr merge failed: " + firstLine(errs)
	default:
		setMergeNote(al, mergeNoteCalled, sha)
		run.MergeHold = "merge not confirmed yet"
	}
}

// answerBusyHold is the hold of a merge skipped because the answer lock of the task could not be taken.
const answerBusyHold = "an answer to the task is being recorded, merge in the next pass: "

// answerLockName is the lock file that recording an answer of task and the last look plus merge call of task share.
func answerLockName(task string) string { return "answer-" + task }

// The merge note is the first word of the answer lock file: what the last merge call of the task did.
const (
	mergeNoteLooking = "looking" // the last look runs
	mergeNoteCalling = "calling" // a merge call runs; left behind only by a crash, so its end is unknown
	mergeNoteCalled  = "called"  // the merge call ended and its outcome is unknown (a PR that could not be read)
	mergeNoteMerged  = "merged"
	mergeNoteOpen    = "open"     // no merge, or the PR stayed open
	mergeNoteAnswer  = "answered" // an answer held the lock since the last merge call: its note is spent
)

func setMergeNote(l *runnerLock, note, sha string) {
	if l.Truncate(0) == nil {
		_, _ = l.WriteAt([]byte(note+" "+sha+"\n"), 0)
		_ = l.Sync()
	}
}

func (r *Runner) finish(run *Run, pr *PR) {
	before := *run
	if pr.MergeCommit != nil {
		run.MergeSHA = pr.MergeCommit.Oid
	}
	// merged by hand while a new judge runs: JudgeHead is already the new head and the last verdict is about an old one
	rejudging := run.State == Judging
	if run.Car != nil {
		r.joinTrain(run, run.Car.Files, run.Rode)
		run.Car = nil
	}
	markMerged(run, pr, nowISO())
	// Cleanup must never act on an in-memory terminal state that failed to save.
	// Keep the previous state retryable so the next pass can reconcile the PR.
	if err := r.Store.PutRun(run); err != nil {
		*run = before
		run.MergeHold = "merged state could not be saved: " + firstLine(err.Error())
		r.printf("%s: %s\n", run.Task, run.MergeHold)
		return
	}
	_ = r.recordMerged(run)
	r.lessonsAfterMerge(run)
	if !rejudging {
		r.reportUnasked(run, pr.HeadRefOid)
	}
	r.checkMergeCommit(run)
	r.startMainCI(run)
	r.closeSessions(run)
	r.endSessions(run)
	r.reapRun(run, "merged")
	r.closeSuperseded(run)
	r.GoalCheck(run)
}

// markMerged and recordMerged are the bookkeeping shared with offline run repair.
// Repair must not repeat finish's session, CI, lesson or proof side effects.
func markMerged(run *Run, pr *PR, now string) {
	if pr.MergeCommit != nil {
		run.MergeSHA = pr.MergeCommit.Oid
	}
	run.State, run.Outcome, run.Merged, run.Ended, run.MergeHold = Merged, "merged", or(pr.MergedAt, now), now, ""
}

func (r *Runner) recordMerged(run *Run) error {
	statusErr := r.Store.TaskStatus(run.Task, "done", "")
	how := "by=hivemill: task-judge MERGE, mechanical merge"
	reason, boss := bossMergeReason(run)
	if boss {
		how = fmt.Sprintf("by=%s: %q", BossName, reason)
	} else if run.OwnerMerge != "" {
		how = fmt.Sprintf("by=%s: %q", ownerViaBoss, run.OwnerMerge)
	}
	eventErr := r.Store.Event(r.actor(), "task", run.Task, "merged", fmt.Sprintf("@%.8s %s", run.MergeSHA, how))
	data := map[string]any{"merge_sha": run.MergeSHA, "pr": run.PRURL, "merged_at": run.Merged}
	if run.Unattended {
		data["unattended"] = true
	}
	var ownerErr error
	if boss {
		ownerErr = r.Log.Emit("run.merged", run, Event{Data: map[string]any{"by": BossName, "reason": reason, "merge_sha": run.MergeSHA, "pr": run.PRURL, "head": run.Head}})
	} else if run.OwnerMerge != "" {
		ownerErr = r.Log.Emit("run.merged", run, Event{Data: map[string]any{"by": ownerViaBoss, "words": run.OwnerMerge, "merge_sha": run.MergeSHA, "pr": run.PRURL, "head": run.Head}})
	}
	return errors.Join(statusErr, eventErr, ownerErr, r.Log.Emit("pr.merged", run, Event{Data: data}))
}

// GoalCheck runs the goal's cmd: checks (its success criteria, same proof format) on merged main when this was the
// goal's last open task; a goal without one is recorded as skipped.
func (r *Runner) GoalCheck(run *Run) {
	open, crit, err := r.Store.GoalOpenTasks(run.Goal)
	if err != nil || open > 0 {
		return
	}
	checks, manual := goalProofs(Criteria(crit))
	if len(checks) == 0 {
		run.GoalCheck = "skipped: the goal defines no runnable cmd: check"
		_ = r.Log.Emit("goal.checked", run, Event{Data: map[string]any{"result": "skipped", "why": "no runnable cmd: check in the goal's success criteria", "manual": manual}})
		return
	}
	here := *run // merged main is checked here, for a clone-mode run too
	if run.cloned() {
		here.Worktree, here.Mirror, here.Machine = run.Mirror, "", ""
	}
	r.Tools.Git(here.Worktree, "fetch", "-q", "origin", run.Base)
	r.Tools.Git(here.Worktree, "checkout", "-q", "--detach", "origin/"+run.Base)
	dir := filepath.Join(r.Env.StateDir(), "runs", run.Task)
	_ = os.MkdirAll(dir, 0o700)
	res := r.RerunProofs(&here, checks, dir)
	ok := true
	for _, x := range res {
		ok = ok && x.OK != nil && *x.OK
	}
	run.GoalCheck = map[bool]string{true: "pass", false: "fail"}[ok]
	_ = r.Log.Emit("goal.checked", run, Event{Data: map[string]any{"result": run.GoalCheck, "checks": res, "manual": manual}})
}

// runnableProof: the text parses as shell and its first word is a command, a builtin, a path or an assignment, so
// prose such as "verify the page loads" is not run.
func runnableProof(proof string) bool {
	if exec.Command("bash", "-n", "-c", proof).Run() != nil {
		return false
	}
	f := strings.Fields(proof)
	if len(f) == 0 {
		return false
	}
	w := f[0]
	if !bareWordRe.MatchString(w) || assignRe.MatchString(w) {
		return true // a path, a quote, a subshell, a variable or an assignment: no word of prose
	}
	for _, a := range f[1:] {
		if strings.HasPrefix(a, "-") || strings.ContainsAny(a, "/=|&;<>$\"'`") {
			return true // an option, a path or shell syntax: prose has none, and the tool may sit on the checkout's PATH
		}
	}
	return slices.Contains(shellWords, w) || exec.Command("bash", "-c", `type -- "$1"`, "_", w).Run() == nil
}

var bareWordRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]*$`)

// goalProofs splits a goal's criteria into the command proofs a goal check runs and the ids of the others, which are
// manual: prose, and a cmd: marker whose text is no shell command (it fails bash -n) never runs.
func goalProofs(crit []Criterion) (cmds []Criterion, manual []int) {
	for _, c := range crit {
		if c.Kind == "cmd" && strings.TrimSpace(c.Proof) != "" && runnableProof(c.Proof) {
			cmds = append(cmds, c)
		} else {
			manual = append(manual, c.ID)
		}
	}
	return cmds, manual
}

// RevertCheck (auto_revert=on): a runner merge that is the head of a failed main push run, and the newest runner merge
// in its repo, is reverted through a PR named the red-main fix task. Anything else stays with the bisect task the
// factory's red-main monitor files.
func (r *Runner) RevertCheck() error { return r.revertCheck(func(string) bool { return true }) }

// revertCheck is RevertCheck over the runs of the projects mine accepts.
func (r *Runner) revertCheck(mine func(project string) bool) error {
	if r.Store.Cfg("auto_revert") != "on" {
		return nil
	}
	runs, err := r.Store.Runs()
	if err != nil {
		return err
	}
	for i := range runs {
		x := &runs[i]
		if !mine(x.Project) || x.State != Merged || x.MergeSHA == "" || x.RevertedBy != "" {
			continue
		}
		st, red := r.Store.RedMain(strings.ToLower(x.Repo))
		// a record of the main gate job ("by" set) is not auto-reverted: it may cover several merges, or a flake
		if !red || st["by"] != nil || st["main_failures"] != nil || r.culprit(x.Repo, x.Base, fmt.Sprint(st["sha"])) != x.MergeSHA {
			continue
		}
		newer := false
		for _, y := range runs {
			newer = newer || (y.Repo == x.Repo && y.State == Merged && y.Merged > x.Merged && !y.Rode) // the train shares no file
		}
		if newer {
			continue
		}
		id, err := r.openRevert(x, st)
		if err != nil {
			return err
		}
		x.State, x.Outcome, x.RevertedBy = Reverted, "reverted", id
		_ = r.Store.PutRun(x)
		if r.stableFor(x.Project) == "" {
			r.edgeDirty() // an auto-revert: the edge build starts its clean time over before a promote
		}
		_ = r.Log.Emit("pr.reverted", x, Event{Data: map[string]any{"revert_task": id, "merge_sha": x.MergeSHA}})
	}
	return nil
}

func (r *Runner) openRevert(x *Run, st map[string]any) (string, error) {
	title := fmt.Sprintf("Revert %s: main red after its merge", x.Task)
	if old, _ := r.Store.TaskByTitle(x.Goal, title); old != "" {
		return old, nil // idempotent: a pass that crashed after filing the revert task does not file a second one
	}
	id, err := r.Store.NewTask(x.Goal, title, fmt.Sprintf("Mechanical revert of %.12s (%s): main's push run %v failed on it.", x.MergeSHA, x.PRURL, st["run"]),
		"1. main is green again - manual: the red-main monitor clears it")
	if err != nil {
		return "", err
	}
	t, err := r.Store.Task(id)
	if err != nil {
		return "", err
	}
	branch := "factory/" + strings.ToLower(id)
	wt, err := r.Clone(t, branch)
	if err != nil {
		return "", err
	}
	email := r.Store.FactoryCfg("noreply_email")
	if rc, _, errs := gitAs(r.Env, email, wt, "revert", "--no-edit", x.MergeSHA); rc != 0 {
		return "", fmt.Errorf("git revert %.12s: %s", x.MergeSHA, firstLine(errs))
	}
	if rc, _, errs := r.Tools.Git(wt, "push", "-q", "origin", "HEAD:"+branch); rc != 0 {
		return "", fmt.Errorf("push %s: %s", branch, firstLine(errs))
	}
	body := fmt.Sprintf("## Summary\nReverts %s (%s): main's push run %v failed on its merge commit.\n\n## Why\n%s: mechanical revert by "+
		"`hivemill` (auto_revert=on).\n\n## Changes\n- `git revert %.12s`\n\n## Test evidence\n`git revert --no-edit` -> exit 0; CI on this "+
		"PR decides.\n\n## Risk / rollback\nRe-land the original PR after a fix.\n\n<details><summary>Acceptance walk</summary>\n\n"+
		"## Acceptance walk\n1. main green again - manual\n</details>\n", x.Task, x.PRURL, st["run"], id, x.MergeSHA)
	rc, out, errs := r.Tools.GH(body, "pr", "create", "-R", x.Repo, "--head", branch, "--base", x.Base, "--title",
		truncate(id+": "+title, 72), "--body-file", "-")
	if rc != 0 {
		return "", fmt.Errorf("gh pr create: %s", firstLine(errs))
	}
	url := strings.TrimSpace(out[strings.LastIndex(strings.TrimSpace(out), "\n")+1:])
	_, head, _ := r.Tools.Git(wt, "rev-parse", "HEAD")
	_ = r.Store.TaskPR(id, url, "")
	_ = r.Store.TaskStatus(id, "in_review", "")
	_ = r.Store.SetRedMainFix(strings.ToLower(x.Repo), id)
	marker := "claude-task-judge-" + strings.ToLower(id) + "-revert" // the runner_managed marker the old pipeline respects
	_ = r.Store.AgentLive(marker, "task-judge", id, x.Goal, "", "", "", wt, `{"lane":"option-b","kind":"revert"}`)
	_ = r.Store.AgentEnded(marker)
	_ = r.Store.Verdict(id, url, head, "pass", "mechanical revert of a red-main merge", "hivemill")
	rev := &Run{Task: id, Goal: x.Goal, Project: x.Project, Repo: x.Repo, Base: x.Base, Worktree: wt, Branch: branch, State: Merging,
		Round: 1, Kind: "revert", PRURL: url, Head: head, JudgeHead: head, Dispatched: nowISO(),
		Verdicts: []Verdict{{Verdict: "MERGE", Reasons: []string{"mechanical revert of a red-main merge"}, TS: nowISO()}}}
	_ = r.Store.Event(r.actor(), "redmain", strings.ToLower(x.Repo), "red-main-fix-task", "-> "+id+" (hivemill revert)")
	return id, r.Store.PutRun(rev)
}

// MergeDecision reads the merge input of a run and decides, without acting (`hivemill merge T --dry-run`).
func (r *Runner) MergeDecision(run *Run) (MergeInput, MergeDecision, error) {
	in, _, err := r.gatherMerge(run)
	if err != nil {
		return in, MergeDecision{}, err
	}
	d := Decide(in)
	if in.PRState == "OPEN" {
		if o, err := r.overruledApproval(run, in.Head, false); err != nil {
			return in, MergeDecision{"hold", strings.TrimPrefix(overruleWait, "hold: ") + err.Error()}, nil
		} else if o != nil {
			return in, MergeDecision{"hold", baseHold(o.approval.Hold) + o.note()}, nil
		}
	}
	if _, limits, _, wait := r.t3Guard(run, in, d); wait != "" {
		d = MergeDecision{"hold", wait}
	} else if len(limits) > 0 && !(d.Action == "merge" && approvedHold(run, in.Head, limits)) {
		ha := run.HeldApproval
		if ha != nil && in.PRState == "OPEN" { // an approval of an earlier head, before it is said to carry over
			if o, err := r.overruledApproval(run, in.Head, true); err != nil {
				return in, MergeDecision{"hold", strings.TrimPrefix(overruleWait, "hold: ") + err.Error()}, nil
			} else if o != nil {
				return in, MergeDecision{"hold", baseHold(o.approval.Hold) + o.note()}, nil
			}
		}
		carry := d.Action == "merge" && ha != nil && ha.Head != in.Head && baseHold(ha.Hold) == "T3 hard limits: "+strings.Join(limitList(limits), "; ")
		d = MergeDecision{"block", "T3 hard limits: " + strings.Join(limitList(limits), "; ") + "; the owner merges"}
		if carry {
			// the dry run does not check a carry-over: the merge pass carries the approval if this head only merged main in
			d.Why += fmt.Sprintf(" (the owner approved %.12s: a merge pass carries it over if this head only merged %s in)", ha.Head, run.Base)
		}
	}
	return in, d, nil
}

// checkMergeCommit verifies, once the merge commit has landed, that its author is the configured noreply_email and
// its committer is that address or GitHub's own web-flow address (GitHub commits squash merges). A violation cannot be
// undone by the runner: it records an event and opens an owner alert.
func (r *Runner) checkMergeCommit(run *Run) {
	if run.MergeSHA == "" {
		return
	}
	rc, out, errs := r.Tools.GH("", "api", "repos/"+run.Repo+"/commits/"+run.MergeSHA, "--jq", `.commit.author.email + " " + .commit.committer.email`)
	why := ""
	if f := strings.Fields(out); rc != 0 || len(f) != 2 {
		why = "cannot read the merge commit: " + firstLine(errs)
	} else if !r.isNoreply(f[0]) || !(r.isNoreply(f[1]) || f[1] == "noreply@github.com") {
		why = fmt.Sprintf("merge commit %.9s has author %s, committer %s", run.MergeSHA, f[0], f[1])
	}
	if why == "" {
		return
	}
	_ = r.Store.Event(r.actor(), "task", run.Task, "noreply-violation", why)
	_ = r.Store.AlertFeed("hivemill-noreply", run.Task, run.PRURL)
	_ = r.Log.Emit("pr.noreply_violation", run, Event{Data: map[string]any{"why": why}})
}

// behindOK is the Go port of the old chain's stale_policy=behind_ok (T-1676, docs/stale-policy.md): a clean, MERGEABLE
// head that is behind main merges without a refresh when GitHub's protection of the base is not strict, no workflow
// file changed on main since the merge-base, and no file changed on main since the merge-base is also changed by the PR.
// A refresh pushes a merge commit and restarts the PR's CI, so with several PRs waiting every merge restarted all of
// them (2026-11-26: PRs sat 2 h in merging behind a full Actions queue). Every doubt answers false (refresh as before).
func (r *Runner) behindOK(repo, wt, base, head string) bool {
	if strings.EqualFold(r.Store.FactoryCfg("stale_policy"), "strict") {
		return false
	}
	if !r.protectionNotStrict(repo, base) {
		return false
	}
	rc, mb, _ := r.Tools.Git(wt, "merge-base", "origin/"+base, head)
	mb = strings.TrimSpace(mb)
	if rc != 0 || mb == "" {
		return false
	}
	rc1, mainFiles, _ := r.Tools.Git(wt, "diff", "--name-only", "--no-renames", mb, "origin/"+base)
	rc2, prFiles, _ := r.Tools.Git(wt, "diff", "--name-only", "--no-renames", mb, head)
	if rc1 != 0 || rc2 != 0 {
		return false
	}
	return behindSafe(strings.Fields(mainFiles), strings.Fields(prFiles))
}

// sharedOK names files that most PRs and most merges both edit, where a clean git merge (MergeClean, checked before
// behindOK) is all the safety needed: CHANGELOG.md entries never change behaviour. Counting them as overlap made every
// merge to main refresh every waiting PR and restart its CI (175 refreshes on 2026-11-26, one PR refreshed 17 times).
var sharedOK = map[string]bool{"CHANGELOG.md": true}

// behindSafe: no workflow file changed on main and no file other than sharedOK changed on both sides.
func behindSafe(mainFiles, prFiles []string) bool {
	pr := map[string]bool{}
	for _, f := range prFiles {
		pr[f] = true
	}
	for _, f := range mainFiles {
		if strings.HasPrefix(f, ".github/workflows/") || (pr[f] && !sharedOK[f]) {
			return false
		}
	}
	return true
}

// rerunCancelled re-runs the cancelled Actions runs of the head, at most once per run per 10 minutes. A cancelled run is
// not a failure (the task session is not resumed for it), and without a re-run the PR would wait on it forever.
func (r *Runner) rerunCancelled(run *Run, checks []map[string]any) {
	for _, id := range ciCancelledRuns(checks) {
		key := "ci_rerun:" + id
		if v := r.Store.Meta(key); v != "" {
			if t, err := time.Parse(time.RFC3339, v); err == nil && time.Since(t) < 10*time.Minute {
				continue
			}
		}
		_ = r.Store.SetMeta(key, time.Now().UTC().Format(time.RFC3339))
		rc, _, errs := r.Tools.GH("", "run", "rerun", id, "--failed", "-R", run.Repo)
		_ = r.Log.Emit("ci.rerun", run, Event{Data: map[string]any{"run_id": id, "rc": rc, "err": firstLine(errs)}})
	}
}

// refreshSlotTTL bounds how long one run may hold its repo's refresh slot (a CI run plus margin).
const refreshSlotTTL = 40 * time.Minute

// refreshHolder makes refreshes serial per repo, a merge queue of one: the run that holds the slot may refresh, and so
// may a run that takes a free slot. A slot is free when its holder is no longer active or held it longer than
// refreshSlotTTL. Without it every green PR behind main refreshed in the same pass, and each merge sent the others
// round again (2026-11-26). It returns the holder's task, or "" when this run may refresh.
func (r *Runner) refreshHolder(run *Run) string {
	if h := r.refreshSlotOwner(run.Repo); h != nil && h.Task != run.Task {
		// A recorded red-main repair must be able to unblock the holder, including when its head is already current.
		st, red := r.Store.RedMain(strings.ToLower(run.Repo))
		if !red || r.Store.FactoryCfg("red_main_freeze") != "1" {
			return h.Task
		}
		switch {
		case fmt.Sprint(st["task"]) == run.Task:
			_ = r.Store.Event(r.actor(), "task", run.Task, "refresh-slot-takeover", "red-main fix task "+run.Task+" takes the refresh slot from "+h.Task)
		case strings.HasPrefix(h.MergeHold, redMainHoldPrefix):
			_ = r.Store.Event(r.actor(), "task", run.Task, "refresh-slot-skipped", "refresh slot claim of "+h.Task+" skipped for "+run.Task+": it waits on red main")
		default:
			return h.Task
		}
	}
	key := "refresh_slot:" + strings.ToLower(run.Repo)
	_ = r.Store.SetMeta(key, run.Task+" "+time.Now().UTC().Format(time.RFC3339))
	return ""
}

// refreshSlotOwner keeps a refreshed run's place while it repeats gate, CI or judge checks. It is read-only so
// scheduling a CI job cannot acquire or renew the slot. Held, ended, missing and expired owners release it.
func (r *Runner) refreshSlotOwner(repo string) *Run {
	if f := strings.SplitN(r.Store.Meta("refresh_slot:"+strings.ToLower(repo)), " ", 2); len(f) == 2 {
		if t, err := time.Parse(time.RFC3339, f[1]); err == nil && time.Since(t) < refreshSlotTTL {
			if h, err := r.Store.Run(f[0]); err == nil && h != nil && Active(h.State) && strings.EqualFold(h.Repo, repo) {
				return h
			}
		}
	}
	return nil
}

// redMainHoldPrefix starts the merge hold of a run waiting only on red main.
const redMainHoldPrefix = "hold: main is red"

// reopenOwnerOnly puts a planner approval of a T3 hard limit, or a boss approval of an owner-only one (rules a-d),
// back in the owner's queue: neither may settle it (mayApproveHold), and a closed question would strand the run.
func (r *Runner) reopenOwnerOnly(run *Run) {
	if run.State != Held || !limitHeld(run) {
		return
	}
	s, err := r.sq()
	if err != nil {
		return
	}
	asks, err := s.Asks("answered")
	if err != nil {
		return
	}
	since, err := time.Parse(time.RFC3339, run.Dispatched)
	if err != nil {
		return
	}
	for _, a := range asks {
		asked, err := time.Parse(time.RFC3339, a.Asked)
		if !((actsForOwner(a.AnsweredBy) && !mayApproveHold(a.AnsweredBy, run)) || viaBossUnapproved(a)) || a.Ref != heldRef(run) || err != nil || asked.Before(since) || !approves(a.Answer) {
			continue
		}
		if _, e := s.db.Exec(`UPDATE hm_asks SET status='open', answer='', answered_by='', answered='', action_ran='' WHERE id=? AND status='answered' AND answered_by=?`, a.ID, a.AnsweredBy); e == nil {
			who := a.AnsweredBy
			if who == "owner" {
				who = "boss (the quoted owner words do not approve)"
			}
			r.ownerAlert("hivemill-"+strings.Fields(who)[0]+"-answer", fmt.Sprintf("the %s approved question #%d, but %s is owner-only: it is open again for the owner", who, a.ID, run.Task))
		}
	}
}
