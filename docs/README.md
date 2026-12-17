# Documentation

Pages about `hivemill`, the runner: a Go binary that runs one Claude Code session per task, checks it with a gate, asks a fresh judge and merges mechanically. Start with the setup page.

## Use it

- [SETUP.md](SETUP.md): install, first project, testing a fresh install.
- [first-project.md](first-project.md): a first project from start to merge.
- [option-b-runner.md](option-b-runner.md): how the runner works, its commands and config keys, disk cleanup with stale worktrees and the attic (`project gate` dry-runs a proposed gate command on a fresh clone before it sets it).
- [hivemill-planner.md](hivemill-planner.md): the planner, the boss chat and the owner queue.
- [hivemill-observability.md](hivemill-observability.md): the `hivemill obs` console and its API.
- [herdr-app-dashboard.md](herdr-app-dashboard.md): the dashboard inside the Herdr app.

## Operate it

- [hivemill-machines.md](hivemill-machines.md), [machines.md](machines.md), [machine-sync.md](machine-sync.md), [mac-mini-deploy.md](mac-mini-deploy.md): more than one machine.
- [judge-ci-gate.md](judge-ci-gate.md) and [local-gate.md](local-gate.md): CI results, local gates, the main gate and the ssh gate.
- [daily-usage-cap.md](daily-usage-cap.md), [standby.md](standby.md), [state-load.md](state-load.md): limits, standby and state.
- [run-repair.md](run-repair.md), [clean-remote-branch.md](clean-remote-branch.md): recovery, cleanup and the `hivemill branches audit` and `branches prune` reports.
- [public-text-guard.md](public-text-guard.md), [scrub-scan.md](scrub-scan.md): keeping private text out of public repositories.

## Contribute

- [contributor-flow.md](contributor-flow.md): pull requests from forks.
- [coder-rules.md](coder-rules.md), [review-rules.md](review-rules.md), [role-rules.md](role-rules.md), [planning-rules.md](planning-rules.md): the quality bar.
- [pr-descriptions.md](pr-descriptions.md), [pr-flow.md](pr-flow.md): PR text and flow.
- [tests-and-ci.md](tests-and-ci.md), [go-toolchain.md](go-toolchain.md), [diff-checklist.md](diff-checklist.md), [verify.md](verify.md): tests and checks.
- [ISSUES.md](ISSUES.md), [PUBLISHING.md](PUBLISHING.md), [RELEASING.md](RELEASING.md): issues, repository settings and releases.
- [readme-media.md](readme-media.md), [images/README.md](images/README.md), [film/README.md](film/README.md), [film/herdr/CAPTURE.md](film/herdr/CAPTURE.md), [demo/README.md](demo/README.md): screenshots and films.

## Internals

- [lanes.md](lanes.md), [lessons.md](lessons.md), [size-classes.md](size-classes.md), [risk-tiers.md](risk-tiers.md): scheduling and classification.
- [worker-guard.md](worker-guard.md), [worker-guard-go.md](worker-guard-go.md), [guard-diff.md](guard-diff.md): the worker guard.
- [sandbox-s0-audit.md](sandbox-s0-audit.md): what each launch path can reach today, and the plan for an isolation boundary.
- [skills.md](skills.md), [kit/ADD-A-SKILL.md](kit/ADD-A-SKILL.md): skills.
- [token-discipline.md](token-discipline.md), [ci-cost.md](ci-cost.md), [native-freshbox.md](native-freshbox.md): cost and fresh-box testing.
- [cursor-session-audit.md](cursor-session-audit.md), [pilot-results.md](pilot-results.md): measurements.

**Old roles** (kept to try, unsupported)

- [roles.md](roles.md): the old chat-agent roles.
- [testing.md](testing.md), [staleness.md](staleness.md), [review-workflow.md](review-workflow.md), [test-first-pilot.md](test-first-pilot.md), [per-role-plugins.md](per-role-plugins.md), [self-review.md](self-review.md): pages those roles point to.
- [old-chain-deletion-map.md](old-chain-deletion-map.md): how the Python factory was removed (done).

- Retained legacy references: [research-team](research-team.md), [verdict-carry-over](verdict-carry-over.md), [judge-hold-expiry](judge-hold-expiry.md), [lead-parking](lead-parking.md), [finishing-coders](finishing-coders.md), [verdict-gates](verdict-gates.md).
- [Setup guide redirect](adopt/ADOPT.md): the current setup guide for older links.

**Records**

- [adr/README.md](adr/README.md): architecture decision records.
- Decisions: [0001-language-policy](adr/0001-language-policy.md), [0002-sandbox-runtime-v3](adr/0002-sandbox-runtime-v3.md), [0003-macos-support](adr/0003-macos-support.md), [0004-node-esm-hivemill-ios-release](adr/0004-node-esm-hivemill-ios-release.md), [0005-self-hosted-ci-runners](adr/0005-self-hosted-ci-runners.md), [0006-worker-sandbox-assessment](adr/0006-worker-sandbox-assessment.md), [0007-hivemill-kit](adr/0007-hivemill-kit.md), [0008-resource-hygiene](adr/0008-resource-hygiene.md), [0009-option-b-runner](adr/0009-option-b-runner.md), [0010-obs-console-writes](adr/0010-obs-console-writes.md), [0011-task-isolation-boundary](adr/0011-task-isolation-boundary.md).
- `design/`: [product](design/PRODUCT.md), [console UI](design/obs-ui.md), [console gaps](design/obs-gap-list.md), [task decisions](design/obs-task-decisions.md), [task investigation](design/obs-investigation.md), [UI audit](design/obs-ui-audit.md), [UX simplification](design/obs-ux-simplification.md), [several factories](design/multi-factory.md), [factory reliability and spend controls](design/factory-reliability.md), [macOS facts](design/macos-facts-2026-11-15.md).
- Releases: [v0.4.0-announcement](releases/v0.4.0-announcement.md), [v0.5.0-announcement](releases/v0.5.0-announcement.md), [v0.5.0-linkedin](releases/v0.5.0-linkedin.md), [v0.6.0-announcement](releases/v0.6.0-announcement.md), [v0.6.0-readiness](releases/v0.6.0-readiness.md).
- [releases/v0.6.0-canary.md](releases/v0.6.0-canary.md): a readiness-flow canary for one installed runner commit.
- [releases/v0.6.0-canary-2.md](releases/v0.6.0-canary-2.md): the full-flow canary for the runtime deployed at 2026-12-08T00:33:35Z.
- [releases/v0.6.0-canary-3.md](releases/v0.6.0-canary-3.md): the full-flow canary for the runtime deployed at 2026-12-08T01:12:13Z.
- [releases/v0.6.0-final-canary.md](releases/v0.6.0-final-canary.md): the final readiness-flow canary for one installed runner commit.
- [releases/v0.6.0-test-time.md](releases/v0.6.0-test-time.md): CI job time of v0.5.0 and main, and what v0.6.0 still lacks.
- [releases/v0.6.0-docs-audit.md](releases/v0.6.0-docs-audit.md): which architecture, role, runner, guard and CLI pages were checked against main.
- [releases/v0.6.0-validation.md](releases/v0.6.0-validation.md): the docs and site refresh checked against main, with the gaps that remain.
- [pipelines/web-sample-run.md](pipelines/web-sample-run.md): a sample pipeline run.
- [analysis/flow-2026-12-07.md](analysis/flow-2026-12-07.md): partial historical flow study; model-priced estimates and measurement gaps.
- [analysis/flow-2026-12-08.md](analysis/flow-2026-12-08.md): day 2 flow study of the last 24h, compared with day 1; model-priced estimates.
- [analysis/g091-retries.md](analysis/g091-retries.md): G-091 retry and gate data for the last 14 days, by cause and day; model-priced estimates.
- [analysis/backlog-audit-2026-12-08-part4.md](analysis/backlog-audit-2026-12-08-part4.md): backlog audit part 4, verdicts for goals G-063 to G-073 and three drafts.
- [analysis/backlog-audit-2026-12-08-part2.md](analysis/backlog-audit-2026-12-08-part2.md): backlog audit part 2, a verdict for each open task of goals G-018 to G-058.
- [analysis/flow-2026-12-09.md](analysis/flow-2026-12-09.md): day 3 flow study of the last 24h, compared with days 1 and 2; model-priced estimates.
- [analysis/backlog-audit-2026-12-08-part3.md](analysis/backlog-audit-2026-12-08-part3.md): backlog audit part 3 (goals G-059 to G-062): one verdict per open task, with evidence and run order.
- [analysis/g091-prompts.md](analysis/g091-prompts.md): G-091 prompt and spec review: what the task, judge and planner texts do to cause extra rounds, rereads and long sessions.
- [analysis/retries-and-budgets-2026-12.md](analysis/retries-and-budgets-2026-12.md): G-091 synthesis: patterns, root causes ranked by cost, proposed fixes and owner decisions for retries and budget overruns.
- [analysis/flow-synthesis-2026-12.md](analysis/flow-synthesis-2026-12.md): G-078 synthesis of the three flow studies: gaps ranked by dollars and hours lost per week, fixes already on main, proposals and study cost.
- [analysis/g091-budgets.md](analysis/g091-budgets.md): budget and spend data for the last 14 days: over-budget tasks, where the money went, and what predicts an overrun.
- [analysis/backlog-audit-2026-12-08-g005.md](analysis/backlog-audit-2026-12-08-g005.md): keep, obsolete, done or owner verdict for each open G-005 task.
- [analysis/branches-2026-12.md](analysis/branches-2026-12.md): branch cleanup report: counts before, the prune plan, and the owner list, built from read-only git.
- [research/transitions-dev.md](research/transitions-dev.md): whether to adopt transitions.dev for UI transitions, with verdicts for the owner.
- [analysis/clean-disk-2026-12.md](analysis/clean-disk-2026-12.md): G-093 clean on every runner: the macOS runner finding from the code, a measured disk report for one runner, and the open items for SC5.
