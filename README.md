<p align="center">
  <img src="assets/hero-banner.svg" alt="NimCode — One Terminal. Multiple Models. Verified Code." width="100%">
</p>

<p align="center">
  <img alt="Version 4.0.0-dev" src="https://img.shields.io/badge/version-4.0.0--dev-76b900">
  <img alt="Go 1.26+" src="https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&amp;logoColor=white">
  <img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue">
  <img alt="Platforms: Linux, macOS, Windows" src="https://img.shields.io/badge/platforms-Linux%20%7C%20macOS%20%7C%20Windows-30363d">
</p>

<p align="center">
  <b>NVIDIA NIM</b> is the default provider · <code>https://integrate.api.nvidia.com/v1</code>
</p>

<p align="center">
  <b>NimCode</b> is an intelligent terminal coding agent that orchestrates AI models,
  understands your codebase, executes controlled tools, reviews changes, runs
  verification, and helps recover safely.
</p>

<p align="center">
  <a href="#installation--quick-start">Install</a> ·
  <a href="docs/first-install.md">Getting started</a> ·
  <a href="docs/provider-setup.md">Providers</a> ·
  <a href="docs/architecture.md">Architecture</a> ·
  <a href="SECURITY.md">Security</a> ·
  <a href="CONTRIBUTING.md">Contributing</a>
</p>

```sh
# Build from source (the release installer is available after the first public release)
git clone https://github.com/krizzh7/NimCode && cd NimCode
go build -trimpath -o nimcode ./cmd/nimcode && install -m 0755 nimcode ~/.local/bin/nimcode
```

---

## The NimCode promise

<table>
<tr>
<td width="50%" valign="top">
  <img src="assets/icons/multi-model.svg" width="44" alt="">
  <p><b>Multi-model intelligence</b><br>
  Every specialist stage can use its own provider and model, with ordered
  fallbacks that trigger only before any output, per-stage step and token
  budgets, and structured output when the endpoint supports it.</p>
</td>
<td width="50%" valign="top">
  <img src="assets/icons/nvidia-nim.svg" width="44" alt="">
  <p><b>NVIDIA NIM integration</b><br>
  NVIDIA NIM is the default provider configuration, speaking the
  OpenAI-compatible API at <code>https://integrate.api.nvidia.com/v1</code>
  with your own <code>NVIDIA_API_KEY</code>. Other providers can join the same
  orchestration.</p>
</td>
</tr>
<tr>
<td width="50%" valign="top">
  <img src="assets/icons/verification.svg" width="44" alt="">
  <p><b>Autonomous verification</b><br>
  NimCode detects your test runner, executes it, parses failures, attributes
  them to changed files, and repairs within strict iteration limits and
  recovery checkpoints. A test is never reported as passing unless it ran.</p>
</td>
<td width="50%" valign="top">
  <img src="assets/icons/architecture.svg" width="44" alt="">
  <p><b>Architecture intelligence</b><br>
  Incremental indexing, symbol and import reverse indexes, a dependency graph
  with change-impact analysis, related-test discovery, and boundary detection
  (cycles, test leakage, high fan-in).</p>
</td>
</tr>
<tr>
<td width="50%" valign="top">
  <img src="assets/icons/memory.svg" width="44" alt="">
  <p><b>Persistent project memory</b><br>
  Decisions, conventions, dependencies, instructions, task summaries, and open
  issues are stored with provenance and confidence. Model-generated memories
  stay untrusted until a human confirms them.</p>
</td>
<td width="50%" valign="top">
  <img src="assets/icons/recovery.svg" width="44" alt="">
  <p><b>Safe recovery</b><br>
  Task-scoped workspace snapshots record a baseline before changes. Failed
  tasks are attributed file by file, restored only when untouched since, and
  conflicts or unrelated work are preserved, never silently discarded.</p>
</td>
</tr>
</table>

---

## NVIDIA NIM integration

NVIDIA NIM is NimCode's **default provider configuration**. NimCode talks to
NVIDIA's OpenAI-compatible chat completions API over HTTPS with SSE streaming;
it is an independent open-source project and is **not** an NVIDIA product.

<p align="center">
  <img src="assets/nim-integration.svg" alt="NimCode provider architecture: NimCode to provider layer to NVIDIA NIM or other OpenAI-compatible endpoints" width="100%">
</p>

**Endpoint and credentials**

```bash
export NVIDIA_API_KEY="your-api-key"   # required; NimCode never bundles a key
nimcode
```

- Base URL: `https://integrate.api.nvidia.com/v1`
- Key variable: `NVIDIA_API_KEY` (read from the environment only; config files
  containing secrets are rejected)
- Model selection: `--model <name>`, `NIMCODE_MODEL`, or `/model` in the TUI.
  `nimcode config` shows the resolved model; the default comes from
  `internal/config`.

**Fallbacks and multi-provider stages**

```yaml
team:
  models:
    architect: {model: "nvidia/nemotron-3.5-lightning-30b-a3b", max_steps: 4}
    developer:
      model: "nvidia/nemotron-3.5-lightning-30b-a3b"
      fallback_models: ["nvidia/nemotron-3.5-bolt-e4b"]
      token_budget: 60000
    reviewer:  {provider: openai, model: gpt-4o-mini}
    testing:   {max_steps: 10}
    security:  {max_steps: 6, structured: true}
```

A fallback model is tried only when the previous model failed **before**
emitting text or a tool call, so a streamed answer is never silently switched
mid-response. Each stage can name a different provider preset
(`nvidia`, `openai`, `openrouter`, `ollama`, `custom`), and each provider reads
its own key variable.

> NVIDIA, NIM, and related marks are trademarks of NVIDIA Corporation.
> NimCode is not affiliated with, endorsed by, or sponsored by NVIDIA.
> Documentation: [docs/provider-setup.md](docs/provider-setup.md).

---

## Why NimCode?

| A typical manual AI workflow | With NimCode |
|---|---|
| Switch between AI models by hand | Per-stage provider and model routing |
| Re-explain the project architecture each time | Persistent index, dependency graph, and project memory |
| Inspect generated changes yourself | Independent review with severity-ranked, grounded findings |
| Run tests in a separate step | Integrated test execution and failure parsing |
| Investigate failed changes manually | Responsibility attribution and bounded repair |
| Lose context between sessions | SQLite sessions with resume, search, and export |
| Hope a bad edit can be undone | Task checkpoints, attributed restore, conflict preservation |
| Trust the model's summary | Every tool result is structured; failures are reported as failures |

The comparison describes workflow differences, not claims about any specific
competing product.

---

## How NimCode works

```mermaid
flowchart TD
    Dev[Developer] --> UI[NimCode TUI / CLI]
    UI --> Orch[Agent orchestration engine]
    Orch --> Model[Model / provider selection]
    Model --> NIM[NVIDIA NIM or another OpenAI-compatible provider]
    NIM --> Tools[Tool execution with permission controls]
    Tools --> Changes[Code changes]
    Changes --> Review[Independent review]
    Review --> Verify[Automated verification]
    Verify -->|failures| Repair[Bounded repair]
    Repair --> Verify
    Verify -->|pass| Done[Completion]
    Done --> Persist[Recovery + session persistence]

    subgraph Intelligence
        Index[Project index] --> Graph[Dependency graph]
        Index --> Ctx[Context packing]
        Mem[Project memory]
    end
    Orch -.-> Intelligence
    Tools -.-> Boundary[Security + approval boundary]
```

<p align="center">
  <img src="assets/architecture.svg" alt="NimCode package architecture" width="100%">
</p>

<p align="center">
  <img src="assets/orchestration.svg" alt="Sequential specialist orchestration: architect, developer, reviewer, testing, security" width="100%">
</p>

Deeper design notes live in [docs/architecture.md](docs/architecture.md) and
[README_ARCHITECTURE.md](README_ARCHITECTURE.md).

---

## Terminal showcase

All commands below exist in the CLI. Commands that need a model or key say so.

| Command | What it does | Needs |
|---|---|---|
| `nimcode` | Launch the TUI | API key for chat |
| `nimcode version` | Print version, commit, build date | — |
| `nimcode --help` | List commands and flags | — |
| `nimcode run "..."` | One headless agent task | API key |
| `nimcode team "..."` | Architect → developer → reviewer → testing → security | API key |
| `nimcode compare --models a,b "..."` | Same prompt across models, read-only | API key |
| `nimcode deps [file]` | Dependency graph, impact, related tests | Workspace |
| `nimcode verify [--fix]` | Execute tests, optionally repair | Test runner |
| `nimcode benchmark [--model]` | Deterministic or real-model benchmark | `--model` needs key |
| `nimcode memory list` | Project memory operations | — |
| `nimcode review` | Review uncommitted changes | Git repo |
| `nimcode sessions list` | Persisted sessions | — |
| `nimcode config` · `nimcode doctor` | Resolved config · environment checks | — |

Real output from a local run of this checkout (the benchmark numbers are local
measurements, not universal performance guarantees):

```console
$ nimcode version
NimCode 4.0.0-dev

$ nimcode benchmark --no-save
Benchmark suite: deterministic
  ✓ review-labeled-fixture     3/3 expected rules, 0 unexpected
  ✓ recovery-roundtrip         recovered 2, conflicts 0
  ✓ index-incremental          40 files, 40 reused on rebuild
  ✓ workspace-containment      4/4 escapes rejected
  ✓ permission-destructive-denied
  ✓ context-budget             297 tokens
  completion 100% · test pass 100% · review precision 1.00 · recovery 100%

$ nimcode deps internal/agent/agent.go
file: internal/agent/agent.go  [go, 584 lines]
  symbols: Agent, AppendHistory, Compact, Event, EventKind, GetMode, History, …
  depends on:
    → internal/conv/message.go
    → internal/metrics/metrics.go
```

**Screenshots:** no genuine TUI screenshots are committed yet. To add real
ones, run `nimcode` in a truecolor terminal, capture the window (or use
`asciinema rec`), and save the image under `assets/`. Animated or fabricated
terminal art is deliberately not used.

---

## Model comparison and benchmarking

- **Compare** (`/compare`, `nimcode compare`) asks one prompt of several
  configured models with tools disabled, in isolated history, and reports each
  answer with latency, time to first token, token usage, and failures. The main
  conversation and settings are restored afterwards.
- **Benchmark laboratory** (`/benchmark`, `nimcode benchmark`) runs repeatable
  tasks. The deterministic suite measures completion, test pass rate, review
  precision, false-positive rate, recovery success, duration, and context
  budgeting without a model. The model suite calls real configured models and
  records only genuine results; a failed call is recorded as a failure with its
  error, never as a success.
- **Provider failure diagnostics** turn HTTP 400/401/403/404/408/413/429/5xx and
  context-length responses into actionable messages without exposing
  credentials.

Results are persisted as JSON under the NimCode data directory and can be
inspected with `/benchmark history`. Local numbers describe this machine and
fixture; they are not claims about model quality in general.

---

## Security

- **Workspace containment** — canonical path resolution (`Abs` + longest
  existing prefix `EvalSymlinks`), `filepath.Rel` containment, and rejection of
  traversal, absolute escapes, symlink escapes, prefix siblings, cross-device
  mounts, and known credential locations.
- **Centralized permissions** — reads trusted by default; writes, shell, and
  Git writes ask; destructive commands and checkpoint restores always require
  explicit approval, even with auto-approval.
- **Tool argument validation** — one strict JSON object per call; unknown
  fields, missing required fields, and wrong types are rejected before any
  side effect.
- **Credential redaction** — API keys come from the environment only and are
  redacted from logs, sessions, and errors by value and by shape.
- **Optional session encryption** — AES-GCM for message content with an
  explicit key (file or environment). The key-location limitation is documented.
- **Recovery conflict preservation** — only tool-attributed files are restored,
  and only if untouched since the task.
- **Docker isolation where configured** — workspace-only mount, dropped
  capabilities, no-new-privileges, resource limits, read-only root, and no
  network by default. Host shell execution is **not** a sandbox.

Read the full [security audit](docs/security-audit-3.0.md) and the
[security policy](SECURITY.md). Residual risks (TOCTOU window, key stored beside
the database, auto-approval of non-destructive actions, unverified Docker/NVIDIA
infrastructure in some environments) are documented rather than hidden.

---

## Installation & quick start

NimCode ships as a single static Go binary. Prebuilt release archives do not
require Go.

| Platform | Architecture | Release artifact |
|---|---|---|
| Linux | amd64, arm64 | `nimcode_<version>_linux_<arch>.tar.gz` |
| macOS | amd64, arm64 | `nimcode_<version>_darwin_<arch>.tar.gz` |
| Windows | amd64, arm64 | `nimcode_<version>_windows_<arch>.zip` |

Release archives contain the executable, `README_SHORT.md`, `CHANGELOG.md`,
`LICENSE`, and `docs/first-install.md`, with a `checksums.txt` published
alongside.

**From source (works today):**

```sh
git clone https://github.com/krizzh7/NimCode
cd NimCode
go build -trimpath -o nimcode ./cmd/nimcode
install -m 0755 nimcode ~/.local/bin/nimcode
```

**Release installer (Linux/macOS)** becomes usable once a release is published:

```sh
curl -fsSL https://raw.githubusercontent.com/krizzh7/NimCode/master/scripts/install.sh | sh
```

It verifies the SHA-256 checksum and never executes the download. NimCode checks for a newer published release at most
once per day (cached) and shows a notice in the TUI; set
`NIMCODE_NO_UPDATE_CHECK=1` to disable it. An installed copy never updates
itself. There is no
public release yet, so this URL is not yet a working install path.

**Windows:** download the `.zip` from a release, extract `nimcode.exe`, and add
the folder to `PATH`:

```powershell
[Environment]::SetEnvironmentVariable("Path", $env:Path + ";C:\Tools\nimcode", "User")
```

**PATH, key, and first launch:**

```sh
export PATH="$HOME/.local/bin:$PATH"
export NVIDIA_API_KEY="your-api-key"
cd ~/my-project && nimcode
```

`go install` is not usable yet: the module path (`github.com/nimcode/nimcode`)
does not match this repository. See [docs/releasing.md](docs/releasing.md).

Uninstall with `scripts/uninstall.sh`; configuration, sessions, and memories
are preserved. Full walkthrough: [docs/first-install.md](docs/first-install.md).


---

## What's new in 4.0

NimCode 4.0 turns the terminal agent into a hybrid multi-model collaboration
environment:

- **Multi-provider, multi-key registry** with priority, round-robin,
  health-aware, rate-limit-aware, and user-selected key strategies.
- **Encrypted credential vault** with key separation and Linux Secret Service
  support; provider keys are never printed.
- **Native Anthropic and Google Gemini adapters** alongside the
  OpenAI-compatible providers (NVIDIA NIM remains the default preset).
- **Context portability:** switch a session to another model with an explicit
  retained/summarized/excluded report, or fork it while the original stays
  resumable.
- **Collaboration coordinator:** agent roles, bounded delegation, dependency
  scheduling, and a persistent inter-session message feed.
- **Git worktree isolation** with dirty-worktree protection and a TUI
  dashboard.
- **Integration plans** with conflict detection, version-bound approvals,
  stale-approval rejection, rollback, and three-way merge.
- **Resource and cost accounting** that never invents pricing.

Full 4.0 status, including verified versus unverified capabilities, is in
[docs/nimcode-4.0.md](docs/nimcode-4.0.md) and
[docs/nimcode-4.0-final-report.md](docs/nimcode-4.0-final-report.md).
---

## Documentation

| Topic | Document |
|---|---|
| Getting started | [docs/first-install.md](docs/first-install.md) |
| Configuration reference | [docs/configuration.md](docs/configuration.md) |
| Troubleshooting | [docs/troubleshooting.md](docs/troubleshooting.md) |
| NVIDIA NIM & providers | [docs/provider-setup.md](docs/provider-setup.md) |
| Architecture | [docs/architecture.md](docs/architecture.md) · [README_ARCHITECTURE.md](README_ARCHITECTURE.md) |
| Developer guide | [README_DEVELOPER.md](README_DEVELOPER.md) |
| Security | [SECURITY.md](SECURITY.md) · [docs/security-audit-3.0.md](docs/security-audit-3.0.md) · [README_SECURITY.md](README_SECURITY.md) |
| Integration testing | [docs/integration-testing.md](docs/integration-testing.md) |
| Contributing | [CONTRIBUTING.md](CONTRIBUTING.md) |
| Release process | [docs/releasing.md](docs/releasing.md) |
| Roadmap | [docs/roadmap.md](docs/roadmap.md) |
| Changelog | [CHANGELOG.md](CHANGELOG.md) |
| Sharing & licensing | [docs/sharing-nimcode.md](docs/sharing-nimcode.md) · [docs/licensing.md](docs/licensing.md) |
| Support | [SUPPORT.md](SUPPORT.md) |
| TUI reference | [docs/tui.md](docs/tui.md) |
| Context & continuity | [docs/context-continuity.md](docs/context-continuity.md) · [docs/session-memory.md](docs/session-memory.md) |
| Compaction | [docs/context-compaction.md](docs/context-compaction.md) |
| Session management | [docs/session-management.md](docs/session-management.md) |
| Session integration | [docs/session-integration.md](docs/session-integration.md) · [docs/shared-workspace.md](docs/shared-workspace.md) |
| Multi-agent workflows | [docs/multi-agent-workflows.md](docs/multi-agent-workflows.md) |
| Integration report | [docs/session-integration-implementation-report.md](docs/session-integration-implementation-report.md) |

---

## Community

<p align="center">
  <a href="https://github.com/krizzh7/NimCode">GitHub</a> ·
  <a href="https://github.com/krizzh7/NimCode/issues">Issues</a> ·
  <a href="SECURITY.md">Security reports</a> ·
  <a href="docs/roadmap.md">Roadmap</a> ·
  <a href="CONTRIBUTING.md">Contributing</a> ·
  <a href="LICENSE">Apache-2.0</a>
</p>

<p align="center">
  Discussions are available through the repository when enabled.
  Vulnerabilities are reported privately, never in a public issue.
</p>

<p align="center">
  <sub>Built with Go, Bubble Tea, Lip Gloss, Bubbles, Glamour, and SQLite.<br>
  NimCode is an independent project. NVIDIA NIM is a supported provider, not an endorsement.</sub>
</p>
