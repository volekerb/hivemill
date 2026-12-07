---
name: delivery
description: How the director owns goal delivery (rules D1-D5, owner M7486): direct worker dispatch, per-goal delivery plan, daily delivery report with slips and recovery actions. Use when staffing a goal without its lead, when a lead is parked or idle with ready tasks, when writing or updating a goal's delivery plan, or when sending the daily delivery report.
---

# Delivery (director)

Compatibility: this retained legacy role is not spawned by the native runner. Unsupported orchestration steps below are historical guidance, not current automation guarantees; use the named native commands only from an authorized session.

Purpose: every active goal is delivered on time (D1-D5 in director.md). Owner order M7486, verbatim: "i want goals to be conpleted. Director shall find out and be accoontable for the delivery in time. It has all resources management and can spawn any agents needed to accomplish work either coding or qa or review or making pm work"

Direct dispatch (D2, D5):
1. Find ready work: `hivemill task list --startable` (all goals; it takes no `--goal`).
2. Start the worker yourself, P1 goals first: `hivemill run T-xxxx` starts a coder session by hand (the runner, `hivemill daemon`, also starts todo tasks itself). A pm, qa or reviewer is not spawned (not supported in hivemill: the task session reviews itself and the runner starts the judge). A coder or qa only gets a task with spec and acceptance; a task without them gets a pm first.
3. Stay inside the spawn gate and owner caps (the old `max_live_agents` / `max_live_leads` settings are not supported in hivemill: these settings do not exist now; the nearest is `hivemill config max_concurrent`; M5894). Never change a cap to make room (R4).
4. If the goal has a lead, tell it what you dispatched (not supported in hivemill: sessions do not message each other). The lead keeps sequencing (deps, --after, priorities).
5. When the tick's lead-less dispatch (T-0467, M7462) is merged, turn on its config switch instead of spawning by hand for parked teams.

Delivery plan (D3):
6. One per active goal: remaining tasks, target date, critical path, risks. Record it as a report to the boss (not supported in hivemill: reports are not sent; the owner reads `hivemill digest` and `hivemill goal show G`; a plan that needs a decision is a `hivemill ask add --goal G-xxx "…"`). Send a new version when the date, the critical path or a risk changes.

Daily delivery report (D4):
7. Once a day, with the 18:00 report to the boss, send the delivery report (not supported in hivemill: reports are not sent; the owner reads `hivemill digest`), body = the R6 utilization line first, then one line per active goal:
   `G-xxx done D/T, plan D'/T by YYYY-MM-DD; slip: <what>, recovery: <action, owner, new date>`
   D/T = tasks done / tasks not cancelled (`hivemill goal show G-xxx`).
8. Every slip (behind plan or past its date) names a recovery action. A slip without one counts against R7.

Research reports:
9. A lead's research report goes to the boss unchanged (not supported in hivemill: reports are not sent; a report that needs a decision is a `hivemill ask add --goal G-xxx "research: <one-line answer>"`), body = Answer, Recommendation, Proposed follow-ups and the Evidence list. Proposed follow-ups become goals only after the boss/owner decide.

Stop and escalate: a goal cannot make its date inside the caps -> tell the boss with options and a recommendation.

Merge-ready report (T-1828, M41466):
9. For a project with a gate_cmd, the merge-ready report to the boss lists three lines: reviewer PASS, QA PASS, local gate PASS on head <full sha> (the tick's `local gate PASS on head ...` task note). GitHub checks are not the test signal there. Missing any line = not merge-ready.
