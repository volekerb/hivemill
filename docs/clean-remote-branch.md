# `factory clean --remote-branch`

> Describes the old chat-agent roles, kept to try and unsupported ([roles.md](roles.md)). It is not part of `hivemill`; commands and pages it names may no longer exist.

`factory clean --remote-branch NAME [NAME...] [--dry-run]` (the flag may repeat) deletes stale `factory/*` branches on `origin` so nobody needs raw `git push --delete`. Allowed: director, cleaner, owner; other workers exit 3.

## Safety checks (all must pass, else the name is refused)
1. The name matches `^factory/[A-Za-z0-9._/-]+$`, is at most 200 chars and passes `git check-ref-format refs/heads/<name>`. `main`, `state`, `HEAD` and anything outside `factory/` are refused.
2. The branch exists on origin (`git ls-remote`); its head is H.
3. `gh pr list --state all --head <name> --limit 100` yields same-repo PRs only (fork PRs are ignored; none left = refuse). Any OPEN PR refuses. Otherwise the PR whose `headRefOid` equals H is used (newest if several); none means refuse (this catches a branch force-pushed after its PR closed). That PR must be MERGED or CLOSED.
4. `refs/pull/<n>/head` on origin equals H, so the content stays recoverable after the delete.
5. No worktree has the branch checked out, no task with `branch == name` is non-terminal (not done/merged/cancelled), and no queued/starting/live agent works on such a task.

### Stray branches
A `factory/<task-id>` branch that fails check 3 only because no PR has it as head (e.g. `factory/T-0361` pushed beside `factory/t-0361`) is still deletable when no OPEN PR exists for that task id (case-insensitive) and its head is an ancestor of, or equal to, the head of a MERGED PR for the same task id whose `refs/pull/<n>/head` on origin equals that head. Check 5 still applies. The table and the `branch-deleted` event carry the evidence (branch sha, PR number, PR head). If no merged PR covers the branch, the original refusal stands.

Any git or gh error, timeout (60 s), bad JSON or empty answer refuses. All git calls use the hardened helper.

## Action
`git push --porcelain --force-with-lease=refs/heads/<name>:<H> origin :refs/heads/<name>`; the lease pins H, so a branch that moved after the check is not deleted. A non-zero exit or output without a `[deleted]` line refuses with `push failed`. The local branch is deleted only if it equals H or is an ancestor of H; otherwise it is kept and reported.

## Output and log
A per-name table (`branch`, `result`, `reason`) and a total line; exit 4 if any name is refused. `--dry-run` runs the checks and changes nothing, logs nothing. Events: `branch-deleted` `{name, sha, pr, pr_state}` and `branch-delete-refused` `{name, reason}`.

This describes the legacy Python command. Native `hivemill clean [--dry-run]` cleans local worktrees and eligible local branches; it has no `--remote-branch` mode. `TestCleanPreservesRemoteRefs` verifies that native cleanup preserves remote refs, including newer branch tips and PR refs. `TestLegacyRemoteCleanGuardPermissions` preserves the old command's guard permission checks even though the legacy command implementation is retired.

## `hivemill branches audit`

This section describes the current `hivemill`, not the legacy command above. `hivemill branches audit [--project ID] [--json]` reports every `origin` branch, local branch and worktree of each project repo (those with a repo path and a GitHub repo), or of one project. It deletes nothing, and it does not push, prune or write refs; its only write is fetching commit objects the local repo does not have yet. If a git or `gh` listing fails, it reports an error instead of a partial result.

Each row has the name, location (`remote`, `local` or `worktree`), short head hash, PR number and state (same-repo PRs only), count of commits unique against the base branch, class and reason; totals by class and location follow. A commit whose patch, or a branch whose whole diff, landed on the base branch after the branch forked is not unique, so squash-merged work counts as merged. Whitespace counts, and a change that the base branch took back does not count as landed. Projects that share a repository are audited once. `?` (`-1` in JSON) means the count is unknown.

| Class | When |
|---|---|
| `KEEP` | The main, default or base branch; the head or base of an OPEN PR; the branch of a reserved task, of a task with a run that is not over, or of an unfinished task; a worktree that `hivemill clean` keeps, would save to the attic first or does not manage, and its branch. |
| `DELETABLE` | Not kept, and the PR whose head equals the branch head is MERGED or CLOSED, or the branch has no unique commits. |
| `OWNER` | Not kept or deletable: unique commits with no PR for this head, or the commits could not be compared. For the owner to decide; never to delete automatically. |

## `hivemill branches prune`

`hivemill branches prune [--project ID] [--apply] [--remote|--local|--all] [--json]` deletes the branches that `branches audit` classes `DELETABLE`, and only those. It follows the same safety design as the legacy remote clean above. Without `--remote` or `--local` it prunes both places (`--all` says the same).

- **Dry run by default.** It prints what it would delete, what it keeps and why, the `OWNER` list (branches with unmerged commits and no PR for this head, which it never deletes), and the counts of remote branches, local branches and worktrees before and after. Nothing changes and no event is recorded without `--apply`.
- **`--apply` is owner-only.** Only the owner and the coordinator (director, boss) may run it. A task, coder, planner or unknown session is refused (exit 3). The dry run is allowed wherever the audit is.
- **Re-checks at delete time.** Right before the first delete the audit runs again, and a branch is deleted only if it is still `DELETABLE` at the same head `H`: no open PR, no reserved or unfinished task, no live run, no worktree kept by `hivemill clean`. Then, per remote branch: the name is valid and is not `main`, the default or the base branch; `origin` still has the branch at `H`; when a PR is the proof (the branch has unique commits), `refs/pull/N/head` on origin equals `H`, so the content stays recoverable.
- **Remote delete** is `git push --porcelain --force-with-lease=refs/heads/NAME:H origin :refs/heads/NAME`. A branch that moved after the check is refused by the lease, not deleted.
- **Local delete** is `git branch -D`, only for a `DELETABLE` local branch at the audited head that no worktree has checked out. Worktrees stay with `hivemill clean`.
- **Events:** `branch-deleted` `{name, location, head, pr, pr_state, why}` and `branch-delete-refused` `{name, location, head, reason}`, one per branch.
