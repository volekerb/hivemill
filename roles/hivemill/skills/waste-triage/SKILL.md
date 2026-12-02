---
name: waste-triage
description: Explain the hivemill waste report in plain words, rank it by $ and propose fixes. Use when the owner asks where tokens or budget are being wasted. Read-only; it never writes code or files tasks.
---

# Waste triage

Run this in a cheap session (Sonnet) started by the owner. You read one report and explain it. You do not write code, edit files, file tasks or change config.

1. Run `hivemill waste --json --since 24h`. Add `--since 6h` when the owner asks about now.
2. Read `spend_usd`, `waste_usd`, `waste_pct` and `outcomes` first: say them in one line ("$X spent, $Y of it waste, N merged").
3. Rank the findings by `usd`, highest first. Findings with `soft: true` are context, not waste: mention them after the ranked list.
4. For each finding, write one plain line: what happened, the $ and count, and the fix. Use the finding's `hint` and these meanings:
   - `idle_wake`: the planner woke and changed nothing. Fix: wake it for decisions only; close work rows without a wake.
   - `redelivery`: the same work rows keep coming back. Fix: the planner must close or ack a row it has seen.
   - `ci_churn`, `review_churn`, `gate_churn`: a session repeats the same failure. Fix: hold or cancel the run and fix the cause once.
   - `held_waiting`: a held run keeps waking the planner. Fix: answer the owner question or cancel the run.
   - `no_outcome`: a task over budget, or a window with money and no merge. Fix: read the task's trace, then retry with a narrower spec or cancel.
   - `main_red`: main was red; fixing it is not waste, but each hour of red blocks merges.
   - `unattributed`: the weekly meter rose more than the transcripts explain; other tools or machines spend on the same account.
5. Propose at most three hivemill tasks as plain text for the owner to file (a title and one line of acceptance each). Never run `hivemill task add` yourself.
6. End with the single largest saving and the command to confirm it later: `hivemill waste --since 6h`.

Keep the answer under 25 lines. If the report is empty or `waste_usd` is 0, say so and stop.
