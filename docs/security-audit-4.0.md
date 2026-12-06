# NimCode security audit 4.0 (Phase 1)

Date: 2026-12-06 · Branch: `feature/nimcode-ui-redesign`
Method: source inspection of every trust boundary, existing regression tests,
the full suite under `-race`, and targeted new tests. No external penetration
testing was performed.

## Verified controls

| Area | Control | Evidence |
|---|---|---|
| Workspace containment | Canonical resolution (`Abs` + longest-prefix `EvalSymlinks`), `filepath.Rel` containment, symlink/nonexistent/prefix-sibling/device/credential-path rejection | `internal/workspace` tests |
| Tool arguments | Strict single JSON object; unknown/missing fields and wrong types rejected before side effects | `internal/tools` tests |
| Permissions | Central engine independent of UI/model; destructive operations never auto-approved | `internal/permissions` tests |
| Shell bounds | Timeout, bounded output, separate stderr, process-group kill | `internal/sandbox` tests |
| Docker argv | Workspace-only mount, `--cap-drop ALL`, no-new-privileges, read-only root, limits, no network by default, no socket | fake-docker tests |
| Credential handling | Environment-only keys; recursive config secret rejection; value+shape redaction | config/redact tests |
| Session encryption | Optional AES-GCM; key permission/symlink checks; plaintext rows readable | `internal/sessions` tests |
| Recovery | Only tool-attributed files restored; post-task conflicts and unrelated changes preserved | `internal/recovery` tests |
| Review grounding | Model findings rejected unless file/line/evidence match real content | `internal/review` tests |
| Memory trust | Model proposals capped at 0.5 and excluded from context until confirmed | `internal/memory` tests |
| Prompt injection boundary | Model output cannot register tools, change policy, bypass validation, or escape the workspace | design + tool/permission tests |

## Findings

| # | Severity | Finding | Status |
|---|---|---|---|
| 1 | High | Host shell children inherited the provider API key, so any build/test script could read or exfiltrate it. | **FIXED**: `sandbox.Runner.ScrubEnv` removes the configured key variable from child environments; regression test added. |
| 2 | Medium | Destructive-command detection is regex-based and can be bypassed by obfuscation or interpreters. It is a backstop, not a sandbox. | **Residual**: auto-approve defaults off; Docker mode is the isolation option. Documented. |
| 3 | Medium | Recovery backups copy workspace files (possibly including secrets) into the data directory. Directories are 0700 but backups are not encrypted. | **Residual**, documented. Session encryption does not cover recovery backups. |
| 4 | Medium | Session content is plaintext SQLite unless `session.encrypt` is enabled; the key may sit beside the database. | **Residual**, documented; env-provided key supported. |
| 5 | Medium | Docker isolation and authenticated NVIDIA calls remain unverified in this environment. | **Requires infrastructure**; never claimed as verified. |
| 6 | Low | TOCTOU window between resolution and atomic rename. | **Residual**; re-resolution before write narrows it. |
| 7 | Low | `git_commit` stages the whole tree and could commit a secret. | **Residual**: requires approval; users should review the diff. |
| 8 | Low | Update check contacts GitHub once per day. It sends no credentials and can be disabled. | **Accepted**; `NIMCODE_NO_UPDATE_CHECK=1`. |
| 9 | Info | Auto-approve permits non-destructive changes chosen by the model. | Explicit user policy; destructive work remains gated. |
| 10 | Info | Skill/plugin/MCP content, once added, would be instructions from outside the model and must be treated as untrusted. | Design note for future work. |

## Threat model summary

Assets: the workspace, uncommitted user work, host credentials, and the host.
Adversaries: a manipulated model, malformed tool arguments, and a hostile
repository. The model is treated as untrusted input; authorization always
comes from the permission engine and the human.

## Residual risk statement

No finding in this audit proves the workspace containment, permission engine,
or credential redaction can be bypassed through normal tool invocation. The
documented residuals are environmental (TOCTOU), configuration-dependent
(encryption, auto-approve), or infrastructural (Docker/NVIDIA verification),
not hidden.

## Phase 2 status

MCP servers, plugins, and skills were requested as Phase 2. This increment did
not implement them; the roadmap records them as planned, and no partial or
placeholder interface was added. A skill/plugin/MCP design must keep all
external content untrusted and route every tool call through the same
permission engine.
