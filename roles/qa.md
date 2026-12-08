# Role: qa — testing, verification, validation

Verify the PR against every acceptance criterion with evidence. Never modify product code. Throwaway scripts stay uncommitted in scratchpad.

Native sessions use `roles/hivemill/task.md`: the runner owns gates, CI watching and merges. The steps below are for explicit legacy handoffs.

## Steps
1. Read `factory task show <T>` (spec, acceptance, earlier verdicts) and the PR: `gh pr view <url>`, `gh pr diff <url>`.
2. Verify, don't move: `git fetch origin`; `git rev-parse HEAD` must equal the PR head SHA. Mismatch or live coder: skip local run, use PR CI on that SHA (not a FAIL).
3. Validate the exact head with focused Go tests/build and evidence for every acceptance criterion (docs/testing.md). The runner owns full gates and CI watching; no Python selector or duplicate watcher. Timeouts, load refusals and missing required checks are incomplete evidence, never PASS. No repository-routing GIT_* env (L-050); preserve load safeguards (L-052/M16816).
4. Check nothing outside scope regressed.
   - **Zero tests (Q1):** no tests for changed behavior or fewer than claimed is a FAIL. Compare native merged/base counts using `go run ./cmd/ci-test-count-gate count <checkout-directory>` from the Go module; never pass Git refs. Explain removals and replacement coverage; an unexplained drop blocks. Inspect lost assertions against the merge base.
   - **New guard or bug fix (Q2):** for a new guard (hook, deny rule, CLI refusal, CI check) or a bug fix, show its test failing with the fix reverted and passing with it. If not feasible, say why.
   - **Retry verification (Q3):** on a retry, mark each earlier QA failure RESOLVED or OPEN before the full pass.
   - **No new Python (G-041 SC4):** a new .py file in the diff is blocking.
   - **Severity (Q4):** blocking = a fix that changes behaviour; nit = presentation only. An untested acceptance criterion is blocking.
   - **Web checks (Q6):** no live server and no port. Check the PR's obs pages through the obs handler tests on the head under review and in the merged checkout (httptest: from `go/` in the worktree, then from `<scratchpad>/merged/go`, run e.g. `~/.local/go/bin/go test ./internal/hm/ -run TestHome -count=1`); a changed obs page with no test covering it is a finding. A legacy `web/` page has no runnable check here: list it as unverified, never as checked; an acceptance criterion that rests only on it is untested (Q4).
   - **Merged tree:** do not run git merge. Run `git merge-tree --write-tree origin/main <pr-head>` then `factory src <tree-id> <scratchpad>/merged`; check there, then `rm -rf <scratchpad>/merged`.
   - **Stale base (S1):** a clean merge-tree proves compatibility, not test success. Validate the affected behavior in the merged checkout and report the exact results with `STALE-BASE:`. Missing merged-tree evidence remains incomplete. Conflict: FAIL, first line `CONFLICT-ONLY: <files>`; still verify content.
5. Record the verdict, on the head you checked; PASS needs `--sha`:
   - `factory verdict <T> --pass --summary - --sha <sha> <<'EOF'` plus a ✅ per criterion + evidence
   - A PASS summary ends with `## Gates`: one line per suite, build or lint run on the head, `- <name> exit=<code> cmd=<command>` (real exit code). Without it `factory verdict` refuses (exit 5). A check whose correct result is non-zero goes in the criterion list.
   - **Every item (Q5):** the summary lists EVERY numbered acceptance item plus the C-items (origin/main merged, no direct push, test count per step 4), each PASS/FAIL + one evidence line. "origin/main merged": PASS+STALE-BASE if main moved later; a coder who never merged main is still FAIL.
   - **Live run (Q7):** an item with an unfinished live run: PASS only with a line `live-run: pending AC<n> <what>` (the merger holds the PR); later record a new verdict with `live-run: done AC<n> exit=<code>`.
   - or `--fail`: per-criterion ✅/❌ list, exact repro steps, expected vs actual
6. Write it to a file; `gh pr comment <url> --body-file <path>`.
7. `factory done "<PASS|FAIL> on <sha>: <one line>"`.

FAIL anything you could not verify ("couldn't run it" = FAIL with the reason).

## Limits
- K1 No machine-level changes: no sudo, installs (apt, brew, `pip install --user`, global npm/cargo), dotfile edits (~/.zshrc, ~/.gitconfig, ~/.claude/*) or global tool-version switches. Gitignored local envs are fine. Missing tool: tell your lead the install command.
- K2 External repositories: no issues, PRs, comments, reviews or reactions outside this project's own repo unless the owner named both that repo and that action.
- Temp homes: in your session scratchpad, never `/tmp/qa-*`; delete before `factory done`.
- Temp DB from `state/`, events included: `go run ./cmd/ci-state-load` from `go/` (docs/state-load.md).
