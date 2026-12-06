# Session memory

Two different scopes are kept separate:

- **Session memory** (`continuity_session_memory`): the active objective,
  current task, completed/pending/failed work, open questions, decisions,
  constraints, files, last state, and next action for one session. Updated
  alongside each checkpoint.
- **Shared project memory** (`internal/memory`): architecture decisions,
  conventions, dependencies, instructions, task summaries, and unresolved
  issues with provenance, source, confidence, status, and timestamps.

Isolation rule: shared project memory never overwrites a session's own memory.
Conflicts are reported and both records are kept.

Trust model: model-generated memories are stored as `proposed` with confidence
capped at 0.5 and are excluded from model context until a human confirms them.
Rejected memories are never injected. Corrections are marked confirmed.

Commands: `/memory list|add|search|confirm|reject|correct|delete|context|
project|status|history|restore|show|checkpoint`; CLI `nimcode memory ...`.
