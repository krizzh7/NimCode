# NimCode 3.0 security validation

Date: 2026-12-06 · Branch: `feature/nimcode-3.0`

Each area states what was inspected, what was verified by tests or the real
binary, and what remains unverified. Unverified properties are not claimed.

## 1. API key handling

**Verified**
- Keys are read only from the environment variable named by `api_key_env`
  (per-provider presets use their own variable). Tests cover missing keys.
- Config files containing secret keys are rejected, including nested keys
  (`docker.password`) and list entries. `api_key_env` is explicitly allowed.
- Keys are redacted from logs, errors, and persisted session content by shape
  (`sk-`, `nvapi-`, Bearer, `api_key=`) and by exact value. Tests assert no
  leakage in exports.
- A dummy key against the live NVIDIA endpoint produced a clean HTTP 401; the
  key did not appear in output.

**Residual**
- Environment variables are visible to same-user processes. No OS keyring
  integration exists.

## 2. Session storage

**Verified**
- Data directory is created `0700`; database files live there.
- Message content and tool-call arguments pass through credential redaction
  before persistence.
- Optional AES-256-GCM encryption of message content and tool-call JSON
  (`session.encrypt: true`), with a random 32-byte key file created `0600`.
  Tests confirm ciphertext at rest, correct decryption on reopen, plaintext
  rows still readable (backward compatibility), and failure with the wrong key.

**Residual / limitation**
- The key file lives beside the database by default. This protects database
  copies and backups that lack the key, not an attacker who can read the whole
  data directory. Full-disk encryption or a keyring is the appropriate control
  against that adversary.
- Encryption is opt-in; metadata (title, workspace, model) is not encrypted.

## 3. Filesystem containment

**Verified by tests**
- `../` traversal, absolute escapes, symlinked-parent escapes (including
  nonexistent nested destinations), prefix siblings (`/ws` vs `/ws-evil`),
  NUL bytes, protected credential locations, and cross-device mounts are
  rejected; paths inside the workspace are accepted.
- Canonicalization uses `filepath.Abs` + `EvalSymlinks` of the longest existing
  prefix, and containment uses `filepath.Rel`, not string prefixes.

**Residual**
- A TOCTOU window remains between resolution and the final rename; parent
  symlink swaps are re-checked immediately before writes but cannot be
  eliminated without `openat2`-style syscalls.

## 4. Shell execution

**Verified**
- Host commands are ordinary unsandboxed subprocesses in the workspace
  directory, with a timeout, separate stdout/stderr, exit code, duration,
  bounded output, and process-group kill (children do not survive). Tests cover
  timeout, cancellation, exit codes, and output limits.
- The UI and docs explicitly label host execution as not sandboxed.

## 5. Docker isolation

**Not verified end-to-end**: no container runtime exists in this environment.
The constructed argv is asserted by tests: workspace-only mount, `--cap-drop
ALL`, `no-new-privileges`, read-only root with tmpfs, memory/CPU/PID limits,
unprivileged user, `--network none` by default, no privileged mode, and no
Docker socket. A fake-docker end-to-end run confirms the wiring. Real isolation
is a claim for a machine with Docker.

## 6. Permission enforcement

**Verified**
- The engine is independent of the UI and the model. Reads are trusted;
  writes, shell, and Git writes ask; destructive operations are never approved
  by auto mode (tests). Session grants are scoped to an exact command or a tool.
- No tool can change the permission engine's configuration. The model cannot
  grant itself approval; approval is a human (or an explicit startup policy).
- The repair loop routes agent tool calls through the same engine; the test
  command itself runs because the user explicitly invoked `verify`.

## 7. Recovery correctness

**Verified by tests**
- Baseline snapshots preserve pre-task user changes; only tool-attributed
  files are restored; files changed after the task are reported as conflicts
  and preserved; unattributed (for example shell-made) changes are reported,
  never auto-restored; successful tasks discard their backups; restore works
  after reopening the checkpoint from disk.
- Checkpoints are bounded (5000 files, 256 MB, 8 MB per file) and skip
  symlinks, reporting skipped paths.

**Residual**
- Attribution relies on tool-reported paths. Shell-created changes appear as
  unattributed; Git checkpoints cover tracked files separately.

## 8. Model-generated tool arguments

**Verified by tests**
- Arguments must be one JSON object; unknown fields, missing required fields,
  wrong types, and invalid enums are rejected before any side effect.
- Unknown tools are rejected. Paths are contained. Shell commands pass through
  destructive detection and approval.
- Duplicate calls and calls from interrupted streams are never executed.

## 9. Prompt injection boundaries

**Verified by design and tests**
- Repository content can influence what the model *proposes*; it cannot grant
  permissions, register tools, bypass schema validation, or escape the
  workspace. The approval prompt displays the actual tool, paths, command, and
  environment from the request, not model prose.
- Auto-approval excludes destructive operations; checkpoint restores always
  require explicit approval.

**Residual**
- With auto-approve enabled, the model can make unsafe but non-destructive
  changes inside the workspace. That is the user's explicit policy choice;
  recovery and review mitigate it.

## 10. Verification honesty

`verify.Result.Passed` is only true when a command was actually executed,
exited zero, did not time out, and did not emit a failure marker. Tests cover a
sneaky `exit 0` with a `--- FAIL` line and a timeout. Repair only reports
success after a rerun passes.

## Summary

| Area | Status |
|---|---|
| API key handling | VERIFIED (residual env exposure) |
| Session storage encryption | VERIFIED (key-location limitation documented) |
| Filesystem containment | VERIFIED (TOCTOU residual) |
| Host shell execution | VERIFIED as unsandboxed |
| Docker isolation | ARGUMENT-VERIFIED ONLY |
| Permission enforcement | VERIFIED |
| Recovery correctness | VERIFIED (attribution limitation) |
| Tool argument validation | VERIFIED |
| Prompt injection boundaries | VERIFIED by design; residual auto-approve risk |
| Authenticated NVIDIA generation | NOT VERIFIED (no API key) |
