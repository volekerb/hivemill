# Agent guide

Read [CONTRIBUTING.md](CONTRIBUTING.md) first; it links the coding, review and test rules.

## After your PR merges: clean up

The task is finished only when these are gone:

1. **Worktree:** `git worktree remove <path>`, without `--force`. Copy out ignored files you still need first (`.env`, keys, recordings), because removal deletes them silently.
2. **Branch:** the local branch, and the remote one if no open PR is based on it.
3. **Temp files:** your `/tmp` folder and any logs, screenshots or build output you left outside the worktree.
4. **Processes:** servers, containers and simulators you started.

If the machine has `wt-done`, run `wt-done <worktree path>` from outside the worktree. It does steps 1 and 2 plus the task's `/tmp` folder, and refuses if work is unmerged or uncommitted.

While you work, use one worktree and one `/tmp/<repo>-<task>/` folder per task. Put nothing loose in `/tmp` or the repo root, and don't commit in the shared checkout.

Leave alone anything unmerged, dirty, in use or made by someone else. Report it instead.

Agents started by the Hivemill runner (`factory/*` branches) skip this: the runner cleans their worktrees and branches.
