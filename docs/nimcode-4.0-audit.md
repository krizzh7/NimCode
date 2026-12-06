# NimCode 4.0 Phase 0 audit and implementation plan

Date: 2026-12-06
Branch: `feature/nimcode-4.0-multi-model-collaboration`
Base: `feature/nimcode-3.1-release-engineering` at `b21ffc9` (verified)

## Base validation

- Working tree was clean before branching; the current branch was
  `fix/oauth-callback-and-unused-test-helper`.
- The expected 3.1 branch exists and resolves to
  `b21ffc9c03fb05209d2d5fe02827a7f5743ed37e`.
- The 4.0 branch was created from that commit without touching any other
  branch.
- `go build ./...` and `go test ./...` pass on the base (21 packages).

## Actual architecture on this base

- Interfaces and runtime: `agent`, `orchestra`, `provider` (+ `provider/openai`),
  `tools`, `permissions`, `config`, `app`, `cli`.
- Knowledge: `context` (index, graph, impact, related tests), `memory`
  (trust-gated project memory), `conv`, `metrics`.
- Durability and safety: `sessions` (single-session SQLite), `recovery`,
  `workspace`, `sandbox`, `gitx`, `review`, `verify`, `bench`, `diff`,
  `redact`, `logx`.
- Presentation: `tui` (Bubble Tea, custom dashboard, palette, views).
- `codecontext`, `e2e`, and `gitops` are empty directories in the checkout.

## Critical finding: substantial overlap with the 3.2 line

The 4.0 prompt forbids duplicate systems, but equivalent subsystems already
exist on `feature/nimcode-session-integration` (pushed, head `7c6502e`), which
is not an ancestor of this base:

| 4.0 need | Existing 3.2 implementation |
|---|---|
| Persistent multi-session identity | `sessions` aliases/roles/status, `/session` commands, migration |
| Agent-to-agent communication | `integration` groups, routed messages, persistence, peer injection with cursor |
| Task delegation and scheduling | `integration` task board, dependencies, bounded concurrent scheduler |
| Shared project context | `memory` + `continuity` session memory, integration feed |
| Controlled integration | integration groups, file reservations, conflict/hash checks, activity |
| Context portability / continuity | `continuity` checkpoints, trust classes, conflicts, priority context budget, restoration flags |
| Multi-agent TUI | dedicated Integration and Continuity views, `/integrate` commands |

Recommendation: **before Phase 1, rebase or merge the 3.2 line into the 4.0
branch** (user decision; nothing was merged). Otherwise Phases 3–4 would
duplicate working, tested systems.

## Reusable components for 4.0

- Provider transport/retry/SSE/capability fallback: `provider/openai`.
- Per-stage model routing and budgets: `orchestra` runner.
- Trust-gated memory: `memory` (do not build a second memory engine).
- Context graph/impact: `context`.
- Permissions/approval: `permissions` + `tools.Executor`.
- Session persistence and encryption: `sessions` (+ `OpenEncrypted`).
- Git safety and worktree primitives: `gitx`, `workspace`, `recovery`.

## Proposed subsystem mapping (new packages)

| Subsystem | Package |
|---|---|
| A/B provider + key registry | `internal/providers` (registry, key profiles, health, selection) |
| C credential vault | `internal/credentials` (OS keyring abstraction + AES-GCM file fallback, key separation) |
| D/E sessions and context portability | extend `sessions`; `internal/portability` |
| F/G coordination and message bus | extend `integration` (3.2) or `internal/collab` if based on 3.1 |
| H shared project context | extend `continuity`/`memory`/`context` |
| I worktrees | `internal/worktrees` |
| J integration engine | extend integration (3.2) with plans/approval/rollback |
| K permissions | extend `permissions` with persisted approval records |
| L resource/cost | `internal/resources` |
| M TUI/CLI | extend `tui` and `cli` |

## Provider notes

- NVIDIA NIM, OpenRouter, Groq, DeepSeek, and custom endpoints are
  OpenAI-compatible and can reuse the existing client with different base
  URLs/keys.
- Anthropic and Google Gemini have native APIs that differ; they need either
  native adapters or their OpenAI-compatible endpoints. Capabilities
  (streaming, tools, structured output, vision, context size) must stay
  `unknown` unless declared or verified.
- Multiple keys per provider require a selector with priority/round-robin/
  health/rate-limit strategies and bounded backoff. Two keys of one provider
  are not equivalent.

## Risks and dependencies

1. Branch-base overlap (above) is the largest architectural risk.
2. Credential storage: an OS keyring may be unavailable in headless
   environments; an encrypted file fallback needs explicit key handling and
   must not reuse the session key blindly (key separation).
3. Git worktrees: concurrent Git mutation requires locking; destructive
   cleanup must never run automatically.
4. Integration: approval must be bound to an exact plan version; stale
   approvals must be rejected.
5. Scope: the full 4.0 surface is several subsystems; each phase must be
   committed and verified separately.
6. Real provider verification needs credentials; deterministic mock providers
   cover CI.

## Phase plan and exit criteria

- Phase 0 (this document): audit, base validation, branch, plan. **Done.**
- Phase 1: provider registry, key profiles, credential vault, usage/health.
  Exit: unit tests for registration, multi-key selection, failover, redaction,
  encryption, wrong key, corruption.
- Phase 2: persistent sessions, model switch/fork, context portability with
  explicit retained/summarized/excluded reporting.
- Phase 3: agent registry/roles, delegation, message bus, resource limits.
- Phase 4: worktrees, integration plans, conflicts, approval binding,
  rollback.
- Phase 5: TUI and CLI surfaces.
- Phase 6: hardening, race, security review, docs, release readiness.

## Status

Phase 0 is complete; **no source code was modified** in this phase beyond
this document. Phases 1–6 remain. Nothing was pushed, merged, tagged, or
published.
