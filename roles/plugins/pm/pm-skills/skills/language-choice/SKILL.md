---
name: language-choice
description: Pick and state the implementation language in a coder spec per the language-policy ADR. Use when writing or amending a coder task spec, or when a goal might involve a parser, daemon or port.
---

Compatibility: retained legacy role guidance. The native runner does not spawn this role or automatically load its plugins. Unsupported orchestration steps below are historical; a reply alone does not complete a native task. Native task sessions follow `roles/hivemill/task.md`.

# Language choice

Source of truth: docs/adr/0001-language-policy.md. Read its component table before writing the spec.

Follow these steps in order.

1. Name the language in the spec's first lines: "Language: Go" or "Language: Python".
2. Go is the default for new parsers, long-running daemons and ports of hot or security-critical code. Go task FILES go under `go/`.
3. The CLI, runner, web server, scout, CI tools and ported tests are Go now (`hivemill`, `hivemill daemon`, `hivemill obs`). Do not restore deleted Python paths. Follow the v0.6.0 amendment in the ADR for removal and parity requirements.
4. Rust only with an exception ADR approved by the owner. If the work seems to need Rust, stop and ask your lead; do not write a Rust spec.
5. A Go task's acceptance includes: the required project gate passing, `go test -race -count=1` of the packages the task touches (never `./...`; the runner runs the full project gate) from `go/` -> OK, `gofmt -l .` -> empty, no unapproved dependency change in `go/go.mod`, and for a port a differential test (zero loosened, zero tightened).
6. A task needing a new Go dependency is owner-gated: ask your lead first.

Stop and ask your lead when the ADR does not cover the component.
