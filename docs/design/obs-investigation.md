# Task investigation — Direction A

The owner approved Direction A on 9 December 2026: pale neutral surfaces, compact type, softly colored stage intervals and a persistent evidence inspector. This is a contextual view of a task under Work, not a new primary navigation destination. Direction A is the console default: on 10 December 2026 its palette, 14px body text, 11px radii, 205px sidebar, 28px gutter and 1800px content width moved from a class scoped to this view into the base tokens, so every page shares it (see `docs/design/obs-ui.md`).

## First implementation

Open **Investigate run** from a task, or the task-local **Investigate** tab. `/task?k=<origin/task>&view=investigate` uses the existing redacted TraceV1 and task session projection. Selecting a step uses a content fingerprint in `step=`, not its mutable array position. New events do not move a saved selection to another event; missing or changed content shows an unavailable state. This is a reading reference, not a durable annotation ID.

The chart shows stage residence using the existing phase transition rules. CI includes both waits and repair work; it does not claim per-tool execution spans or causal agent branches. Invalid, future or out-of-order timestamps suppress the chart and retain the evidence list. At most 120 recent intervals and 60 steps per page are rendered. Zero-width intervals remain available in the step list. Stage labels include durations so short work remains discoverable beside a long hold.

The inspector includes recorded event text, attempt, timestamp, prompt (where available), and safe links to session transcripts and the recorded PR. Existing prompt redaction and origin restrictions apply. Decisions remain on the full task page through the existing guarded handlers. Links preserve theme and task scope; GET selection and manual refresh require no JavaScript and do not alter factory state.

Model-priced estimates are aggregated from known session usage, with coverage counts. Unknown sessions are excluded explicitly; step costs are not estimated from time. Session tokens are shown only when recorded. Actual billing is not connected. Current machine readings remain in Machine status and Machines, with a direct link from the task. They are not represented as historical samples that caused a past wait.

The desktop uses timeline/list plus a right-hand inspector; small screens stack them and step links jump to the inspector. The step list is the textual, keyboard-accessible alternative to the chart. Both light and dark themes use bundled Inter and JetBrains Mono.

## Later, not implemented: branching

Keep the branching view in the plan. Before drawing parent/child or fork/join edges, define stable run/attempt/event/span identifiers, explicit parent and join relationships, lifecycle transitions, clock precision and uncertainty, and idempotent emission. Instrument one flow and validate its graph against recorded fixtures. Old logs keep the stage view; missing parents remain unknown. Replay or live updates require a separate design decision against the no-script/manual-snapshot contract.

## Validation and adoption

Compare diagnosis time and correct evidence identification on matched recorded cases. Collect a baseline before claiming improvements; aim for a 30% reduction in median diagnosis time with accuracy no worse. Track evidence-link correctness, missing usage coverage, stale selection handling, rendering time and keyboard completion. Repair tokens are not automatically waste; PR volume is not productivity proof. No branch visualization or success metric is presented as already measured.
