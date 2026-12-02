# Cursor session audit

From the Go module, run `go run ./cmd/ci-cursor-session-audit --log-dir <directory>`.
Add `--json` for structured output or `--since YYYY-MM-DD` to filter log start dates
in UTC. Without `--log-dir`, the command reads `/tmp/cursor-agent-logs-<uid>`.
The current user's home supplies `.cursor/projects/*/agent-transcripts` metadata.

This read-only diagnostic reports session IDs, workspaces, agent names, hook counts
and recognized risky-word counts. It does not print command or message text, open
the chat database, or recursively walk the home directory. Agent names come only
from the first user message in a matching transcript. Transcript directories with
no surviving log are reported as `log gone (transcript only)`; their hook state is
unknown, not inferred. Logs excluded by `--since` still establish that a transcript
has a surviving log.

A `sessionStart` hook alone does not count as shell protection. A
`beforeShellExecution` hook applies only until the next shell-command log record;
a denial takes precedence over an allow in that window. The report distinguishes
`ran unguarded`, `blocked by hook`, and `hook ran, allowed`. These labels describe
logged evidence, not proof of actual process execution or a security guarantee.
The word matcher misses quoting tricks, expansion and encoded commands: its counts
are a lower bound. Missing/unreadable logs are skipped, as in the legacy utility.

Text output ends with a summary line. JSON preserves the `logs`,
`transcripts_log_gone`, and `summary` fields of the legacy audit. Tabs and newlines
in text-row fields are escaped to spaces. The Python entrypoint remains temporarily
until its separately reviewed retirement; use this native command for new audits.
