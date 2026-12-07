---
name: blocked-worker
description: Answer a worker that is stuck on a permission dialog without changing the owner's settings. Use when a "blocked >10 min" alert arrives, a worker waits on a permission dialog, or a worker asks about "don't ask again" or adding a directory.
---

# Blocked worker

Compatibility: this retained legacy role is not spawned by the native runner. Unsupported orchestration steps below are historical guidance, not current automation guarantees; use the named native commands only from an authorized session.

Deny a stuck worker's permission dialog once, so it keeps working and the owner's user settings stay untouched (L-021).

Follow these steps in order.

1. Read the alert body. The pane tail shows what the worker is waiting on.
2. Decide what the dialog asks for. Dialog options 1 and 2 ("don't ask again", "add directory") change the owner's user settings for every session. A settings change is the owner's call, never the worker's or yours.
3. If it is a permission dialog for something inside the worker's worktree or scratchpad that the task really needs, escalate to the director with what it needs and the task id (not supported in hivemill: sessions do not message each other; a blocked task session writes `.hivemill/blocked.md`). Do not unblock until the director answers.
4. If it is any other permission dialog (a read or write outside the worktree and scratchpad, a command the worker does not need), deny it once with the reason `L-021: <what was denied>` (not supported in hivemill: there is no command to answer a session's permission dialog; the old unblock command did it).
   - It sent an UNBLOCK decision message, pressed Esc (the dialog's No) and nudged the worker to read its inbox. The worker kept running; the pane, the task and the stop flag were untouched.
   - Its dry run showed the steps and changed nothing (not supported in hivemill: there is no command to answer a session's permission dialog).
5. Check the worker moved on: `hivemill task show T` after a minute or two (the old agent list is not supported in hivemill: there is no agent list; the director's `hivemill run status T` shows runs).
6. If the worker is blocked again on the same thing, or the pane is not a permission dialog, stop it: `hivemill run stop T` (names the task, where the old factory stopped a worker by name; no `--reason`; a lead may not run `run`, so ask the director). Then respawn per the spec-change and fix-loop skills; do not repeat their steps here.
7. Never tell a worker to pick option 1 or 2, and never type into a worker pane yourself.

Stop and escalate when:
- the dialog asks for a settings change the task needs: the director decides with the owner.
- the target is a lead, director or boss: the old unblock refused it (L-019).
- you are unsure what the pane shows: ask the director before anything else.

Sources: L-021, M1767.
