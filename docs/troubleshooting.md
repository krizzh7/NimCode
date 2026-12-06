# Troubleshooting

Moved from the root README.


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

