# Loading a legacy state export into a temporary DB

This is a compatibility tool for the retired chain's SQL/event export format, not a backup or restore path for the native runner. For a live native factory, use `hivemill backup` and `hivemill restore` as described in [standby and restoration](standby.md).

`ci-state-load` builds a throwaway factory DB, events included, from a legacy `state/` directory. QA and anyone else who needs to run the CLI against a snapshot use it instead of loading events by hand.

```
cd go
FACTORY_HOME=<fresh temp dir> go run ./cmd/ci-state-load <absolute state-dir>
```

`<state-dir>` holds `factory.sql` and `events.jsonl`. The DB is written to `$FACTORY_HOME/db/factory.db`, and the loader prints the row count per table.

## Why a loader

The export leaves the `events`, `throttle` and `util_samples` rows out of `factory.sql` (they are large and change every minute, which would churn the state branch). Events are written separately to `events.jsonl`, one JSON object per line. The loader runs `factory.sql`, then inserts each event line with its original `id`, so the `events` row count equals the line count of `events.jsonl`. `throttle` and `util_samples` stay empty.

## Refusals (exit 1, nothing written)

- `FACTORY_HOME` unset or empty.
- `FACTORY_HOME` resolves to a live factory home: `<passwd home>/factory`, or the one line in `<passwd home>/.config/factory/live_home`. Symlinks are resolved. The `live_home` file counts when it holds exactly one absolute line.
- `FACTORY_HOME` contains a symlink loop or another unresolvable symlink chain. Dangling links to a live home are also refused.
- `$FACTORY_HOME/db/factory.db` (or the legacy `$FACTORY_HOME/factory.db`) already exists.
- An `events.jsonl` line has a key that is not a column of the `events` table (checked with `PRAGMA table_info`); the error names the line and the key.
- `factory.sql` or `events.jsonl` missing, or either fails to load. The DB is built as `factory.db.tmp` and renamed only on success, so a failed load leaves no DB.

Delete the temp home when done.
