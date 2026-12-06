# Context compaction

`history_budget` controls automatic compaction of the conversation history
(`0` disables it). When the approximate token size exceeds the budget, NimCode
drops the oldest turns and inserts a summary marker.

Safety rules:

- Compaction always starts at a user message, so a tool result is never
  orphaned from its assistant tool call.
- The full conversation remains in persistent storage; compaction only affects
  what is sent to the provider.
- Checkpoints are written around agent runs, so the current objective, state,
  and next action survive compaction.
- A notice reports how many messages were compacted.

Manual control: `/compact` trims to a recent window. Provider context windows
are finite; `context_budget` (`0` = no NimCode-imposed cap) does not enlarge a
provider's window, and oversized requests still fail at the provider.

Limitation: the summary marker is a pointer, not an LLM-generated summary; the
structured checkpoint, not the prose, is the source of truth.
