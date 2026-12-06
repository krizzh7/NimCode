# Configuration reference

Moved from the root README. See also [provider-setup.md](provider-setup.md).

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


## Sessions


Stored in `~/.local/share/nimcode/nimcode.db` (override with
`session.data_dir` or `NIMCODE_DATA_DIR`). Every turn is saved automatically.
`/resume` lists and restores sessions; `/export md|json` writes to
`~/.local/share/nimcode/exports/`. Content is credential-redacted before it is
persisted.

