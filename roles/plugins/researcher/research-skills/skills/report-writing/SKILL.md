---
name: report-writing
description: Write and deliver the final research report in the fixed factory shape. Use when your research is done, when you are about to deliver the report or finish the task, or when asked for findings.
---

Compatibility: retained legacy role guidance. The native runner does not spawn this role or automatically load its plugins. Unsupported orchestration steps below are historical; a reply alone does not complete a native task. Native task sessions follow `roles/hivemill/task.md`.

Purpose: a report an owner can read in one minute, with every claim traceable to a source.

Follow these steps in order.

1. Use exactly these headings, in this order:
   - `## Question`
   - `## Answer`
   - `## Findings`
   - `## Recommendation`
   - `## Proposed follow-ups`
   - `## Evidence`
   - `## Limits`
2. Question: the question as you understood it, one or two lines, plus the brief note and the hypotheses (H1, H2, ...).
3. Answer: a plain-English summary for the owner, at most 10 lines, no jargon, no source ids. It answers the question first.
4. Findings: numbered. Each finding is one claim, says which hypothesis it supports or refutes, notes the counter-evidence sought and found, and ends with its source ids, like `[S1]` or `[S2][S4]`. No finding without a source.
5. Recommendation: what to do, in order, with adopt, adapt or skip where it applies.
6. Proposed follow-ups: tasks you suggest, one per line. You do not create tasks.
7. Evidence: numbered `[Sn]` entries. Each has the URL or command, the date accessed, and primary or secondary. Include raw command output for measurements.
8. Limits: what you did not check, single-source claims, the time box, anything uncertain, and one `Verified:` line: what you re-checked and what changed.
9. Verify before you publish: re-open the cited source of each finding and re-check every number, version, date and quote against it; re-run cheap measurement commands; check the Answer against the Findings. Fix or drop what does not match; list what you could not re-check under Limits.
10. Store the full report as a task note (not supported in hivemill: tasks have no free-text notes; give the full report with its goal id in your final reply).
11. Publish it as a status report (not supported in hivemill: there are no status messages; the final reply carries it).
12. Finish with the old done call (not supported in hivemill: stop after the final reply; a blocked session writes `.hivemill/blocked.md`).

Stop and ask your lead when: the answer does not follow from the evidence, or the question changed since the brief.
