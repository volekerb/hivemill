# Set up a project and its first task

Use this guide on a factory that already runs Hivemill. The console can turn
registered projects on or off and edit supported settings. Repository
registration and filing a new goal or task happen in the terminal.

The path is: choose the factory, verify the checkout and its checks, register the
project, file a draft task, review the effective settings, then start work. A
successful registration or spec lint does not prove that the project builds or
that a task will reach merge.

## Choose the factory

Open your own terminal on the factory's coordinator, under the account that runs
Hivemill. A session worker and the All factories hub are not setup destinations.
With several factories, repeat setup only on the one that should own this
project's goals, tasks and database.

Use that factory's existing home. Replace the example path before running:

```sh
export FACTORY_HOME="$HOME/hivemill-home"
hivemill --version
hivemill config obs_label
hivemill project list
```

Check that the label and registered projects match the factory you intended.
An empty label is allowed; the home and coordinator still determine the factory.
If no factory is installed yet, complete the [runner quickstart](../README.md#quickstart)
and [supervision setup](option-b-runner.md#supervision) first. Do not initialize a
second home just to make an existing factory's project list appear.

## Verify the repository, checkout and gate

Choose a new lower-case project ID. The checkout must already exist on the
coordinator, its `origin` must be the intended GitHub repository, and the base
branch must exist there. Replace these examples with your project's values:

```sh
hm_project=app
hm_repo=OWNER/NAME
hm_checkout="$HOME/src/app"
hm_base=main
hm_gate='make test'

gh auth status
git -C "$hm_checkout" remote get-url origin
git -C "$hm_checkout" status --short
git -C "$hm_checkout" fetch origin
git -C "$hm_checkout" rev-parse --verify "origin/$hm_base"
```

Confirm that the origin names `hm_repo`, and resolve unexpected local changes
before using this checkout. `project add` checks that the directory exists; it
does not validate the remote, install dependencies, or run the gate for you.

Use a bounded, noninteractive gate appropriate to the repository, such as its
existing `make test` target. Verify it from a clean clone of the base branch under
the same account. Run any dependency setup documented by that repository before
the gate:

```sh
hm_check_dir=$(mktemp -d)
git clone --branch "$hm_base" "https://github.com/$hm_repo.git" "$hm_check_dir/repo"
cd "$hm_check_dir/repo"
bash -c "$hm_gate"
```

Continue only when the command exits successfully. Keep the clone and output if
you need to investigate a failure. The runner later runs the recorded gate in
each task's clone using Bash, with its configured timeout and without Claude or
GitHub tokens in the gate environment. A test that relies on credentials from
your interactive shell needs a suitable local test setup.

## Register the project

```sh
hivemill project add "$hm_project" --repo "$hm_repo" --path "$hm_checkout" \
  --base "$hm_base" --gate "$hm_gate"
hivemill project list
hivemill config projects
```

The list should show the project ID, repository, checkout, base and exact gate.
Registration does not add the ID to the enabled `projects` configuration. Leave
the new project off while preparing its first task. If the ID already exists,
inspect its recorded values; do not assume that `project add` updated it. To change
only the gate of an existing project, use `hivemill project gate ID --gate CMD`.
It first runs the command in a fresh clone of the base branch and refuses one that
fails there; `--no-check` (owner's shell only) skips that check.

## File the first goal and task

Start with a small change whose result you can inspect. This worked example asks
for a `Local checks` section in `CONTRIBUTING.md`. It assumes the verified gate is
`make test` and the base is `main`; adapt the spec and proofs if your project uses
different commands, files or a different base. Put these preparation files in
the scratch directory, not in the project checkout:

```sh
cd "$hm_check_dir"
cat > first-spec.md <<'SPEC'
Add a Local checks section to CONTRIBUTING.md. Explain the existing make test
command, the prerequisites needed to run it from a clean clone, and what success
looks like. Keep this change in CONTRIBUTING.md; do not alter the test command or
application code.
SPEC

cat > first-acceptance.md <<'ACCEPTANCE'
1. The guide has a Local checks section - cmd:grep -Fq '## Local checks' CONTRIBUTING.md => exit 0
2. The guide names the verified command - cmd:grep -Fq 'make test' CONTRIBUTING.md => exit 0
3. Existing checks still pass - test:make test
4. The change stays in the contributor guide - cmd:git diff --name-only origin/main...HEAD >/dev/null && git diff --name-only origin/main...HEAD | grep -vxF 'CONTRIBUTING.md' => exit 1
ACCEPTANCE

hivemill goal new --project "$hm_project" --title 'Document local checks' \
  --intent 'A contributor can run the existing checks from a clean clone.'
```

The command prints the new goal ID. Copy that value below; `G-001` is an example,
not a fixed ID. A new goal is active. The project is still off for automatic
starts; an already-enabled project's planner may act on a new goal immediately.

```sh
hm_goal=G-001
hivemill task add --goal "$hm_goal" --title 'Document local checks' \
  --spec-file first-spec.md --acceptance-file first-acceptance.md --draft
```

Copy the printed task ID, then inspect and lint it:

```sh
hm_task=T-0001
hivemill goal show "$hm_goal"
hivemill task show "$hm_task"
hivemill task lint "$hm_task"
```

Expect the task to be `draft` and the spec gate to report `PASS (4 criteria)` for
this example. A draft cannot dispatch. Lint checks that the criteria have valid
proof declarations; it does not execute those proofs or certify the future
implementation. The gate runs them against the task's work later.

## Review the effective settings

In this factory's console, open Settings and review:

- **Projects:** the new project exists and is still off.
- **Agents:** the effective models and effort settings.
- **Limits and Guardrails:** concurrency, task and account budgets, and usage
  limits. Respect owner-only controls; a setup failure is not a reason to clear a
  guardrail.
- **Machines:** which machines take task sessions. This guide verifies the
  coordinator; remote workers also need the project's tools and dependencies.

These terminal reads show selected effective values without dumping every
configuration entry:

```sh
hivemill config model
hivemill config effort
hivemill config max_concurrent
hivemill config task_budget_usd
hivemill config project_daily_budget_usd
hivemill config weekly_budget_usd
hivemill report
```

The factory also needs its noreply commit identity and applicable repository
policies. For a public repository, include it in `public_text_repos` and configure
the owner's `scrub_terms_file`; checks fail closed when required terms are
missing. Review the existing lists before changing them so other projects keep
their policies. See [standalone configuration](option-b-runner.md#standalone-install)
and [public-text checks](public-text-guard.md).

To edit supported settings, run `hivemill console login` on this coordinator and
open the one-time link in the browser you are using. The login belongs to this
factory. Read-only and owner-only fields state their limitations; saving an
unused stored credential does not configure an integration.

## Start work and follow its result

When the recorded spec and settings are ready, promote the draft:

```sh
hivemill task update "$hm_task" --status todo
hivemill task lint "$hm_task"
```

For automatic work, turn the project on in **Settings → Projects**. That adds the
ID while preserving the other selected projects. The terminal equivalent,
`hivemill config projects app,other-project`, replaces the entire list; provide
every project you intend to keep enabled. The daemon must be running to advance
work unattended, and the planner must be running if it should file more tasks
([supervision](option-b-runner.md#supervision), [planner](hivemill-planner.md)).

For a deliberate first run instead, keep the project off and start the exact task:

```sh
hivemill run "$hm_task"
hivemill run status
```

An explicit task ID can start a task even when its project is off. Starting it
uses the configured agent account and can create a branch and PR. A single
`run` invocation starts or advances work; it does not wait for the full lifecycle
to finish. The daemon keeps advancing it, or you can run the command again.

Open **Tasks** on this factory and select the task. Its prompts, actions,
sessions, PR and recorded decisions are grouped there. A question or held run
also appears on Home. Answer on its owning factory, then check the recorded
outcome. Use `hivemill task show "$hm_task"`, `hivemill run status` and
`hivemill report` for terminal status. “Registered”, “spec gate PASS”, “started”
and “merged” are separate milestones.

## If something stops the journey

| What you see | Next step |
|---|---|
| Wrong or empty project list | Check the coordinator and `FACTORY_HOME`; compare the factory label before filing again. |
| Project ID already exists | Inspect `hivemill project list`; registration does not overwrite an existing ID. |
| Checkout or gate fails | Fix the repository, base, dependencies or recorded command before enabling work. Check from a clean clone. |
| `spec gate FAIL` | Read the criterion errors. Update the draft with `hivemill task update "$hm_task" --spec-file first-spec.md --acceptance-file first-acceptance.md`, then lint again. |
| Task stays draft | Promote it with `task update --status todo` after review; drafts never dispatch. |
| Nothing starts automatically | Confirm the project is on, goal active and task todo; check daemon/planner state and the holds shown by `hivemill report`. |
| Usage is unknown or a limit holds work | Refresh the account's usage reading or resolve the stated limit. Unknown usage is not zero. |
| Claude asks to trust a folder | Follow the printed instruction in your own Claude session for the factory home and worktree root. Hivemill does not answer trust prompts. |
| A run waits for your decision | Open its question or held-run action on the owning factory; approving one task does not change policy for the others. |

For a running factory's broader operating and recovery commands, use the
[runner guide](option-b-runner.md), [machine guide](hivemill-machines.md), and
[run-repair guide](run-repair.md).
