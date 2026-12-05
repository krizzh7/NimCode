# NimCode 2.0 engineering audit

Date: 2026-12-06 · Branch: `feature/nimcode-2.0` · Baseline: `d3eb527`

Method: package-by-package source inspection, the full test suite under
`-race`, `go vet`, the real binary in a PTY, a local OpenAI-compatible mock
server, and the live NVIDIA endpoint where reachable. Findings are prioritized
and marked FIXED, OPEN, LIMITATION, or DEFERRED.

## Baseline verified

- The project built and every test passed before changes, except that the
  committed tree contained a half-finished index edit (it did not compile) that
  was completed as part of 2.0.
- The CLI, TUI (PTY), headless agent run, tool execution, session persistence,
  Git operations, and workspace containment all worked.
- The real NVIDIA endpoint was reachable; the previous default model had
  reached end-of-life and was replaced with a current catalog model.

## Prioritized findings

### P0 — security

1. **Nested secret keys in configuration were not rejected.** Only top-level
   `api_key`/`token`/`password` keys were checked, so `docker.password` would
   have been accepted. **FIXED**: the raw YAML tree is walked recursively;
   `*_env` indirection remains allowed.
2. **A failed agent task could leave partially applied edits with no safe
   rollback.** Checkpoints were manual Git stashes, and nothing tracked which
   files the task changed. **FIXED**: task-scoped recovery snapshots, tool-based
   attribution, post-task state recording, and conflict-preserving restore
   (`/recover`, `internal/recovery`).
3. **Review findings were only model prose with no grounding.** A model could
   cite a file or line that did not exist. **FIXED**: deterministic diff rules
   plus validation of every model finding against real file contents
   (`internal/review`).

### P1 — correctness and reliability

4. **The workspace index was non-persistent and had no cross-file knowledge.**
   Every start re-read every file and retrieval was path/term based only.
   **FIXED**: mtime/size-keyed JSON cache, incremental reuse, symbol and import
   reverse indexes, dependents, and reference-aware ranking
   (`internal/context`).
5. **Provider option code contained always-true expressions** that obscured
   intent (`opt.StreamOptions || true`, convoluted tool defaults). **FIXED**;
   the capability fallback still handles endpoints that reject the options.
6. **Agent history grows without bound**; only manual `/compact` trims it.
   **OPEN**: automatic compaction against a token budget is not implemented.
7. **Session content is stored in plaintext SQLite** with credential redaction
   only. **OPEN by design**: local-data protection relies on filesystem
   permissions; database encryption is not implemented.
8. **Recovery covers tool-attributed files.** Shell commands can change files
   without a path result; those changes are reported as *unattributed* and are
   never auto-restored. Git checkpoints still cover tracked files.
   **LIMITATION**, deliberately chosen to avoid discarding user work.
9. **Docker isolation was not executed** (no container runtime in this
   environment), and **authenticated NVIDIA generation was not executed** (no
   API key). The Docker argv is asserted by tests and the real endpoint was
   exercised with a dummy key. **NOT VERIFIED end-to-end**; do not claim
   otherwise.
10. **Model-comparison UI is not implemented.** **DEFERRED** rather than adding
    a superficial screen.
11. **No rendering benchmark.** Viewport updates are incremental and Markdown
    is cached, but the 60 FPS target has not been profiled. **OPEN**.
12. **No structured-output provider support.** Tool and JSON output rely on
    prompt discipline. **OPEN**.

## 2.0 capabilities added

- Independent review engine with severities, file:line references, validated
  model findings, TUI findings panel, and a `review` CLI command.
- Task checkpoint and recovery engine with attribution and conflict handling.
- Sequential specialist orchestration: architect → developer → reviewer →
  testing → security, with per-stage modes, step budgets, completion criteria,
  overlap detection, and `/team` / `team`.
- Persistent incremental index with cross-file references.
- TUI: context utilization gauge, activity timeline, tool execution history,
  review panel, and tool-card navigation (`ctrl+g`, `ctrl+o`).

## Verification matrix

| Capability | Status |
|---|---|
| Go build, vet, unit/integration tests, race detector | VERIFIED |
| TUI launch, resize, palette, themes, approval overlay | VERIFIED |
| Agent tool loop, streaming, cancellation, permissions | VERIFIED |
| Workspace containment, shell timeout, output limits | VERIFIED |
| Session persistence, resume, search, export | VERIFIED |
| Git status/diff/branch/commit/checkpoint | VERIFIED |
| Recovery of a failed task | VERIFIED (app integration test) |
| Review engine and model-finding validation | VERIFIED |
| Team pipeline | VERIFIED (unit + app integration; CLI smoke) |
| Docker isolation | ARGUMENT-VERIFIED ONLY — no runtime available |
| Live authenticated NVIDIA generation | NOT VERIFIED — no API key |
| 60 FPS rendering target | NOT MEASURED |
