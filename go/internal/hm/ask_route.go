package hm

import (
	"fmt"
	"strings"
)

// Who a question is addressed to. The owner reviews goal designs and technical designs and keeps the short list below;
// everything else is the boss's decision (planning and resources the planner's), told to the owner in the daily digest
// (the "Open for the boss" and "Boss decisions" sections), never asked of the owner.
const (
	AskToOwner   = "owner"
	AskToBoss    = BossName
	AskToPlanner = PlannerName
)

// OwnerList is the one list of what only the owner decides (owner 2026-12-10). A question addressed to the owner names
// its item (Ask.OwnerItem, 1-based); every role file and message refers to this list instead of keeping its own.
var OwnerList = [...]string{
	"approving a goal's design or technical design, and a product or architecture choice the approved design does not settle",
	"removing or loosening a protection: a deny rule or hook entry, an existing guard test case, a workflow job or check, merge rights, the worker-guard hook script (the hard limits a-d of the merge guard)",
	"a public release, a new recurring cost, credentials or accounts, a new external service, third-party code or skills, an irreversible or destructive action on the owner's machines, accounts or data, and a change to how the owner works",
	"the weekly budget envelope and the usage hard stop (never lifted by an agent), and resuming a halted or paused factory",
	"the config keys the code reserves for the owner (bossReservedCfg and the owner-reserved project settings)",
}

// OwnerItemText is item n of the owner list ("" = not an item).
func OwnerItemText(n int) string {
	if n < 1 || n > len(OwnerList) {
		return ""
	}
	return OwnerList[n-1]
}

// ToWho is the role a question is addressed to: the owner for a question filed before the field existed.
func (a Ask) ToWho() string { return or(a.To, AskToOwner) }

// ownerAsks keeps the questions addressed to the owner: the only ones that reach the owner's alerts and counts.
func ownerAsks(asks []Ask) []Ask {
	var out []Ask
	for _, a := range asks {
		if a.ToWho() == AskToOwner {
			out = append(out, a)
		}
	}
	return out
}

// routeAsk validates the addressing of a question the actor files with `hivemill ask add` and fills the default:
// the planner's goes to the boss, anything else to the owner. An agent that addresses the owner must name the item
// of the owner list the question is about, so a question that is no such item has no way to the owner.
func (r *Runner) routeAsk(a *Ask) error {
	planner := r.Env.Actor == PlannerName
	switch a.To {
	case "":
		a.To = AskToOwner
		if planner {
			a.To = AskToBoss
		}
	case AskToOwner, AskToBoss, AskToPlanner:
	default:
		return fmt.Errorf("%w: a question goes to the owner, the boss or the planner, not %q", ErrRefused, a.To)
	}
	if a.OwnerItem != 0 && OwnerItemText(a.OwnerItem) == "" {
		return fmt.Errorf("%w: the owner list has items 1 to %d, not %d", ErrRefused, len(OwnerList), a.OwnerItem)
	}
	if a.To != AskToOwner {
		a.OwnerItem = 0
		if a.To == AskToBoss && r.isBoss() {
			return fmt.Errorf("%w: the boss does not ask itself: decide it, log it with --reason and it appears in the digest", ErrRefused)
		}
		return nil
	}
	if (planner || r.isBoss()) && a.OwnerItem == 0 {
		a.OwnerItem = actionOwnerItem(ActionArgs(*a))
	}
	// a proposal is an owner-only command by the code (gate retry after the boss's own, an acceptance change of a task
	// with a run): the code keeps it to the owner even where it is on no list item, so it is let through unnamed
	if (planner || r.isBoss()) && a.OwnerItem == 0 && a.Action == "" {
		return fmt.Errorf("%w: only the owner list goes to the owner (--owner-item N): %s. Anything else is the boss's to decide (the planner: --to boss, the default), logged and shown in the digest", ErrRefused, ownerListText())
	}
	return nil
}

// ownerListText is the list in one line, for a refusal.
func ownerListText() string {
	var parts []string
	for i, t := range OwnerList {
		parts = append(parts, fmt.Sprintf("%d) %s", i+1, t))
	}
	return strings.Join(parts, "; ")
}

// actionOwnerItem is the owner-list item a boss proposal's command belongs to (0 = none): a proposal is an owner-only
// command, so the item is known from the command.
func actionOwnerItem(act []string) int {
	if len(act) == 0 {
		return 0
	}
	switch act[0] {
	case "merge", "project":
		return 2 // a hold only the owner settles; project gate and project checks that remove or replace a check (project review is no proposal)
	case "config":
		return 5
	case "resume":
		return 4
	case "goal":
		return 1 // goal approve: a standing approval of a goal's planned chain
	case "task":
		if len(act) > 1 && act[1] == "budget" {
			return 5 // above boss_budget_max_usd, a reserved key
		}
	}
	return 0
}

// heldAskRoute is who a held run's question goes to. The owner has only a T3 hard limit of rules a-d (a removed or
// loosened protection, item 2); a run that waits for an outside reviewer's hand-off is the planner's (`run handoff`);
// every other hold (a tier hold, a refresh-limit hold, a T3 limit of rules e, f and g, a judge HOLD, a gate hold, a
// draft or red-main hold) is the boss's to settle.
func heldAskRoute(x *Run) (to string, item int) {
	switch {
	case ownerOnlyHold(x):
		return AskToOwner, 2
	case x.State == Held && x.Handoff != "":
		return AskToPlanner, 0
	}
	return AskToBoss, 0
}

// bossLog records a hold that is the boss's by kind (a gate hold): in the event log for the digest, with no owner alert.
func (r *Runner) bossLog(kind string, run *Run, text string) {
	_ = r.Store.Event(r.actor(), "task", run.Task, kind, text)
}
