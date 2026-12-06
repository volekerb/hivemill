# Repairing a damaged saved run

`hivemill run repair T-1234 [--dry-run]` is an owner-only recovery command for a damaged JSON value in `hm_runs`.
It uses the same database resolver as the runner: `db/factory.db` when it exists, otherwise the legacy database.
It does not create a replacement database or relax the dispatch refusal for unreadable run state.

Stop the daemon and any outstanding passes or task actions first. Repair refuses a held daemon, pass, dispatch or
task lock, including a fresh daemon heartbeat from another machine. It keeps those locks until the operation ends.

```
hivemill backup
hivemill run repair T-1234 --dry-run
hivemill run repair T-1234
```

The dry run reports the number of complete fields recovered, bytes discarded and proposed outcome. It changes no
run, task, question, event or evidence file; coordination locks are temporary. A row that already decodes is refused,
including a second repair of the same row. Valid JSON with incompatible field types, mismatched task/PR identities,
and damage before the task identity require manual inspection.

Repair reads complete top-level JSON fields up to the first damaged field. It does not replace NUL bytes or guess
partial strings. Before writing, it saves the exact original payload in
`state/hivemill/attic/run-repair-T-1234-*/data.bin`, with its SHA-256 and original row metadata in `row.json`.
Directories are private (0700), files are private (0600), and the evidence is synced before `PutRun` replaces the row.
Keep this evidence with the database snapshot; it can contain private task details. Errors never print the payload.

For a verified merged PR in the task's repository and branch, repair records the merge commit/time, merged run,
done task and normal merge events. It does not repeat session cleanup, CI, lessons, comments or goal proofs.
For an open, closed, missing or unavailable PR, the recovered run becomes failed with
`repaired: run record damaged, owner retry needed`; its task waits for the owner. Existing open questions remain open.
No approval is recorded and the automatic abandoned-PR sweep leaves its PR alone.

Inspect the recovered state before an explicit retry on the existing task, branch and PR:

```
hivemill run status T-1234
hivemill task retry T-1234
```

Normal retry budgets, spec checks and owner authority still apply. Retry also checks the branch's PR and refuses a
closed or merged PR, or an unavailable lookup; it does not recreate or reopen a PR. Merely marking the task todo does not restart a
pending repair. After a successful repair, other undamaged tasks can proceed when the daemon restarts and their
ordinary gates allow it. A failure reported after the row is saved explicitly says so and names the evidence folder;
inspect the run and task bookkeeping instead of treating a repeated repair as a rollback.

## Backups on restart

Before its first pass, the daemon takes a database snapshot unless a valid snapshot from the last five minutes
exists in the configured backup directory. This also happens when recurring `backup_interval` is off. Snapshot
retention and the configured backup target remain the same. A failed startup snapshot is logged as `backup.failed`
and alerts the owner; the daemon still starts. This protects pre-pass state, not the binary installation or schema
migrations that happen when the database opens. Manual backups before an upgrade remain useful.
