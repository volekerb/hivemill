# Architecture decision records

ADRs record decisions that are hard to reverse, surprising without context, and the result of a real trade-off.
Files are numbered `NNNN-slug.md` in this directory; the number never changes once merged, because roles and
skills link to the path.

Each ADR has these sections: **Status** (Proposed, Accepted, Deprecated, or Superseded by ADR-NNNN), **Context**,
**Decision**, **Consequences**, **Alternatives**. Longer ADRs may split the Decision into several headed sections.
A Proposed ADR becomes Accepted only with the approving message id recorded in its Status section.

| number | title | status | date |
|---|---|---|---|
| [0001](0001-language-policy.md) | Language policy: Go for hot and security-sensitive components, Python for glue | Proposed | 2026-10-27 |
| [0002](0002-sandbox-runtime-v3.md) | Sandbox runtime v3: hardened nsbox testbox (A+), no microVMs for tests | Accepted | 2026-10-29 |
| [0003](0003-macos-support.md) | macOS support: separate worker user plus Seatbelt for the sandbox, launchd and /proc-free gates for the port | Proposed | 2026-11-15 |
| [0004](0004-node-esm-hivemill-ios-release.md) | Node ESM and bash for the hivemill iOS release script | Accepted | 2026-11-14 |
| [0005](0005-self-hosted-ci-runners.md) | Self-hosted CI runners for trusted PRs: ephemeral runner on a private CI repository, never on the public one | Proposed | 2026-11-15 |
| [0006](0006-worker-sandbox-assessment.md) | Worker sandbox assessment: why go test fails for QA, alternatives, one recommended fix | Proposed | 2026-11-16 |
| [0007](0007-hivemill-kit.md) | Hivemill Kit: standalone skills (marketplace + npx), three levels, evals and a catalog | Proposed | 2026-11-17 |
| [0008](0008-resource-hygiene.md) | Deterministic resource hygiene: one Go binary (hm-clean) that measures, plans and cleans disk and memory on every Hivemill machine | Proposed | 2026-11-17 |
| [0010](0010-obs-console-writes.md) | obs console: a writable settings area (one-time link sign-in, CSRF and origin checks, audit, guardrails only tighten) | Proposed | 2026-12-05 |
| [0009](0009-option-b-runner.md) | Option B runner: one session per task with a Stop-hook gate, a fresh judge and a mechanical merge (Go core `hivemill`) | Accepted | 2026-11-25 |
| [0011](0011-task-isolation-boundary.md) | Task isolation boundary: namespaces with a broker and an egress proxy on Linux ([S0 audit](../sandbox-s0-audit.md)) | Proposed | 2026-12-08 |
