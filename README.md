# NimCode

**Intelligence. Engineering. Inside your terminal.**

NimCode is a terminal AI coding agent and development environment written in Go.
It understands a workspace, plans and executes engineering tasks, edits files,
runs commands, works with Git, and streams everything through a responsive
Bubble Tea interface. It is a single static binary: no Python, Node.js, browser,
or separate runtime is required.

```
┌──────────────────────────────────────────────────────────────┐
│ NimCode  Intelligence. Engineering…        model · provider ● │
├────────────────────────────────────────────┬─────────────────┤
│  conversation                              │ MODEL           │
│  (streamed Markdown, tool cards, diffs)     │ PROVIDER        │
│                                            │ TOKENS          │
│                                            │ CONTEXT         │
│                                            │ GIT             │
├────────────────────────────────────────────┴─────────────────┤
│ › composer (multiline)                                        │
├──────────────────────────────────────────────────────────────┤
│ state │ hints                            workspace · branch   │
└──────────────────────────────────────────────────────────────┘
```

## Features

- **Real tool-using agent** with an iterative reason → act → observe loop,
  a configurable step limit (default 20), cancellation, and structured errors.
- **Specialist team orchestration:** a sequential architect → developer →
  reviewer → testing → security pipeline (`/team`), with per-stage modes, step
  budgets, completion criteria, and file-overlap detection.
- **Independent review engine:** deterministic diff rules plus validated model
  findings, severity levels, and file:line references (`/review`, `nimcode review`).
- **Task checkpoints and recovery:** failed tasks can be inspected and restored
  file-by-file without discarding unrelated or post-task user changes (`/recover`).
- **Four modes:** `agent` (autonomous), `plan` (read-only planning), `ask`
  (read-only Q&A), and `review` (severity-ranked change review).
- **Provider independence:** NVIDIA NIM (default), OpenAI, OpenRouter, Ollama,
  and any OpenAI-compatible endpoint, including SSE streaming and streamed
  tool-call argument accumulation.
- **Workspace intelligence:** persistent incremental indexing, `.gitignore`
  handling, language/symbol/import extraction, dependency graph, cross-file
  references, change-impact analysis, related-test discovery, architectural
  boundary detection, build system detection, relevance scoring, and
  token-budgeted context packing.
- **Autonomous verification and repair:** detects the project's test runner,
  executes it, parses failures, attributes them to changed files, and repairs
  within strict iteration limits and recovery checkpoints (`/verify`,
  `nimcode verify`).
- **Persistent project memory:** architecture decisions, conventions,
  dependencies, instructions, task summaries, and unresolved issues with
  provenance, timestamps, and confidence. Model-generated memories stay
  unconfirmed until a human trusts them (`/memory`, `nimcode memory`).
- **Benchmark laboratory:** repeatable deterministic and real-model suites
  measuring completion, test pass rate, review precision, false positives,
  recovery, tokens, time, and provider latency, persisted and shown by
  `/benchmark` (`nimcode benchmark`).
- **Multi-model orchestration:** per-stage provider, model, fallback list,
  token budget, and structured-output request, plus an independent reviewer
  model/provider.
- **Model comparison:** the same prompt against several configured models,
  read-only and isolated, reporting latency, time to first token, token usage,
  and per-model failures (`/compare`, `nimcode compare`).
- **Architecture explorer:** dependency graph summary and per-file imports,
  direct dependents, transitive impact, related tests, and boundaries
  (`/deps`, `nimcode deps`).
- **13 tools:** read/write/edit file, list/search files, shell, Git status,
  diff, log, branch, create branch, commit, and checkpoint restore.
- **Defense in depth:** canonical-path workspace containment, strict tool
  argument validation, a centralized permission engine, and always-explicit
  approval for destructive operations.
- **Git-native:** status, diffs, branches, commits, and hidden-ref checkpoints
  with restore.
- **Durable sessions** in SQLite with resume, search, export (Markdown/JSON),
  and deletion.
- **Polished TUI:** Catppuccin Mocha (default), Tokyo Night, and Monochrome
  themes; command palette; sidebar with context gauge, activity timeline, tool
  history, and review counts; streaming viewport; tool cards with diffs and
  card navigation; inline approval prompts; responsive layout.

## Installation

### Release installer (Linux/macOS)

Once a public release has been published:

```sh
curl -fsSL https://raw.githubusercontent.com/krizzh7/NimCode/master/scripts/install.sh | sh
```

The installer detects OS/architecture, downloads the official release archive,
verifies its SHA-256 checksum, and installs to `~/.local/bin`. It never executes
the downloaded binary. Pin a version with `--version`, choose a directory with
`--dir`, and pass `--force` to overwrite non-interactively.

Until a release exists, this command cannot succeed; use the source install
below. See [docs/first-install.md](docs/first-install.md) for Windows and a
step-by-step walkthrough.

### From source

Requirements: Go 1.25+ (the module toolchain may select a newer version).

```sh
git clone https://github.com/krizzh7/NimCode
cd NimCode
go build -trimpath -o nimcode ./cmd/nimcode
install -m 0755 nimcode ~/.local/bin/nimcode
```

`go install` is not usable yet: the module path is `github.com/nimcode/nimcode`
while the repository is `github.com/krizzh7/NimCode`, so the proxy cannot
resolve it. See [docs/releasing.md](docs/releasing.md#module-path) for the two
options; use the source build or a release archive meanwhile.

Uninstall with `scripts/uninstall.sh`; it removes only the binary and keeps
configuration, sessions, and memories.

The SQLite driver is pure Go (`modernc.org/sqlite`), so the binary is static
apart from libc-free Go runtime requirements.

## Quick start

```sh
export NVIDIA_API_KEY=nvapi-...      # never put keys in config files
nimcode init                         # optional starter config
nimcode                              # launch the TUI
nimcode run "add a --verbose flag and update the tests"
```

## Configuration

Default location: `~/.config/nimcode/config.yaml`. Precedence is
**defaults → YAML file → `NIMCODE_*` environment variables → CLI flags**.
Secrets are read only from the environment variable named by `api_key_env`;
a config file containing `api_key`, `token`, `password`, or `secret` is rejected.

```yaml
provider: nvidia
model: nvidia/nemotron-3.5-lightning-30b-a3b
base_url: https://integrate.api.nvidia.com/v1
api_key_env: NVIDIA_API_KEY
workspace: ""
theme: mocha              # mocha | tokyo | mono
sidebar: true
auto_approve: false
shell_timeout: 30s
request_timeout: 5m
max_steps: 20
context_budget: 12000
history_budget: 24000   # auto-compaction threshold (0 disables)
log_level: info
reviewer_model: ""       # optional separate model for /review
reviewer_provider: ""    # optional separate provider preset for /review
exclude: [.git, node_modules, vendor, dist, .nimcode]
models:
  - nvidia/nemotron-3.5-lightning-30b-a3b
docker:
  enabled: false
  image: debian:bookworm-slim
  network: false
  memory: 512m
  cpus: "1"
  shell: bash
permissions:
  trust_reads: true
  allow_destructive: false
session:
  data_dir: ""
  encrypt: false         # AES-GCM for message content (key beside the DB)
  key_file: ""           # defaults to <data_dir>/session.key
team:
  models:
    reviewer:            # architect | developer | reviewer | testing | security
      provider: ""       # provider preset; empty = session provider
      model: ""          # empty = session model
      fallback_models: []
      max_steps: 6
      token_budget: 0    # 0 = unbounded
      structured: false  # request JSON output when supported
```

`nimcode config` prints the resolved configuration without secrets.

### Providers

| Provider   | Base URL                              | Key variable        |
|------------|---------------------------------------|---------------------|
| `nvidia`   | `https://integrate.api.nvidia.com/v1`  | `NVIDIA_API_KEY`    |
| `openai`   | `https://api.openai.com/v1`            | `OPENAI_API_KEY`    |
| `openrouter` | `https://openrouter.ai/api/v1`       | `OPENROUTER_API_KEY`|
| `ollama`   | `http://127.0.0.1:11434/v1`            | (none)              |
| `custom`   | set `--base-url`                      | `--api-key-env`     |

```sh
nimcode --provider openai --model gpt-4o-mini
nimcode --provider ollama --model llama3.1
nimcode --provider custom --base-url http://localhost:8000/v1 \
        --api-key-env MY_KEY --model my-model
```

NIMCode detects endpoints that reject `tools` or `stream_options` and retries
without them, so partially compatible servers still work (tool calling is
simply unavailable there).

## Using the TUI

| Key | Action |
|-----|--------|
| `enter` | send |
| `ctrl+j` / `alt+enter` | newline (`shift+enter` where the terminal reports it) |
| `ctrl+p` | command palette (fuzzy search) |
| `ctrl+b` | toggle sidebar |
| `ctrl+o` | expand/collapse tool cards |
| `tab` | complete a slash command, or switch focus between composer and conversation |
| `pgup` / `pgdn` | scroll conversation |
| `j` / `k` | scroll while the conversation is focused |
| `ctrl+c` | cancel the running agent, or quit |
| `ctrl+d` | quit when the composer is empty |

## Commands

Slash commands in the TUI, also usable from the command palette:

```
/help /model /provider /theme /agent /plan /ask /review
/context /map /deps /diff /git /commit /checkpoint /recover /team
/verify /memory /benchmark /compare
/resume /export /stats /permissions /clear /compact /quit
```

CLI:

```
nimcode                launch the TUI
nimcode run [prompt]   one headless agent task (stdin if no prompt)
nimcode team [task]    run the specialist pipeline headlessly
nimcode review         review uncommitted changes (--no-model for rules only)
nimcode verify         run tests (--fix for bounded repair)
nimcode benchmark      run the deterministic suite (--model for a real model)
nimcode compare        compare models on one prompt (--models a,b)
nimcode deps [file]    dependency graph, impact, related tests
nimcode memory         list|add|search|confirm|reject|correct|delete|context
nimcode version
nimcode init           write a starter config
nimcode config         print resolved config
nimcode doctor         environment checks
nimcode sessions list|show <id>|search <q>|delete <id>
```

## Security model

- **Workspace containment.** Every file tool resolves paths canonically
  (`filepath.Abs` + `filepath.EvalSymlinks` of the longest existing prefix) and
  compares with `filepath.Rel`, never a string prefix. Traversal, absolute
  escapes, symlink escapes, prefix siblings, cross-device mounts (unless
  allowed), and known credential locations (`~/.ssh`, `~/.aws`, …) are rejected.
- **Validation.** Tool arguments are parsed strictly and checked against the
  declared schema (required, unknown fields, types, enums) before execution.
  Model output never bypasses this.
- **Permissions.** The engine is independent of the TUI. Reads are trusted by
  default; writes, shell commands, and Git writes ask. Auto-approval can cover
  non-destructive work only. Destructive commands (for example `rm -rf`,
  `git reset --hard`, `mkfs`) and checkpoint restores always require explicit
  human approval.
- **Shell execution.** Host commands are ordinary subprocesses and are **not
  sandboxed**; they run in the workspace with a 30s default timeout, bounded
  output, and process-group cancellation. Docker mode is the isolated option.
- **Credentials.** API keys live in memory and are never written to config,
  sessions, logs, or errors; log output is redacted by shape and by value.

See [docs/security.md](docs/security.md) for the full threat model and
[docs/architecture.md](docs/architecture.md) for the design.

### Docker isolation

```sh
nimcode --docker        # requires Docker and the configured image
```

The container mounts only the workspace, runs unprivileged with all Linux
capabilities dropped, `no-new-privileges`, a read-only root filesystem, a
tmpfs `/tmp`, memory/CPU/PID limits, and no network unless `docker.network: true`.
The Docker socket is never mounted. Docker is unavailable in some environments;
NimCode reports that clearly instead of pretending to isolate.

## Sessions

Stored in `~/.local/share/nimcode/nimcode.db` (override with
`session.data_dir` or `NIMCODE_DATA_DIR`). Every turn is saved automatically.
`/resume` lists and restores sessions; `/export md|json` writes to
`~/.local/share/nimcode/exports/`. Content is credential-redacted before it is
persisted.

## Development

```sh
go mod tidy
go vet ./...
go test ./...
go test -race ./...
go build -trimpath -o nimcode ./cmd/nimcode
```

Project layout:

```
cmd/nimcode        entry point
internal/
  agent            model/tool loop, modes
  app              runtime wiring
  bench            deterministic and model benchmark suites
  cli              Cobra commands
  commands         slash-command parser and catalog
  config           YAML/env/flags, validation
  context          workspace indexer, dependency graph, context packer
  conv             conversation message types
  diff             unified diffs
  gitx             Git operations
  logx             structured, redacting logs
  memory           persistent project knowledge
  metrics          session measurements
  orchestra        sequential specialist pipeline
  permissions      centralized approval policy
  provider         provider interface
  provider/openai  OpenAI-compatible client and SSE parser
  recovery         task checkpoints and attributed restore
  redact           credential redaction
  review           deterministic and validated model review
  sandbox          host/Docker shell execution
  sessions         SQLite persistence
  tools            tool schemas, validation, execution
  tui              Bubble Tea interface
  verify           test execution, failure parsing, bounded repair
  version          release identifier
  workspace        filesystem containment
```

## Known limitations

- Host shell execution is not a security sandbox; use `--docker` for isolation.
- Docker isolation was argument-verified but not executed in the build
  environment (no container runtime). Authenticated NVIDIA generation was not
  verified either (no API key); the endpoint and error paths were.
- Git checkpoints cover tracked changes only (the same limitation as
  `git stash create`); task recovery covers tool-attributed files and reports
  unattributed changes instead of restoring them.
- Context sizing uses an approximate token estimate (bytes/4), not a
  provider-specific tokenizer.
- Tool calling requires a provider that supports it; NimCode degrades to plain
  chat when an endpoint rejects tools.
- `shift+enter` depends on terminal support; `ctrl+j` always inserts a newline.
- One workspace per process; there is no multi-root indexing.
- Session encryption is opt-in and keeps the key beside the database by
  default; it protects database copies and backups, not a compromised data dir.
- The model benchmark suite and per-stage alternative providers require their
  API keys; without credentials only the deterministic suite runs.

See [docs/audit-2.0.md](docs/audit-2.0.md) for the 2.0 audit and what is
verified versus unverified.

## Troubleshooting

- **"API key is not set"** — export the variable shown by `nimcode config`
  (`NVIDIA_API_KEY` by default). Keys in the config file are rejected.
- **"provider returned HTTP 400 …"** — the error includes an actionable hint;
  check the model name and parameters, and for context-length errors run
  `/compact` or lower `context_budget`. 401 means a missing/invalid key, 429 is
  rate limiting, 5xx is a provider outage.
- **TUI looks garbled** — use a UTF-8 terminal with 256-color or truecolor
  support, or `/theme mono`.
- **Commands time out** — raise `shell_timeout` or use a faster command;
  timeouts kill the whole process group.
- **`docker: command not found`** — install Docker or drop `--docker`.
- **Session database locked** — only one NimCode process should write to a data
  dir; SQLite busy timeouts handle short contention.

## License

Apache License 2.0. See [LICENSE](LICENSE) and
[docs/licensing.md](docs/licensing.md) for the rationale and a comparison with
MIT and GPL-3.0.

## Documentation

- [README_SHORT.md](README_SHORT.md) — one-screen overview
- [README_DEVELOPER.md](README_DEVELOPER.md) — build, test, and contribute
- [README_ARCHITECTURE.md](README_ARCHITECTURE.md) — architecture entry point
- [README_SECURITY.md](README_SECURITY.md) — security summary
- [docs/architecture.md](docs/architecture.md) · [docs/security.md](docs/security.md)
- [docs/first-install.md](docs/first-install.md) · [docs/provider-setup.md](docs/provider-setup.md)
- [docs/sharing-nimcode.md](docs/sharing-nimcode.md) · [docs/releasing.md](docs/releasing.md) · [docs/licensing.md](docs/licensing.md)
- [docs/integration-testing.md](docs/integration-testing.md)
- [docs/release-readiness-3.1.md](docs/release-readiness-3.1.md)
- [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) · [SUPPORT.md](SUPPORT.md) · [CHANGELOG.md](CHANGELOG.md)
