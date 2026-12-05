# NimCode architecture

## Layering

```
cmd/nimcode → internal/cli → internal/app → {agent, tui}
                                  │
        ┌───────────────┬─────────┼─────────────┬──────────────┐
     provider       tools      sessions        context        gitx
        │             │
 provider/openai   workspace + sandbox + permissions
```

Dependencies point downward. `permissions` and `workspace` know nothing about
the UI; `tui` renders events but does not decide policy. `app` is the only place
that wires concrete implementations together.

## Data flow of one prompt

1. `tui.Model.submit` starts `app.Send` in a goroutine and consumes
   `agent.Event` values from a channel as Bubble Tea messages.
2. `agent.Run` appends the user message, asks the context manager for relevant
   snippets, and enters a loop of at most `MaxSteps` model turns.
3. Each turn calls `provider.Chat`, drains the SSE stream, emits text deltas,
   and accumulates tool-call deltas by index. Calls are accepted only if the
   stream ended cleanly.
4. Each call goes through `tools.Executor.Execute`: strict JSON/schema
   validation, then `permissions.Engine.Decide` (which may block on the TUI
   approver), then execution with a timeout.
5. The structured result (or error/denial) is appended as a `tool` message and
   fed back to the model, which continues until it answers without tool calls.
6. `app.persist` writes new messages and token usage to SQLite.

## Key decisions

- **One OpenAI-compatible client.** NVIDIA NIM, OpenAI, OpenRouter, Ollama, and
  custom endpoints differ in credentials and defaults, not protocol. Presets
  live in `config`; capability fallbacks (dropping `tools` or `stream_options`
  after a 400) live in the client.
- **Streams are not replayed.** Retries happen only before a response body is
  consumed. A stream that breaks halfway returns an error and its partial tool
  calls are discarded, preventing duplicate side effects.
- **Tool schemas are data.** Each tool declares `properties`/`required`, and a
  generic validator enforces it. Adding a tool does not add validation code.
- **Permission requests model risk, not tools.** A request carries class,
  paths, command, environment, and a destructive flag. The engine, not the
  tool, decides. Destructive work is never auto-approved by default.
- **Canonical paths, not prefix strings.** `/ws` must not contain `/ws-evil`.
  Nonexistent destinations resolve their longest existing ancestor so a
  symlinked parent cannot escape.
- **SQLite via pure Go.** `modernc.org/sqlite` keeps the binary self-contained.
  WAL mode, a busy timeout, and one writer connection avoid lock errors.
- **UI state is separate from orchestration.** The agent emits immutable
  events; the TUI owns rendering state. The headless CLI consumes the same
  events, so behavior cannot diverge between interfaces.

## Concurrency

- The agent runs off the UI goroutine; the UI never blocks on network or tool
  execution.
- `metrics.Metrics` and `sessions.Store` are mutex/DB protected.
- Shared conversation state in `Agent` is guarded by a mutex.
- Command execution uses process groups so cancellation reaches children.
- `go test -race ./...` passes.
