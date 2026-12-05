# First install

A beginner-friendly setup guide. You do **not** need Go to use a release
build; you do need Go only if you build from source.

## 1. Download or install NimCode

**Release installer (Linux/macOS)** — available once a public release exists:

```sh
curl -fsSL https://raw.githubusercontent.com/krizzh7/NimCode/master/scripts/install.sh | sh
```

It downloads the official archive, verifies its SHA-256 checksum, and installs
to `~/.local/bin`. It never executes the downloaded binary.

**From source (works today):**

```sh
git clone https://github.com/krizzh7/NimCode
cd NimCode
go build -trimpath -o nimcode ./cmd/nimcode
install -m 0755 nimcode ~/.local/bin/nimcode
```

**Windows:** download the `windows_amd64` (or `arm64`) `.zip` from a release,
extract `nimcode.exe`, and add its folder to `PATH`:

```powershell
[Environment]::SetEnvironmentVariable("Path", $env:Path + ";C:\Tools\nimcode", "User")
```

## 2. Make sure `nimcode` is on PATH

```sh
export PATH="$HOME/.local/bin:$PATH"   # add to ~/.profile or ~/.zshrc
nimcode version
```

## 3. Configure your API key

NimCode never bundles credentials. Export your own key:

```sh
export NVIDIA_API_KEY="nvapi-..."      # add to your shell profile
```

Keys belong in the environment only. NimCode rejects config files containing
secret keys.

## 4. Choose a provider and model

NVIDIA NIM is the default. Use OpenAI, OpenRouter, Ollama, or any
OpenAI-compatible endpoint with flags or config:

```sh
nimcode --provider openai --model gpt-4o-mini
nimcode --provider ollama --model llama3.1
nimcode --provider custom --base-url http://localhost:8000/v1 \
        --api-key-env LOCAL_KEY --model my-model
```

See [provider-setup.md](provider-setup.md).

## 5. Launch

Run `nimcode` inside the project you want to work on. The TUI opens with the
conversation, sidebar, composer, and status bar.

```sh
cd ~/my-project
nimcode
```

Try:

- `explain the architecture of this project`
- `/plan add input validation to the config loader`
- `/verify` to run the project's tests
- `/help` for commands and keys

## 6. Basic commands

```
/help /model /provider /theme /plan /ask /review /verify
/team /compare /context /map /deps /diff /git /checkpoint
/recover /resume /export /stats /permissions /clear /compact /quit
```

## 7. Troubleshooting

- **`API key is not set`** — export the variable shown by `nimcode config`.
- **`provider returned HTTP 401`** — the key is missing or invalid.
- **`HTTP 429`** — rate limited; retry after a pause.
- **`context window` errors** — run `/compact` or lower `context_budget`.
- **Tools not working** — the endpoint may not support tool calling; NimCode
  retries without tools and tells you.
- **Garbled TUI** — use a UTF-8 terminal with 256-color support, or
  `/theme mono`.
- **`nimcode doctor`** checks workspace, key, Git, Docker, and data directory.
