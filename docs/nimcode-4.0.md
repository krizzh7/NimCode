# NimCode 4.0

Status: development on `feature/nimcode-4.0-multi-model-collaboration`.
**Not released and not pushed.** This document states what is implemented and
verified, and what is not.

## Multi-provider architecture

- `internal/providers`: runtime registry of providers, model metadata, and API
  key profiles. A key profile stores only a credential reference, never a
  secret. Selection strategies: priority, round-robin, health-aware,
  rate-limit-aware, user-selected. 401/403 invalidate a key, 429 sets a
  cooldown, 402 marks quota exhaustion, and 5xx/network errors do not
  invalidate it. Per-key usage and provider health are tracked.
- `internal/credentials`: AES-256-GCM vault (0600) with a key separate from
  session encryption, supplied by `NIMCODE_CREDENTIAL_KEY` or a 0600 key file.
- `internal/provider/openai`: the OpenAI-compatible transport used by NVIDIA
  NIM, OpenAI, OpenRouter, Groq, DeepSeek, and custom endpoints. It resolves a
  key per request through `Options.KeySource`, so keys can rotate without
  rebuilding the client.
- `internal/app`: owns the registry and vault, registers the active provider
  preset, and resolves `env:` or vault references per request.

Anthropic and Google Gemini have native APIs that differ from the
OpenAI-compatible shape; dedicated adapters are **not implemented**. They can
be used through an OpenAI-compatible endpoint where the provider offers one.

## Credential security

- Provider keys are read from the environment only; config files containing
  secrets are rejected (including nested keys).
- Stored credentials never appear in listings, errors, logs, sessions, or the
  TUI. Listing returns names only.
- Key files must be regular, non-symlinked, and `0600`; environment keys are
  never written to disk.
- Limits: the vault key lives beside the vault by default, which protects
  copies, not a compromised data directory. OS keyring integration is not
  implemented.

## Context portability and sessions

- `internal/portability` defines explicit context layers (global project,
  session, model execution) built from conversation records, continuity
  checkpoints, decisions, and project memory. It never claims to transfer a
  provider's internal reasoning.
- `Pack` enforces the smaller of the token budget and the target context
  window (0 = unbounded), orders objective → task state → decisions → project
  memory → newest turns, keeps tool calls paired with results, and reports
  retained, summarized, and excluded material.
- `App.SwitchModelWithContext` reports context effects and keeps the full
  conversation persisted; `App.ForkSession` creates an independent session
  while the original remains resumable.
- Sessions carry unique non-reused aliases, roles, and statuses (from the 3.2
  line) with automatic SQLite migration.

## Collaboration

- `internal/collab` coordinates registered agents with configurable roles
  (coordinator, architect, developer, reviewer, tester, security, researcher),
  agent caps, delegation depth limits enforced through the persisted task
  dependency chain, and workload counting.
- Delegation creates an integration task and a `task_request` message.
  Messages are untrusted and never grant permissions.
- `internal/integration.Schedule` executes dependency-ready tasks with a
  concurrency cap, per-task timeout, total cap, and cancellation.

## Worktrees

`internal/worktrees` creates per-session Git worktrees on `nimcode/<session>`
branches. Removal refuses dirty worktrees unless explicit force approval is
given, branches are never deleted, and the main checkout is untouched. A lock
file serializes Git mutations; stale locks and stale directories are reported,
never deleted automatically.

## Integration workflow

`internal/integration` plans collect changes with source attribution and
hashes, detect overlapping or duplicate changes, and move through the
lifecycle `DRAFT → ANALYZING → CONFLICTS_FOUND → AWAITING_RESOLUTION →
READY_FOR_APPROVAL → APPROVED → APPLYING → VALIDATING → COMPLETED` with
`FAILED`, `CANCELLED`, `ROLLED_BACK`, and `NEEDS_MANUAL_INTERVENTION`.
Resolutions bump the plan version and clear approval; execution rejects a stale
approval; apply/validation failures roll back, and a failed rollback escalates
to manual intervention.

## Permissions and autonomy

Automatic: agent communication, delegation, context sync, implementation in
assigned worktrees, tests, review, progress tracking, conflict detection, and
plan generation.

Approval required: applying an integration plan, destructive operations,
overwriting user work, credential management, permission escalation, Git push,
pull requests, protected-branch merges, and releases. An agent message can
never approve an action.

## Cost and resource management

`internal/resources` aggregates input/output tokens, requests, retries,
errors, latency, and cost per scope. It enforces token, request, concurrency,
and cost budgets (overages are recorded and reported). Cost is computed only
from configured per-model pricing or provider-reported usage; without pricing,
usage is reported with **no invented cost**.

## CLI and TUI

```
nimcode provider list|models|test
nimcode keys list|add|remove
nimcode sessions list|show|search|delete
nimcode team "<task>"          nimcode integrate ... (TUI group)
nimcode verify [--fix]         nimcode benchmark [--model]
nimcode compare --models a,b "<prompt>"
nimcode deps [file]           nimcode memory ...
```

TUI: obsidian-violet dashboard, provider/key panels, integration and continuity
views, integration-plan listing, approvals, and tool cards.

## Migration

All new SQLite tables and columns are created idempotently in the existing
database; legacy sessions are backfilled with unique aliases. Configuration
additions have defaults, so single-provider/single-session usage keeps working.
Go 1.27.4 is required.

## Final report classification

**Implemented:** provider/key registry and selection, credential vault, key
testing, per-request key resolution, context portability, model switch reports,
session forking, collaboration coordinator, worktree isolation, integration
plans with bound approvals and rollback, resource accounting, provider/key CLI
and TUI panels.

**Tested:** 34 packages, `go vet`, race detector, six cross-platform builds,
CLI smoke tests, installer tests, and the 3.2/3.1 regression suites.

**Partially implemented:** TUI coverage (no collaboration/worktree dashboard);
Windows runs are build-verified only; Anthropic/Gemini use only via
OpenAI-compatible endpoints; OS keyring absent.

**Not implemented:** OS keyring, native Anthropic/Gemini adapters, a distributed
message bus (the in-process persistent integration feed is used), automatic
three-way merge, real Docker/NVIDIA integration verification in this
environment, and a 4.0 release.
