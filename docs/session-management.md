# Session management

Each session has an immutable internal ID and a unique human-readable alias
(`session-1`, `session-2`, …). Aliases come from a persisted monotonic sequence,
so a deleted session's alias is never reused. Sessions also carry an optional
role label and a status (`active`, `Waiting`, `closed`, …).

Commands:

```
/sessions                        list sessions
/session new                     create and switch
/session switch <alias-or-id>    restore a session's history
/session rename <ref> <alias>     rename without changing the ID
/session close <ref>             close a non-active session
/session status                  current session
```

Existing databases are migrated automatically: `alias` and `role` columns are
added, legacy sessions are backfilled with unique aliases, and a partial unique
index enforces uniqueness. The `meta` table stores the alias sequence.

Switching sessions loads that session's persisted messages into the agent and
restores its recorded model. It does not merge conversations.

## Switching from the TUI

- `alt+n` creates a session immediately; the header `+ New` does the same.
- `alt+s` opens the session switcher (alias, status, role, provider/model,
  title). Arrow keys navigate; Enter restores that session's conversation.
- `/session pause|resume|archive <alias-or-id>` changes lifecycle status.
- Aliases come from a persisted sequence and are never reused; the internal ID
  is stable.
