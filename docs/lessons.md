# Lessons

Corrections and incidents are kept in the database (`lessons`, plus `lesson_links`), not in messages.

```
hivemill lesson add --title TEXT --roles LIST --rule TEXT
hivemill lesson edit ID [fields]
hivemill lesson list [--status open|applied|verified] [--role ROLE] [--json]
hivemill lesson show ID [--json]
hivemill lesson link ID (--task ID|--pr URL) [--via METHOD]
hivemill lesson apply ID [--note TEXT]
hivemill lesson verify ID --evidence TEXT
hivemill lesson reopen ID --reason TEXT
```

Lifecycle: `open → applied → verified`. `link` ties a lesson to the task or PR that applied it; `apply` marks it applied; `verify` records the evidence that it worked; `reopen` records a repeat of the mistake.
