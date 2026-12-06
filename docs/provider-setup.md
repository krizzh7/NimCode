# Provider setup

NimCode speaks the OpenAI-compatible chat completions API. Credentials are
read from the environment only.

| Provider | Preset | Base URL | Key variable |
|---|---|---|---|
| NVIDIA NIM (default) | `nvidia` | `https://integrate.api.nvidia.com/v1` | `NVIDIA_API_KEY` |
| OpenAI | `openai` | `https://api.openai.com/v1` | `OPENAI_API_KEY` |
| Anthropic (native) | `anthropic` | `https://api.anthropic.com/v1` | `ANTHROPIC_API_KEY` |
| Google Gemini (native) | `gemini` | `https://generativelanguage.googleapis.com/v1beta` | `GEMINI_API_KEY` |
| OpenRouter | `openrouter` | `https://openrouter.ai/api/v1` | `OPENROUTER_API_KEY` |
| Ollama | `ollama` | `http://127.0.0.1:11434/v1` | none |
| Custom | `custom` | `--base-url` | `--api-key-env` |

```sh
export NVIDIA_API_KEY="nvapi-..."
nimcode --provider nvidia --model nvidia/nemotron-3.5-lightning-30b-a3b
```

Anthropic and Gemini use native adapters (Messages and generateContent APIs)
with streaming and tool calling. Model names change frequently, so these
presets assume no model: pass `--model`. Structured-output translation for
Gemini and Anthropic is not implemented and is reported as unsupported.

## Capability detection

NimCode starts optimistic and downgrades per endpoint:

- If the provider rejects `tools`, it retries without tools and tells you.
- If it rejects `stream_options`, it retries without usage-in-stream.
- If it rejects `response_format`, structured output is disabled.

This is why partially compatible servers still work.

## Reviewer and specialist models

```yaml
reviewer_provider: openai
reviewer_model: gpt-4o-mini
team:
  models:
    architect: {model: "nvidia/nemotron-3.5-lightning-30b-a3b", max_steps: 4}
    developer: {model: "nvidia/nemotron-3.5-lightning-30b-a3b", fallback_models: ["nvidia/nemotron-3.5-bolt-e4b"], token_budget: 60000}
    reviewer:  {provider: openai, model: gpt-4o-mini}
    testing:   {max_steps: 10}
    security:  {max_steps: 6, structured: true}
```

Each stage can set `provider`, `model`, `fallback_models`, `max_steps`,
`token_budget`, and `structured`. Fallback happens only before any output.

## Secrets

Never put keys in `config.yaml`; NimCode rejects secret keys, including nested
ones. Use `api_key_env` to name the environment variable.

## Diagnostics

`nimcode doctor` checks the workspace, key presence, Git, Docker, and data dir.
Provider HTTP errors carry actionable hints (401 key, 429 rate limit, context
window, 5xx outage) without printing credentials.
