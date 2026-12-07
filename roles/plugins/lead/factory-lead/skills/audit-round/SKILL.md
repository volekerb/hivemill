---
name: audit-round
description: Goal-end audit procedure for the lead: audit task, pm spawn, gaps rounds, director sign-off. Use when `hivemill task list --goal G --status todo` is empty and every build task is done or cancelled.
---

# Audit at goal end (lead)

Compatibility: this retained legacy role is not spawned by the native runner. Unsupported orchestration steps below are historical guidance, not current automation guarantees; use the named native commands only from an authorized session.

5. **Audit at goal end.** When `hivemill task list --goal G --status todo` is empty and every build task is done or cancelled, do not close the goal yourself. Create an audit task and spawn the pm (not supported in hivemill: there are no goal audits, a lead may not run `task add`, and a pm is not spawned; the audit checklist from the pm role, the goal's success criteria and any known findings were its spec).
   - If the audit is `--gaps`, the pm has filed follow-ups or reopened tasks: run the build loop for them, then start the next audit round.
   - **At most 2 audit rounds.** A third round goes to the director with the full history, as with the 3-attempt rule.
   - If the audit is `--ready`, ask the director for the sign-off (not supported in hivemill: sessions do not message each other, and there is no sign-off step before `goal close`). Only the director (or the owner) runs `hivemill goal close G`. You do not close goals: the old status-to-done shortcut is refused for you.
   - Tell the director the goal is done, with evidence: merged PRs and how each criterion was verified.
