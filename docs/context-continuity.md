# Context & continuity

Conversation history is not memory. NimCode stores structured checkpoints in
SQLite (`internal/continuity`) so work survives restarts, compaction, provider
switches, and crashes.

Each checkpoint records: session ID/alias, objective, task state, completed and
remaining steps, decisions, file changes, errors, outstanding approvals, and the
exact next action. Records carry a version, trust class (`user-confirmed`,
`source-code-derived`, `tool-verified`, `agent-proposed`, `unverified`), a
SHA-256 content hash, and timestamps. History is immutable; a new checkpoint is
a new version.

Restoration returns the latest checkpoint and flags interrupted work
(`Running`, `interrupted`, or outstanding approvals). It never re-runs
destructive or non-idempotent operations; the user reviews and confirms.
Conflicting objectives or decision sets are reported while both versions remain
stored.

The context budget orders material by priority: current request, task
instructions, security rules, architecture, integration decisions, session
memory, recent conversation, then history. Items that cannot fit a useful
portion are dropped rather than squeezed in.

Commands: `/memory status|show|checkpoint|history|restore|context|search`,
`/context status|explain`.

Limitation: checkpoints are structured state, not a replay log; incomplete tool
operations are surfaced for confirmation, not resumed automatically.
