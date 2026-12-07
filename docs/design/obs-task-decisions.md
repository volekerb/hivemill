# Task decisions in obs

A task page keeps its evidence, owner decisions and recorded results together.
The **Decide & verify** section shows the full text of every open question for
that task before its answer or approval control. The page never refreshes while
the owner is reading or typing. **Return to inbox** remains available.

The local factory's question store supplies these controls. A valid console form
cookie reveals forms; posting still requires the existing session, same-origin
and CSRF checks. A task copied from another factory's event log explains that its
decisions belong to that factory and exposes no local action, even when its task
ID matches a local task. Signed-out readers see the questions and sign-in steps.
Question and answer text use the existing redaction rules. If the owner terms
file cannot be read, the question is withheld and cannot be answered or approved
from this page.

Forms reuse `/act/answer`, `/act/approve` and `/act/hold`. Approval carries the
question ID, judged head and round already required by the inbox. Stale forms
still produce the existing conflict/confirmation page; T3 and release decisions
still require their existing confirmation. There is no change to eligibility,
owner authority, runner policy or merging. The confirmation names the task and
returns to it. A posted task return is accepted only when it names this factory
and the task addressed by the action; other destinations fall back to Home.

After a write, the browser returns to the task's decision section. The newest
five closed question records retain the full question and answer. Their status
separates a recorded answer from its eventual effect:

- **Answer saved** means the answer is on record, without asserting that the
  planner or runner has acted on it.
- **Saved — waiting for runner** means approval is recorded for the current
  hold's judged head and round, and the task remains held.
- **Accepted — merge in progress** means the matching run is merging.
- **Resolved — merged** means the matching run is recorded as merged.
- Superseded or changed holds say that the saved answer does not establish an
  approval for the current hold.

**Reload decision status** reads the latest state explicitly. Question activity
and the full event record remain further down the same task page. These records
are display-only and do not enter task cost, round or timing accounting.
