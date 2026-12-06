# NimCode 4.0 final engineering report

Date: 2026-12-06 · Branch: `feature/nimcode-4.0-multi-model-collaboration`
Base: `b21ffc9` (3.1 release-engineering branch), with the 3.2 line merged in.

## Delivered subsystems

| Subsystem | Package | Status |
|---|---|---|
| Provider/model/key registry, selection, health, failover, usage | `providers` | implemented + tested |
| Encrypted credential vault, key separation, OS keyring abstraction | `credentials` | implemented + tested (Linux Secret Service backend) |
| Per-request key resolution | `provider/openai` + `app` | implemented + tested |
| Context portability, retention reporting, model switch, session fork | `portability` + `app` | implemented + tested |
| Collaboration roles, limits, bounded delegation, workload | `collab` | implemented + tested |
| Git worktree isolation, locking, dirty protection | `worktrees` | implemented + tested |
| Integration plans, conflicts, bound approvals, rollback | `integration` | implemented + tested |
| Three-way merge | `merge` | implemented + tested |
| Token/request/concurrency/cost accounting | `resources` | implemented + tested |
| CLI/TUI surfaces | `cli`, `tui` | implemented (provider/key/session/integration surfaces) |

The 3.2 session identity, integration messaging, file reservations, scheduler,
continuity engine, and dedicated views were merged rather than duplicated.

## Verification (executed locally)

- `gofmt -l .` clean, `go mod tidy`, `go vet ./...` pass.
- `staticcheck ./...` (v0.8.2) pass after removing two dead declarations
  (an unused plan-status map and a leftover scheduler-test helper).
- `govulncheck ./...` (v1.10.0): **no vulnerabilities found**.
- `go test ./...`: pass across **35 packages**.
- `go test -race ./...`: pass across **35 packages**.
- `go build -trimpath -o nimcode ./cmd/nimcode`: pass.
- Cross builds: linux/amd64, linux/arm64, darwin/amd64, darwin/arm64,
  windows/amd64, windows/arm64 all pass.
- Binary: `nimcode version` and `--help` run; `nimcode deps` produces grounded
  output.

Not executed in this environment: GitHub Actions, real Docker isolation,
authenticated NVIDIA generation, native Anthropic/Gemini calls, and the live
model benchmark.

## Security posture

- Workspace containment, centralized permissions, strict tool-argument
  validation, credential redaction, optional session encryption, and recovery
  attribution remain in force.
- Provider keys come from the environment; stored credentials are encrypted or
  keyring-backed and are never printed.
- Integration messages are untrusted data and cannot grant permissions.
- Plan execution rejects stale approvals and rolls back on failure.
- Residual risks: TOCTOU window, key-beside-vault for the file backend, the
  macOS `security` tool intentionally unsupported (argv exposure), and
  auto-approval of non-destructive actions when the user enables it.

## Backward compatibility

All new SQLite tables/columns are created idempotently; legacy sessions are
backfilled with aliases. New configuration has defaults, so single-provider,
single-session use still works. Existing commands and tests continue to pass.

## Known limitations

- Native Anthropic and Google Gemini adapters are not implemented (use their
  OpenAI-compatible endpoints where offered).
- Collaboration and worktree dashboards in the TUI are not implemented
  (provider/key/integration/continuity surfaces are).
- Windows is build-verified only for the test suite.
- OS keyring: Linux Secret Service only; macOS and Windows fall back to the
  encrypted file vault.
- No 4.0 release has been tagged or published.

## Git

Branch `feature/nimcode-4.0-multi-model-collaboration`; the final hardening
commit follows. Nothing has been pushed, merged, tagged, or published.

## Definition-of-done acceptance matrix

No real-model end-to-end workflow was executed in this environment (no API
key). Status below reflects actual tests.

| Test | Status | Evidence |
|---|---|---|
| 1. Multiple API keys | Verified (engine) | `providers` selection/health tests; `credentials` vault tests; `app.keySource` priority/failover test |
| 2. Model switching | Verified (engine) | `SwitchModelWithContext` retention-report test; history preserved |
| 3. Session forking | Verified | `TestForkSessionIndependent` |
| 4. Multi-agent collaboration | Verified (engine) | `collab` role/delegation tests; `app` collab registration/delegation test |
| 5. Parallel implementation on worktrees | Partial | scheduler concurrency tests and worktree tests exist separately; no combined worktree+scheduler end-to-end test |
| 6. Inter-model communication | Verified (engine) | integration message routing tests; peer-injection cursor test |
| 7. Integration | Partial | plan lifecycle, stale approval, rollback, merge tests; no end-to-end collection/apply from live sessions |
| 8. Restart recovery | Verified (storage) | session, integration, continuity, and runtime MCP persistence tests |
| 9. Backward compatibility | Verified | full suite including legacy session migration |
| 10. Security | Verified (tested controls) | containment, permissions, redaction, encryption, trust-gate tests; Docker/NVIDIA external |

"Engine" means the subsystems were tested with deterministic mocks, not that a
live multi-model session was observed.
