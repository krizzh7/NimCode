# NimCode security model

## Assets

- The user's workspace and uncommitted work.
- Host credentials (API keys, SSH keys, cloud configuration).
- The integrity of the machine running NimCode.

## Adversaries

- A model that has been manipulated by prompt injection in repository content.
- Malformed or malicious tool arguments produced by a model.
- A repository containing symlinks or paths crafted to escape the workspace.

The model is treated as untrusted input, not as an authority.

## Controls

### Filesystem

`workspace.Resolve` performs canonical resolution:

1. Reject empty paths and NUL bytes.
2. Join relative paths to the canonical root.
3. Resolve symlinks in the longest existing prefix (`EvalSymlinks`), re-append
   the nonexistent remainder.
4. Compare with `filepath.Rel`; reject `..` and absolute results.
5. Reject known credential locations.
6. Optionally reject a different filesystem device (mount boundary).

Writes re-resolve immediately before an atomic temp-file + rename, detect
directory targets, and never follow a final symlink through the rename.
The residual TOCTOU window (a parent swapped between resolve and rename) is
narrowed but cannot be eliminated without `openat2`-style syscalls; this is
documented rather than overclaimed.

### Tool arguments

Arguments must be a single JSON object. Unknown fields, missing required
fields, wrong types, and invalid enums are rejected before any side effect.
The model cannot invoke a tool that is not registered.

### Permissions

The engine is independent of the UI and of the model. Defaults:

| Operation | Default |
|---|---|
| Workspace read | allowed |
| Write / edit | ask |
| Shell | ask |
| Git write | ask |
| Destructive command | explicit human approval only |
| Checkpoint restore | explicit human approval only |

Auto-approval, if enabled, applies only to non-destructive operations. A
session grant is scoped to the exact command for shell tools and to the tool
name otherwise. Grants live in memory and end with the process.

### Shell

Host execution is a subprocess with the workspace as working directory, a
timeout, bounded output, and process-group cancellation. It is **not** a
sandbox, and NimCode says so in the UI and documentation. Docker mode mounts
only the workspace, drops all capabilities, sets `no-new-privileges`, uses a
read-only root with a tmpfs `/tmp`, limits memory/CPU/PIDs, runs as an
unprivileged user, and disables networking unless enabled. The Docker socket
is not mounted.

### Credentials

- Keys are read only from environment variables.
- Config files containing secret-looking keys are rejected.
- Keys are held in memory, never written to sessions or logs.
- Logging and persistence apply both value-based and shape-based redaction
  (`sk-…`, `nvapi-…`, Bearer tokens, `api_key=…` assignments).

## Non-goals and residual risk

- A user who approves a destructive command has authorized it.
- Host shell commands can do anything the user can do.
- Prompt injection can still influence what the model *proposes*; the
  permission layer limits what it can do without approval.
- Token/context truncation can hide relevant code; it does not create an
  execution vulnerability.
