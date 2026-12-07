# Hivemill console product context

Hivemill is a self-hosted runner for Claude Code. An owner supplies tasks and acceptance criteria; the runner starts sessions, checks proofs, obtains an independent judgment and merges eligible changes. The console helps that owner supervise work and make decisions. The implementation and setup instructions in [README.md](README.md) and [the runner documentation](docs/option-b-runner.md) are the sources of truth.

## People and jobs

The primary user operates one factory or several independent factories, from a laptop or phone. They need to identify what needs attention, inspect the task's prompts, actions and outcome, answer or approve when permitted, adjust supported settings and verify the resulting state. They also investigate delays, rework and cost. A worker machine is distinct from a factory.

## Product boundaries

Each factory owns its settings, credentials and decisions. The fleet view aggregates observations; it does not create shared policy or transfer sign-in. Account changes use the existing authenticated server controls. Secrets stay redacted. A saved answer is distinct from the runner carrying it out. Missing readings, stale snapshots and estimates must be labelled honestly.

## Experience direction

Use the existing design system in [obs-ui.md](docs/design/obs-ui.md). Preserve its bundled fonts, light and dark themes, keyboard behavior and server-rendered, no-script architecture. Keep evidence beside the next useful action. Prefer native disclosure over repeated navigation and long default tables. Editable values have one clear editor; computed and owner-restricted values explain their limits and provide a working next step.

The approved delivery scope and acceptance criteria are in [Console simplification](docs/design/obs-ux-simplification.md). This context describes the product; that plan also includes work still to be implemented.
