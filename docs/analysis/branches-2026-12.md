# Branch cleanup report, 2026-12

Task T-2440, goal G-085. Records the state of the branches before the owner runs `hivemill branches prune --apply` (T-2392), and the plan for that run. Public text only: branch names, counts and dates.

Method: every count comes from read-only git (`git fetch --prune origin`, `git for-each-ref`, `git worktree list --porcelain`, `git branch -r --merged origin/main`, `git rev-list --count origin/main..REF`) and `gh pr list --repo volekerb/hivemill`, classified by the rules in `go/internal/hm/branches.go` (`classify`) and `go/internal/hm/branches_prune.go`. The counts do not come from `hivemill branches audit`, which the session guard denies until the runners install the T-2406 build.

## Before

Origin branches after `git fetch --prune origin`: 748 (the fetch also dropped stale tracking refs of branches already gone from origin). By prefix:

| Prefix | Branches |
| --- | ---: |
| `factory/` | 378 |
| `codex/` | 266 |
| `(no prefix)` | 44 |
| `ui/` | 19 |
| `claude/` | 18 |
| `hm/` | 10 |
| `hivemill/` | 4 |
| `flowfix/` | 3 |
| `fix/` | 2 |
| `docs/` | 1 |
| `lesson/` | 1 |
| `mac/` | 1 |
| `owner/` | 1 |

Branches with no prefix include `main`.

Local branches: 1 (`factory/t-2440`, this task). Worktrees: 1 (this task's own worktree). `git branch -r --merged origin/main` lists only `origin/main`: the repository squash-merges, so a landed branch is never an ancestor of main and `rev-list` counts its original commits as unique. That is why prune's "PR merged or closed at this head" class does the work.

## Plan

Prune deletes a branch only when it is classed DELETABLE: no keep reason applies and either a merged or closed PR has exactly this head, or the branch has no unique commits against the base branch. Counts below apply those rules to the git data.

Remote (origin), 748 branches:

| Result | Class or keep reason | Branches |
| --- | --- | ---: |
| delete | PR merged at this head | 545 |
| delete | PR closed at this head | 162 |
| delete | no unique commits vs main | 0 |
| keep | main branch (also the default and base branch) | 1 |
| keep | open PR | 8 |
| keep (owner) | unmerged commits, no PR: see Owner list | 27 |
| keep (owner) | unmerged commits, head is not the head of a PR | 5 |

Total prune would delete on origin: **at most 707** of 748 (task-database keeps may lower it, see below); it keeps at least 41 (9 by keep reason, 32 for the owner).

Local: prune would delete 0 of 1 local branches (`factory/t-2440` has a live worktree and an unfinished task) and 0 worktrees: a worktree stays with `hivemill clean`.

Not derivable from git: the keeps from the task database (reserved tasks, runs that are not over, unfinished tasks). A branch in the delete rows above whose task is still unfinished is kept by the real run, so the delete count is an upper bound. The dry run `hivemill branches prune` (no `--apply`) gives the exact figure; the owner should compare it with this plan before applying. Branches that a PR targets as its base are also kept by prune; the 8 open PRs all target main.

## Owner list

Branches with unmerged commits and no PR (open, merged or closed): 27. Format: branch, unique commits against `origin/main`, last commit date.

- `codex/guard-recovery-assets`: 16, 2026-12-02
- `codex/reap-after-persist`: 27, 2026-12-08
- `codex/review-draft-handoff`: 12, 2026-12-08
- `codex/review-native-role-migration`: 18, 2026-12-07
- `codex/site-review-media`: 17, 2026-12-08
- `codex/spec-defect-gates`: 17, 2026-12-02
- `codex/stable-channel-lifecycle`: 33, 2026-12-02
- `codex/upstream-task-filing`: 12, 2026-12-02
- `codex/ux-review-evidence-20261207`: 8, 2026-12-07
- `factory/T-0508`: 1, 2026-10-29
- `factory/T-0707`: 2, 2026-10-29
- `factory/t-0646`: 19, 2026-10-29
- `factory/t-1178`: 1, 2026-11-06
- `factory/t-1179`: 1, 2026-11-07
- `factory/t-1180`: 1, 2026-11-07
- `factory/t-1181`: 1, 2026-11-07
- `factory/t-1418`: 2, 2026-11-13
- `factory/t-1426`: 3, 2026-11-14
- `factory/t-1593`: 5, 2026-11-15
- `factory/t-1952`: 4, 2026-11-26
- `factory/t-1992`: 2, 2026-11-26
- `factory/t-2012`: 2, 2026-11-26
- `factory/t-2141`: 20, 2026-11-26
- `factory/t-2143`: 16, 2026-11-26
- `factory/t-2207`: 4, 2026-11-27
- `mac/ios-release-draft`: 1, 2026-11-14
- `ui-assets`: 15, 2026-12-08

Branches with unmerged commits whose PR is merged or closed but at a different head (also kept for the owner, not counted above as no PR): 5.

- `factory/t-0797`: 2, 2026-10-30
- `factory/t-1419`: 3, 2026-11-14
- `factory/t-2068`: 11, 2026-12-01
- `factory/t-2117`: 9, 2026-12-01
- `factory/t-2425`: 7, 2026-12-09

## After

Prune date: 2026-12-15 (owner approval of question 405, run by the boss). Measured 2026-12-17.

Reported by the boss after the prune (not re-measured): exit 0; deleted 707; refused 0; keep 213; owner 99. These are audit rows, local and remote branches together. GitHub showed 40 branches for this repository right after the prune; before it origin had 748.

Measured now with `hivemill branches audit --project factory` (330 rows) and `git ls-remote --heads origin`:

| Count | Measured |
| --- | ---: |
| Origin branches (`git ls-remote --heads origin`) | 60 |
| Audit rows, remote | 59 |
| Audit rows, local | 241 |
| Audit rows, worktree | 30 |
| Class KEEP | 71 |
| Class DELETABLE | 160 |
| Class OWNER | 99 |

Comparison: the reported deleted count, 707, has the same number as the plan's upper bound of 707 branches on origin, with 0 refused. The two are not the same unit: the plan counts origin branches only, while the reported deleted, keep (213) and owner (99) figures are audit rows, local and remote together, so they do not add up to the origin counts (748 before, 40 on GitHub right after the prune) and are not subtracted from them. They are the boss's report and were not re-measured here, so the 748 - 707 = 41 versus 40 difference is not explained by this record. The measured table is a live scan of the whole project (the audit also lists local branches and every worktree, so its 241 local and 30 worktree rows are not comparable with the 1 local branch and 1 worktree of the Before section). Origin grew from 40 right after the prune to 60 now (the audit shows 59 remote rows, one fewer than `git ls-remote`, cause not checked), so branches were created since the prune and today's KEEP and DELETABLE rows (71 and 160, mostly old local branches) are not the state at the prune. The `## Before` and `## Plan` sections and the method note above describe the pre-prune plan; the After section is the only part that uses the audit.

Branches with unique commits and no PR stay (class OWNER). The owner approved only the finished ones, those whose PR was merged or closed at that head or that have no unique commits, so the owner list above was not pruned.
