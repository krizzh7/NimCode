# NimCode 3.1 release readiness audit

Date: 2026-12-06 · Branch: `feature/nimcode-3.1-release-engineering`
Baseline: `feature/nimcode-3.0` at `de4ab17` (working tree clean)

Scope: architecture, provider integrations, orchestration, tools and
permissions, Docker isolation, session encryption, recovery, configuration and
secrets, CI/release workflows, documentation, installation, and licensing.

Classification: **Critical**, **High**, **Medium**, **Low**, **Already
verified**, **Requires external infrastructure**.

## Baseline (reproduced before changes)

- `go build ./...`, `go vet ./...`, `go test ./...` (21 packages) and
  `go test -race ./...` passed.
- The TUI ran in a PTY; the deterministic benchmark reported 100% completion.
- No CI configuration, no release automation, no installer, no license file,
  and no README variants existed.
- Cross-compilation to Windows and macOS was **not** possible: process-group
  and device checks used Unix-only `syscall` fields directly.

## Findings

### Critical

| # | Finding | Resolution |
|---|---|---|
| C1 | **No LICENSE file.** Without one, the project is not legally redistributable, regardless of engineering quality. | **Not fixed**: choosing a license is the owner's legal decision. Documented in README and recorded as a release action item. No license was invented. |

### High

| # | Finding | Resolution |
|---|---|---|
| H1 | Windows/macOS builds failed to compile (Unix-only `syscall` usage in sandbox, workspace, CLI signals). | **Fixed**: platform files (`process_unix/windows`, `device_unix/windows`, `signals_unix/windows`). All six release targets cross-compile. |
| H2 | Version metadata was a hardcoded `0.1.0` const with no commit or date. | **Fixed**: injectable `Version`/`Commit`/`Date` via ldflags; `nimcode version` renders them. |
| H3 | Session encryption key handling accepted group/world-readable keys and symlinks, and had no way to supply a key from the environment. | **Fixed**: `NIMCODE_SESSION_KEY` (hex/base64), symlink rejection, permission check, regression tests. |
| H4 | No CI: nothing enforced formatting, vet, tests, race detection, or cross-platform builds. | **Fixed**: `.github/workflows/ci.yml` with pinned action SHAs and read-only permissions. |
| H5 | No release build automation or artifact definition. | **Fixed**: `.goreleaser.yaml` plus a non-publishing release workflow that uploads artifacts. Publishing remains disabled. |
| H6 | No installer; manual builds were the only path. | **Fixed**: checksum-verifying `scripts/install.sh`, safe `scripts/uninstall.sh`, and `scripts/install_test.sh` (run locally, passing). |
| H7 | No real-infrastructure integration tests for Docker or NVIDIA. | **Mitigated**: optional `-tags integration` tests added; they skip when infrastructure is absent. |

### Medium

| # | Finding | Resolution |
|---|---|---|
| M1 | No dependency vulnerability scanning or static analysis. | **Fixed in CI**: `govulncheck` and `staticcheck` pinned by module version. |
| M2 | No documentation validation. | **Fixed**: `scripts/check-docs.sh` checks required documents and relative links; wired into CI. |
| M3 | Public documentation set incomplete (CONTRIBUTING, SECURITY, SUPPORT, CHANGELOG, developer/architecture/security READMEs). | **Fixed**. |
| M4 | No visual identity assets. | **Fixed**: validated SVG logo/wordmark (dark/light), architecture, orchestration, and social preview. |
| M5 | TOCTOU window between path resolution and write. | **Documented, not eliminated.** Mitigation: re-resolution before atomic rename. A full fix needs `openat2`-style syscalls. |
| M6 | Session encryption key stored beside the database by default. | **Documented**; env-provided key is now supported. This protects DB copies, not a compromised data directory. |
| M7 | Docker isolation and authenticated NVIDIA generation are unproven. | **Requires external infrastructure.** Tests exist and skip honestly. |

### Low

| # | Finding | Resolution |
|---|---|---|
| L1 | No `.github` templates, no issue template. | Left for the owner; not required for correctness. |
| L2 | Installer supports Unix only (Windows uses the zip artifact). | Documented explicitly. |
| L3 | macOS/Windows test execution is not exercised locally. | CI runs tests on Ubuntu and macOS; Windows is build-verified only, since the test suite depends on Unix shell semantics. |

### Already verified (reproduced)

- Workspace containment, permission enforcement, destructive denial, strict
  tool argument validation, recovery attribution, SSE streaming and retries,
  structured-output downgrade, session encryption round-trip, memory trust
  gate, verification with real `go test` execution, deterministic benchmarks,
  model comparison with mock providers, dependency graph, and the TUI.

### Requires external infrastructure

- **Docker:** real container startup and isolation checks
  (`go test -tags integration ./internal/sandbox -run Docker`). No runtime is
  available in this environment; argv-level guarantees are unit-tested.
- **NVIDIA:** authenticated streaming, tool calls, context-length errors, and
  cancellation (`go test -tags integration ./internal/provider/openai -run NVIDIA`).
  No API key is available; the endpoint and error paths were exercised with a
  dummy key. Rate-limit retry and model fallback are unit-tested because they
  cannot be forced reliably against a live service.
- **Live model benchmark suite:** requires a configured key and model.
- **Sustained 60 FPS for arbitrarily long conversations:** requires profiling
  on representative long sessions; only typical-content benchmarks exist.

## Release action items for the owner

1. Choose and commit a LICENSE (legal decision; nothing was invented).
2. Decide maintainer/contact details for SECURITY.md and SUPPORT.md.
3. Authorize pushing this branch, tagging a release, and publishing artifacts.
4. Enable GitHub Security Advisories and branch protection.
5. Run the integration suites on a machine with Docker and an NVIDIA key.

## Conclusion

All engineering-controllable release blockers found in this audit are fixed
except the license decision, which belongs to the owner. Docker, NVIDIA, live
model benchmarks, and long-session performance remain externally constrained
and are documented as unverified rather than claimed.
