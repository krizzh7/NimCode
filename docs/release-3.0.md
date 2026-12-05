# NimCode 3.0 engineering report

Date: 2026-12-06 · Branch: `feature/nimcode-3.0` · Base: `75f8632`

## Objective status

| # | Objective | Status | Evidence |
|---|---|---|---|
| 1 | Multi-model orchestration | Delivered | Per-stage provider/model/fallbacks/budget/structured config (`team.models.<role>`), capability notes, fallback only before any output, independent `reviewer_model` + `reviewer_provider`. Runner tests cover selection, restore, fallback, no-fallback-after-output, budgets, capabilities, structured output, provider resolution. |
| 2 | Autonomous testing and repair | Delivered | `internal/verify`: framework detection, failure parsing (Go/pytest/Cargo/npm/generic), responsible-file attribution, bounded repair with recovery checkpoints, grounded reports. Tests run real `go test` in temp modules, including the repair loop and iteration limit. Exposed as `/verify`, `nimcode verify`. |
| 3 | Deep architecture intelligence | Delivered | Dependency graph, cross-module edges, symbol/import reverse indexes, impact BFS, related tests, boundaries (cycles, test imported by production, high fan-in), incremental cache rebuild test. |
| 4 | Benchmark laboratory | Delivered | Deterministic 6-task suite (review precision/FP, recovery, incremental index, containment, destructive denial, context budget), model suite that records real calls only, JSON persistence, `/benchmark`, `nimcode benchmark`. Tests confirm a failing provider yields 0% completion, never fabricated success. |
| 5 | Persistent project memory | Delivered | SQLite store with kinds, provenance, source, confidence, status, tags and timestamps; trust gate caps model proposals at 0.5 and excludes them from context until confirmed; CRUD/search/correct; injected into prompts; `/memory` and `nimcode memory`. Tests cover the gate and backward behavior. |
| 6 | Reliability and performance | Delivered (measured) | Automatic history compaction preserving tool-call/result pairing; opt-in AES-GCM session encryption with backward-compatible plaintext reads; provider-native structured output with graceful downgrade; rendering benchmarks. |
| 7 | Security validation | Delivered | `docs/security-audit-3.0.md` with per-area verified/unverified status. |

## Measurements

Rendering benchmarks (`go test ./internal/tui -bench .`, AMD Ryzen 3 7320U):

```
BenchmarkRenderMarkdown-8      420    727249 ns/op   216910 B/op   4600 allocs/op
BenchmarkModelView-8           360   1019307 ns/op   522721 B/op   1320 allocs/op
BenchmarkStreamingAppend-8    2539   3012832 ns/op  1197536 B/op    915 allocs/op
```

Interpretation: Markdown rendering and a full view are around 1 ms on this
machine, inside a 16 ms frame budget. Streaming append grows with the message
length (3 ms at the measured content size), so very long messages will
eventually exceed a frame. The 60 FPS target is therefore *measured as
comfortable for typical messages*, not guaranteed for arbitrarily long ones.
No optimization was claimed without these numbers.

## Verified in this environment

- `go test ./...`, `go test -race ./...`, `go vet ./...`, and the release build.
- Real `go test` executions inside the verification engine's repair loop.
- Deterministic benchmark suite and persistence.
- Memory trust gate and encrypted session round-trip.
- TUI panels for verify, memory counts, and benchmark results.
- Provider structured-output request and 400 downgrade via `httptest`.
- Workspace containment, permission denial, recovery attribution.
- The real NVIDIA endpoint's error path (no authenticated generation).

## Not verified

- Real Docker container isolation (no runtime available).
- Authenticated NVIDIA generation (no API key).
- Model benchmark suite against a live model (no key); its failure path is tested.
- The 60 FPS claim for arbitrarily long conversations (measured only as above).

## Follow-up completion

After the three 3.0 commits, a final hardening pass closed the remaining gaps:

- **Model comparison** (`/compare`, `nimcode compare`): the same prompt runs
  against the current and configured models sequentially, read-only with tools
  disabled, in isolated history; the main conversation, mode, model, and tool
  settings are restored afterwards. Latency, TTFT, token usage, and failures
  are reported per model. Covered by app and TUI tests.
- **Provider failure diagnostics:** HTTP 400/401/403/404/408/413/429/5xx and
  context-length errors now carry actionable hints without exposing
  credentials. Tested for each class.
- **Architecture explorer** (`/deps`, `nimcode deps`): graph summary,
  per-file imports, direct dependents, transitive impact, related tests, and
  boundaries. Exercising it exposed and fixed two resolver defects (test files
  treated as importable package members; stem matching creating self-import
  cycles). The repository graph now reports 0 cycles and 0 false
  test-imported-by-production boundaries.
- **Skipped-test reporting** in verification reports, with tests.
- Model comparison is no longer unimplemented; the remaining unverified items
  all require external credentials or infrastructure.

## Backward compatibility

- New configuration fields have defaults; existing YAML loads unchanged.
- Existing plaintext session rows remain readable with encryption enabled.
- Existing slash commands and keybindings are preserved; new ones are additive.
- The 2.0 team pipeline remains the default with per-stage overrides optional.
