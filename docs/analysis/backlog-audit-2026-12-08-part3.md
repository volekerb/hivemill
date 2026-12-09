# Backlog audit 2026-12-08, part 3: goals G-059 to G-062

One verdict per open task, with evidence and run order. After this merges the planner keeps KEEP rows, marks DONE-ELSEWHERE rows done, cancels OBSOLETE rows and raises OWNER rows with the owner. Re-check each KEEP row against main at merge time, since main moves (for example `git ls-tree origin/main go/cmd/`). Evidence was read against `origin/main` (head `285a3a3a9` when written).

Verdicts: KEEP (real gap on main), OBSOLETE, DONE-ELSEWHERE (already on main), OWNER (product decision).

Parts 1 and 2 of this audit cover other goals and are separate files; this part covers G-059 to G-062 only.

Facts that apply to many rows:

- **Kit base is on main.** T-1860 merged as PR #920 (`fe96d5dff`): `go/internal/kit`, `go/cmd/kit-check`, `kit/skills.json`, `kit/template`, `docs/kit/ADD-A-SKILL.md`. Only one runnable kit plugin exists, `plugins/kit-spend` (with `go/cmd/hm-spend`). `git ls-tree origin/main go/cmd` has no `kit-eval`, `hm-review`, `hm-gate`, `hm-dash`, `hm-clean`, `kit-pin` or `kit-catalog`, and there is no `npm/` directory.
- **Python is gone.** The factory is Go native (`go/cmd/hivemill`), so wording like "port of Python" in older specs is history, not a gap. Nothing here is OBSOLETE only because of Python: the targets are new Go binaries.
- **hm-clean is only a safety core.** `go/internal/kit/clean/` holds only `fsx/` (T-1708, `58427d940`). The process predicates of T-1709 (`5363ef439`, `go/internal/kit/clean/procx`) were deleted by the cleanup commit `79a534f8a` (#1193), so T-1709 is "done" but its code is not on main.

## G-059: Hivemill Kit

| Id | Goal | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|---|
| T-1664 | G-059 | kit-eval runner + kit.yml on linux and darwin | todo | KEEP | No `go/cmd/kit-eval`; `.github/workflows/` has no `kit.yml`. Dep T-1860 merged (#920). | Build `go/cmd/kit-eval` and run it on `kit-spend` first. |
| T-1665 | G-059 | hm-review binary (no factory DB) | todo | KEEP | No `go/cmd/hm-review` on main. | Smallest slice: `hm-review` with `check` and `verdict`; gate and merge after. |
| T-1666 | G-059 | hivemill-review plugin | todo | KEEP | No `plugins/kit-review`; `kit/skills.json` lists only 3 third-party skills. Blocked on T-1664, T-1665. | Add plugin once both deps land. |
| T-1667 | G-059 | npx front end `npm/hivemill` | todo | KEEP | No `npm/` directory on main. | Build `add` and `list` with sha256 pin check, private and unpublished. |
| T-1668 | G-059 | kit-pin + release.yml for 4 platforms | todo | KEEP | `.github/workflows/release.yml` has no `hm-*` or `SHA256SUMS` step. | Add `kit-pin` and the 4-platform matrix after T-1667. |
| T-1669 | G-059 | hm-gate binary | todo | KEEP | No `go/cmd/hm-gate`. | Wrap `go/internal/gate` with `status` and `check`. |
| T-1670 | G-059 | hivemill-gate plugin | todo | KEEP | No `plugins/kit-gate`. | After T-1666 and T-1669. |
| T-1671 | G-059 | hm-dash binary | todo | KEEP | No `go/cmd/hm-dash`; the dashboard mod exists only inside the main plugin tree. | `snapshot` first, then `install-mod`. |
| T-1672 | G-059 | hivemill-dash plugin and wizard | todo | KEEP | No `plugins/kit-dash`. | After T-1670, T-1671, T-1667. |
| T-1673 | G-059 | kit-catalog + eval job in release.yml | todo | KEEP | No `go/cmd/kit-catalog`; no `catalog.json` in release.yml. | After T-1668 and T-1672. |
| T-1674 | G-059 | the project site: levels, catalog, video slots | blocked | OWNER | No site code in this repo; needs the site repo, the booking URL and recorded videos. | Question: which booking URL and who records the four videos? Then split the site work from the catalog-sync workflow. |

## G-060: resource hygiene (hm-clean)

The ids T-1710 to T-1729 are all in G-060; all are open or in_review (T-1708 and T-1709 are done and sit outside this range).

| Id | Goal | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|---|
| T-1710 | G-060 | config schema v1 and loader | blocked | KEEP | Marked blocked although it has no dependencies: unblock it. `go/internal/kit/clean/` has only `fsx/`; no config package. | Write the strict loader; it is the root of the chain. |
| T-1711 | G-060 | engine + CLI | todo | KEEP | No `go/cmd/hm-clean`. Dep T-1709 is done in name only: `procx` was removed in `79a534f8a`. | Restore `procx` from `5363ef439` as the first commit, then the engine. |
| T-1712 | G-060 | git-worktree and orphan-dir kinds | todo | KEEP | No kinds package on main. | After T-1711. |
| T-1713 | G-060 | local and remote branch kinds | todo | KEEP | No kinds package under `go/internal/kit/clean/` (only `fsx/`). | After T-1712. |
| T-1714 | G-060 | path-age, evidence, temp-pattern, transcript | todo | KEEP | No kinds package under `go/internal/kit/clean/` (only `fsx/`). | After T-1711. |
| T-1715 | G-060 | cache-cap and log-rotate | todo | KEEP | No kinds package under `go/internal/kit/clean/` (only `fsx/`). | After T-1711. |
| T-1716 | G-060 | simulator cleanup and container prune | todo | KEEP | No kinds package under `go/internal/kit/clean/` (only `fsx/`). The agent-side guard test already exists (T-1724). | After T-1711; scheduled-job-only privilege. |
| T-1717 | G-060 | memory kinds | todo | KEEP | No kinds package under `go/internal/kit/clean/` (only `fsx/`). | After T-1716. |
| T-1718 | G-060 | check, signals, status.json | todo | KEEP | No `status.json` writer in `go/`. | After T-1711. |
| T-1719 | G-060 | schedule install/remove/status | todo | KEEP | `launchd/` and `systemd/` hold factory units only, none for hm-clean. | After T-1718. |
| T-1720 | G-060 | machine profiles | todo | KEEP | No profiles on main. | After kinds T-1712 to T-1717. |
| T-1721 | G-060 | e2e fixture suite | todo | KEEP | No e2e suite for hm-clean. | After T-1720. |
| T-1722 | G-060 | disk alert from status.json | todo | KEEP | `git grep -i reclaimable origin/main -- go` finds nothing; no disk alert kind. | After T-1718. |
| T-1723 | G-060 | resources card with reclaimable | todo | KEEP | No `resources.json` and no `reclaimable` in `go/`. | After T-1718; confirm the card still exists in the Go obs pages first. |
| T-1724 | G-060 | guard test: agents cannot run container prune | in_review | DONE-ELSEWHERE | PR #804 MERGED, commit `dc8c00e6e`, file `go/internal/guard/docker_prune_entry_test.go`. | Mark done. |
| T-1725 | G-060 | hivemill-clean Kit plugin | todo | KEEP | No `plugins/kit-clean`. | After T-1719 and T-1720. |
| T-1726 | G-060 | macOS cross-build QA on Mac host 2 | todo | KEEP | No darwin test run of hm-clean exists (nothing to run yet). | After T-1721. |
| T-1727 | G-060 | rollout, Mac host 1 | todo | OWNER | Spec says gated on a product decision. | Question: after the plan-only report, do you approve the first automatic apply on Mac host 1? |
| T-1728 | G-060 | rollout, Mac host 2 | todo | OWNER | Spec says gated on a product decision. | Question: explicit go for the first apply on Mac host 2? |
| T-1729 | G-060 | rollout, third machine (memory-only) | todo | OWNER | Spec says gated on a product decision. | Question: is the memory-only profile wanted on that machine at all? |

## G-061: diff-triggered checklist

| Id | Goal | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|---|
| T-1740 | G-061 | evidence review of the FAIL mining report | todo | KEEP | Dep T-1739 is in_progress; no mining report on main. | Run when T-1739 lands. |
| T-1741 | G-061 | 3-agent disprove pass | todo | KEEP | Depends on T-1740 and T-1744 (done). No candidate list yet. | Run after T-1740; one pass only. |
| T-1746 | G-061 | `ci/diff-checklist.json`, mode observe | todo | KEEP | `git ls-tree origin/main ci` has no `diff-checklist.json`. Tool is on main (T-1744, `780898b4a`, #810). | After T-1741. |
| T-1752 | G-061 | prcheck check `checklist` | todo | KEEP | `git grep -i checklist origin/main -- go/internal/hm/prbody.go` finds nothing; `go/internal/checklist` is the library only. | Add the PR-body check in observe mode. |
| T-1753 | G-061 | false-positive review of observe data | todo | KEEP | No observe data yet; blocked on T-1746, T-1749, T-1752. | Time-gated: run after enough PRs. |
| T-1756 | G-061 | switch checklist to enforce | todo | KEEP | `docs/diff-checklist.md:18` shows `"mode": "observe"`. Approval is part of the task. | After T-1753. |
| T-1758 | G-061 | measure 2+ round share 14 days after enforce | todo | KEEP | Needs `pr-flow` (`go/cmd/pr-flow`, on main) and 14 days of data. | After T-1756 plus 14 days. |

## G-062: verify skill

| Id | Goal | Title | Status | Verdict | Evidence | Next step |
|---|---|---|---|---|---|---|
| T-1747 | G-062 | verify core: cli and mod modes | in_review | DONE-ELSEWHERE | Commit `2cae041e8` (#1370) adds `go/cmd/verify`, `go/internal/verify`, `docs/verify.md`; PR #812 is CLOSED (superseded). | Mark done. |
| T-1751 | G-062 | verify web mode | todo | KEEP | `go/internal/verify/flags.go:102` returns "web mode is not implemented yet". CDP package exists (T-1743 done). | Implement web mode with `go/internal/cdp`. |
| T-1755 | G-062 | verify skill in coder and QA plugins | todo | KEEP | `roles/plugins/coder/coder-skills/skills/` has no `verify` skill. | Can start now for cli and mod modes; web mode follows T-1751. |
| T-1759 | G-062 | stress test 20 runs per mode | todo | KEEP | No stress harness on main. | After T-1755. |
| T-1761 | G-062 | false-positive review of observe traces | todo | KEEP | No observe traces yet. | Time-gated after T-1759. |
| T-1762 | G-062 | enforce `## Verify` for QA PASS | todo | KEEP | No `## Verify` rule in the QA verdict code. | After T-1761. |
| T-2123 | G-062 | ship PR #812 | todo | DONE-ELSEWHERE | Same as T-1747: `2cae041e8` (#1370) merged the work; PR #812 is CLOSED. | Mark done (redundant with T-1747). |

## Summary

Extra note: T-1749 (G-061, in_progress; it is a dependency of T-1753, so mark it done first) is outside the requested id list but is already on main: PR #850 is CLOSED and the skill is on main as `roles/plugins/coder/coder-skills/skills/diff-checklist`, commit `0b48fff1d` (#1367). The planner can mark it done.

Counts (45 rows: 11 + 20 + 7 + 7):

| Verdict | Count | Ids |
|---|---|---|
| KEEP | 38 | G-059: 10 (all but T-1674); G-060: 16 (T-1710 to T-1723, T-1725, T-1726); G-061: 7; G-062: 5 (T-1751, T-1755, T-1759, T-1761, T-1762) |
| DONE-ELSEWHERE | 3 | T-1724, T-1747, T-2123 |
| OWNER | 4 | T-1674, T-1727, T-1728, T-1729 |
| OBSOLETE | 0 | none: every target is a new Go binary or feature not yet on main |

Run order for KEEP ids (dependencies respected):

0. External prerequisite: T-1739 (in_progress, G-061) must land before T-1740.
1. G-060 chain: T-1710, T-1711 (restore `procx` first), T-1712, T-1713, T-1714, T-1715, T-1716, T-1717, T-1718, T-1719, T-1720, T-1721, T-1722, T-1723, T-1725, T-1726.
2. G-062 (T-1755 may start in parallel with T-1751 for cli and mod modes): T-1751, T-1755, T-1759, T-1761, T-1762.
3. G-061 (first mark T-1749 done): T-1740, T-1741, T-1746, T-1752, T-1753, T-1756, T-1758.
4. G-059: T-1664, T-1665, T-1669, T-1671, T-1666, T-1667, T-1668, T-1670, T-1672, T-1673.

Goal closure:

- G-059: do not close. No task is obsolete; most of the kit is still to build.
- G-060: do not close. Nothing is cancelled; only T-1724 is done elsewhere.
- G-061: do not close. T-1749 is already on main, but the rest is the live plan.
- G-062: do not close. Once T-1747 and T-2123 are marked done, the goal still has web mode, the skill, stress test and enforce.
