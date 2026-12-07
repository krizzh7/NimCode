# Session integration

Integration groups let multiple sessions coordinate without merging their
conversation histories (`internal/integration`).

- **Groups:** unique name, workspace, status (`active`, `paused`, `closed`).
- **Membership:** sessions join/leave by session ID; aliases are stored for
  display.
- **Messages:** direct (recipient required) or broadcast (empty recipient).
  Sender and recipient must be members; closed groups reject messages. Messages
  are persisted and shown in the feed.
- **Tasks:** title, description, assignee, status (`Pending`, `Running`,
  `Blocked`, `Completed`, `Failed`, `Cancelled`), dependencies, priority, and a
  completion report.

Commands: `/integrate create|use|groups|join|invite|leave|message|broadcast|
status|tasks|task|history|pause|resume|disconnect|view`, plus
`/integrate reserve|release|files` and `/integrate schedule [max]`.

Security: inter-session messages are untrusted input. They never grant
permissions or invoke tools; every action still passes the permission engine.
No API key is stored in integration records.

Unread peer messages (direct or broadcast, never your own) are injected into
the next agent run for a session, capped at 20, labeled as untrusted
information, and tracked by a durable per-session cursor. They can never grant
permissions or approve actions.

## Cross-session integration modes (TUI)

```
/integrate <session> [--mode context|shared|worktree]
/integrate approve <plan-id>
/integrate apply <plan-id>
/msg <session> <message>     /inbox     /shared [token-budget]
```

- **context** (default): shares the source session's checkpoint, decisions and
  recent turns, with no file changes. It is delivered to the target session's
  inbox (or straight into agent history when no group is active).
- **shared**: both sessions already use one workspace; it reports the branch,
  changed files and file reservations held by the source or target.
- **worktree**: collects the source worktree's tracked diff into a versioned
  integration plan. `/integrate approve` binds approval to that exact version,
  and `/integrate apply` applies the plan with Git. A stale approval is
  rejected; a failed apply is rolled back. Untracked files are reported, not
  silently ignored.

`/shared` assembles a priority-budgeted cross-session context package (group,
members, peer messages, pending tasks, confirmed project memory). `/inbox`
reads peer messages for the active session. Messages are untrusted data and can
never grant permissions.
