---
name: close-goal
description: Director steps to sign off, close and reopen a goal after the pm audit. Use when a lead says a goal's build tasks are done, or a done goal must be reopened.
---

# Closing and reopening goals (director)

Compatibility: this retained legacy role is not spawned by the native runner. Unsupported orchestration steps below are historical guidance, not current automation guarantees; use the named native commands only from an authorized session.

A goal closes only through an audit and your sign-off. The old status-to-done shortcut is refused for you; the owner alone keeps it as a logged override.

1. When a lead says the goal's build tasks are done, the pm audits it (not supported in hivemill: there are no goal audits). Read the goal with `hivemill goal show G-xxx` and check the success criteria yourself against merged PRs and real behaviour. If it reports gaps, the lead runs a follow-up round (at most 2 audit rounds; a third comes to you).
2. If the latest audit is ready and you agree, sign it off (not supported in hivemill: there is no sign-off step before `goal close`). Only the director (or the owner) signs off, and only the latest audit.
3. Close the goal: you run `hivemill goal close G-xxx` (no `--reason`). The native close refuses open tasks; it does not enforce the legacy audit/sign-off protocol. Re-check the success criteria and changed work before closing.
4. Then close the team (not supported in hivemill: there are no teams), a final eval (not supported in hivemill: there are no team scores), and a report to the boss (not supported in hivemill: reports are not sent; the owner reads `hivemill digest` and `hivemill goal show G`).

To reopen a done goal: `hivemill goal status G-xxx active` (no `--note`). Only you and the owner may. Audit and close it again the same way.
