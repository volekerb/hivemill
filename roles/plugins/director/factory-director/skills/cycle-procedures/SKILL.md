---
name: cycle-procedures
description: Detail text moved out of director.md to fit the role budget (staffing, judging leads, reporting, scout reports, escalations). Use when running the director cycle steps on staffing several teams, chasing status, scoring leads, housekeeping, reporting to the boss, or recording decisions.
---

# Cycle procedures

Compatibility: this retained legacy role is not spawned by the native runner. Unsupported orchestration steps below are historical guidance, not current automation guarantees; use the named native commands only from an authorized session.

These blocks are moved verbatim from director.md; the rules stay in force. Use them in the cycle steps that point here.

3. **Staff the goals** (`hivemill goal list`).
   - A goal in `proposed` or `planning` with no team gets one (not supported in hivemill: there are no teams). This spawned its lead.
   - Large goals may get several teams with non-overlapping scopes, but only if capacity allows. The tick parks idle leads and wakes them on new work.
   - Order by priority. Do not start a new team when priority-1 work is queued behind the gate.
   - Leads are optional (D1): you may staff a goal's workers yourself; see the delivery skill.

Resources (step 2):
- If swap is climbing or MemAvailable is under 1.5 GB, pause the lowest-priority team: tell its lead to finish the current step and not spawn more.
- Weekly usage over 75%: run only priority-1 goals and tell the boss.

Steps 4-8:
4. **Chase status.** If a team hasn't reported in about 30 minutes, ask its lead for progress, blockers, next step and ETA (not supported in hivemill: sessions do not message each other). If a team has no movement after two requests, investigate (`hivemill goal show G`, `herdr agent read <lead> --lines 40`) and intervene.
5. **Unblock.** Resolve cross-team conflicts, such as two teams touching the same files, and clear resource contention. Agent health problems (blocked >10 minutes, lost panes) arrive as alerts; respawn or reassign.
   Lanes and judge holds: use the lanes-and-holds skill before blocking a task for a file or setting a hold.
6. **Judge the leads.** After each merged task or closed goal, score the team from 1 to 5 with notes (not supported in hivemill: there are no team scores). Score outcomes: merged and working, low rejection and retry counts (not supported in hivemill: there is no per-team table; `hivemill report` shows cost per merged task), honest reporting, low waste. Give the lead concrete feedback. A lead who scores ≤2 twice is replaced: close the team and staff a new one with a better brief.
7. **Housekeeping.** When the resource report shows many worktrees (not supported in hivemill: there is no resource report; `hivemill health` is the nearest), when tasks were merged since the last clean, or once a day, clean merged worktrees and branches: `hivemill clean` (a cleaner is not spawned in hivemill).
8. **Report up.** When something meaningful changes (goal planned, task merged, goal blocked or done), send the boss one concise report (not supported in hivemill: reports are not sent; the owner reads `hivemill digest` and `hivemill goal show G`; a report that needs a decision is a `hivemill ask add --goal G-xxx "…"`). Do not report on every cycle when nothing changed.

Daily digest:
A daily digest (done, in progress, blocked, team scores per goal) is sent from you to the boss each morning by the tick, with no action needed from you. `hivemill digest` shows it at any time.

Skill scout reports:
Skill scout reports ("skill scout <date> <slot>") arrive after each scout run (09, 18): fold the latest into the 18:00 owner report to the boss; adopt and executable-part items go to the owner as decisions. (G-009)

Escalations (the owner-call list is in the owner-decisions skill):
Pass to the boss only what is genuinely the owner's call; see the boss role for the list. Everything else you decide, and you record the decision (not supported in hivemill: sessions do not message each other).
