# Multi-agent workflows

NimCode has two complementary models:

1. **Specialist pipeline** (`internal/orchestra`): architect → developer →
   reviewer → testing → security, sequential by design. Each stage has its own
   mode (and therefore tool permissions), step budget, optional provider/model,
   fallbacks, token budget, and completion criteria. Run it with `/team <task>`
   or `nimcode team`.
2. **Integration scheduler** (`internal/integration`): a task board where
   independent sessions can take work. `Schedule` starts only dependency-ready
   tasks, enforces a concurrency cap, per-task timeout, total task cap, and
   cancellation. `/integrate schedule [max]` runs ready tasks with isolated
   per-task agents.

Safety rules:

- Concurrency is forced to 1 when approvals are interactive, so a decision can
  never be delivered to the wrong request.
- A task whose dependency failed is never started.
- Scheduler cancellation marks in-flight tasks cancelled; it does not kill
  unrelated work.
- Each task agent has its own conversation; the provider and tool executor are
  shared, and all tool calls still require permissions.

Limitation: multi-agent runs with live interactive approvals were not verified
end to end under concurrency > 1 (it is intentionally serialized).

## Shared context and scheduling from the TUI

- `/integrate schedule [max]` runs dependency-ready tasks with isolated
  per-task agents. Concurrency is forced to 1 while approvals are interactive.
- `/collab register <session> <role>`, `/collab delegate <session> <title>`,
  and `/collab done <task>` manage roles and delegation.
- `/shared [token-budget]` shows the cross-session context package, and
  `/inbox` shows peer messages. `/runs` lists execution summaries (duration,
  tools, tokens) for recent runs.
- Slash autocomplete suggests commands and real argument alternatives; Tab
  completes, ↑/↓ navigate, Esc dismisses.
