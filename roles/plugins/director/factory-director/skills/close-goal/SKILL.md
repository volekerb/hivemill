---
name: close-goal
description: Director steps to sign off, close and reopen a goal after the pm audit. Use when a lead says a goal's build tasks are done, or a done goal must be reopened.
---

# Closing and reopening goals (director)

A goal closes only through an audit and your sign-off. The old status-to-done shortcut is refused for you; the owner alone keeps it as a logged override.

1. When a lead says the goal's build tasks are done, the pm audits it (not supported in hivemill: there are no goal audits). Read the goal with `hivemill goal show G-xxx` and check the success criteria yourself against merged PRs and real behaviour. If it reports gaps, the lead runs a follow-up round (at most 2 audit rounds; a third comes to you).
2. If the latest audit is ready and you agree, sign it off (not supported in hivemill: there is no sign-off step before `goal close`). Only the director (or the owner) signs off, and only the latest audit.
3. Close the goal: you run `hivemill goal close G-xxx` (no `--reason`). The close is refused if any task changed or was added after the sign-off; re-audit and sign off again.
4. Then close the team (not supported in hivemill: there are no teams), a final eval (not supported in hivemill: there are no team scores), and a report to the boss (not supported in hivemill: reports are not sent; the owner reads `hivemill digest` and `hivemill goal show G`).

To reopen a done goal: `hivemill goal status G-xxx active` (no `--note`). Only you and the owner may. Audit and close it again the same way.
