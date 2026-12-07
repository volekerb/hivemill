---
name: utilization
description: How to measure and raise worker utilization, check goal starvation and report the utilization line (director rules R1-R6, G-018). Use when running the cycle utilization check, when workers are under target, a P1 goal has no worker, a lead is idle, or when writing a report to the boss.
---

# Utilization

Compatibility: this retained legacy role is not spawned by the native runner. Unsupported orchestration steps below are historical guidance, not current automation guarantees; use the named native commands only from an authorized session.

Purpose: keep real workers busy and every active goal progressing (rules R1-R6 in director.md).

Follow these steps in order.

1. Read the live worker and lead counts from the resource report (not supported in hivemill: there is no resource report; `hivemill health` is the nearest). Only if it is missing, count from the agent list (not supported in hivemill: there is no agent list; `hivemill run status` shows runs).
2. Compute: W = coder+qa+reviewer+pm live, L = leads, J = judges, HQ = boss+director, Q = queued. Target W >= min(10, 60% of `max_live_agents`); L + J <= 1/3 of live slots.
3. Write the line: `live 22: workers 11 / leads 4 / judges 3 / HQ 2 / queued 5; P1 goals without workers: none`.
4. Starvation (R2): list active goals with `hivemill goal list --status active`; for each P1 goal check that a worker is live or queued on it. A starved goal: `hivemill task list --startable` (all goals; it takes no `--goal`), then start the worker with `hivemill run T-xxxx`.
5. Idle lead with no work: ask it to park (not supported in hivemill: there are no leads and no panes to hand back), or close its team if the goal is done (not supported in hivemill: there are no teams).
6. Judge waiting on CI (R5): `gh pr checks <url>`; if not all green on the current head, stop the judge (not supported in hivemill: the runner starts the judge and waits for CI itself). Never more than 3 judges.
7. Start queued workers, P1 goals first: `hivemill run T-xxxx` (the runner, `hivemill daemon`, starts todo tasks itself; `hivemill task list --blocked` says why one waits). Never change a cap to make room (R4).
8. Lead with ready tasks and no action for 30 min: nudge it (not supported in hivemill: sessions do not message each other). At 45 min: relaunch it fresh (not supported in hivemill: no relaunch).
9. Keep the queue full (R3): when a goal has fewer than 2 ready tasks, ask its lead for specced tasks.
10. Start every report to the boss with the line from step 3.

Stop and escalate: a cap or setting change seems needed (cite the owner M-id and ask the boss); a breach happened (report it to the boss the same cycle).
Source: owner order 2026-10-27, M6373, M6377.
