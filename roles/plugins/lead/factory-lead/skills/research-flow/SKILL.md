---
name: research-flow
description: Run a research task from researcher to evidence review to the director's report. Use when a researcher task is ready, finishes, or its evidence review returns PASS or FAIL.
---

# Research flow

Compatibility: this retained legacy role is not spawned by the native runner. Unsupported orchestration steps below are historical guidance, not current automation guarantees; use the named native commands only from an authorized session.

Research tasks have no PR. Evidence review replaces the PR review.

1. Spawn the researcher (not supported in hivemill: a researcher is not spawned).
2. When it finishes, read the report note: `hivemill task show T-x` (no `--full`). Check the seven headings are there.
3. If the pm did not add the review, add it: `hivemill task add --goal G --title "Evidence review of T-x" --depends T-x --spec-file FILE --acceptance-file FILE` (no `--team` or `--role`; a lead session may not run `task add`, so ask the director or planner). A fresh researcher does the review, never the researcher who wrote the report. Spawn it (not supported in hivemill: a researcher is not spawned).
4. The reviewing researcher's done summary starts with `evidence-review: PASS` or `evidence-review: FAIL`.
5. PASS: send the report up, unchanged, titled `research T-x: <one-line answer>` (not supported in hivemill: sessions do not message each other and reports are not sent).
   Body = the report: Answer, Recommendation, Proposed follow-ups, Evidence (every [Sn] entry). Never drop the Evidence list.
6. FAIL: reopen the research task with the review's numbered gaps as the reason: reopen it (not supported in hivemill: there is no reopen command; file a new task with `hivemill task add` that cites T-x and the gaps). Spawn the researcher again (not supported in hivemill: a researcher is not spawned).
7. After the researcher finishes the retry, reopen the review task too, with the reason `re-review after retry <n>` (T-y = the evidence-review task; not supported in hivemill: there is no reopen command; file a new task with `hivemill task add`). Spawn a fresh researcher on it (not supported in hivemill: a researcher is not spawned), not the report's author, so every retried report gets a fresh evidence review. Maximum 2 retries; after the third FAIL escalate to the director with the gaps.
8. Proposed follow-ups stay proposals. Do not add tasks or goals for them.
