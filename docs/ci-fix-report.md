# CI fix report

Date: 2026-12-06 · Branch: `fix/ci-security-static-analysis`
Base: `feature/nimcode-readme-showcase` at `549606e`

## 1. Root cause of the govulncheck failure

The scan used a vulnerable Go standard library (go1.27.1) and three outdated
third-party modules that are actually reached by NimCode code. `govulncheck`
exited 3 with twelve reachable findings. GitHub CLI was unavailable, so the
Actions logs could not be downloaded; the jobs were reproduced locally with the
same pinned tool versions.

## 2. Vulnerabilities identified

Reachable: GO-2026-6859, GO-2026-6809, GO-2026-6617, GO-2026-6613,
GO-2026-6611, GO-2026-6610, GO-2026-6608, GO-2026-6607, GO-2026-6605,
GO-2026-6603 (standard library and `golang.org/x/net`), GO-2026-5970
(`golang.org/x/text`), GO-2026-5320 (`github.com/yuin/goldmark`).

Not reachable but present in imported packages after the first upgrade:
GO-2026-6866 and GO-2026-6860 in `golang.org/x/net` v0.60.0. Both were removed
by moving to v0.62.0 instead of being ignored.

Details and reachability traces: [ci-failure-analysis.md](ci-failure-analysis.md).

## 3. Toolchain version

| | Before | After |
|---|---|---|
| `go.mod` go directive | `1.26.0` | `1.27.4` |
| Local toolchain | go1.27.1 | go1.27.4 (auto-selected) |
| CI `setup-go` | go-version-file → 1.26.x | go-version-file → 1.27.4 |

`https://go.dev/dl/?mode=json` reported the supported lines as go1.27.4 and
go1.26.11. The 1.27 line was chosen because the local toolchain and all stdlib
fixes above are on it. No `toolchain` directive was added; the `go` directive is
sufficient with `GOTOOLCHAIN=auto`.

## 4. Dependency versions

| Module | Before | After | Why |
|---|---|---|---|
| `golang.org/x/net` | v0.38.0 | v0.62.0 | four reachable + two unreachable advisories |
| `golang.org/x/text` | v0.30.0 | v0.43.0 | GO-2026-5970; v0.43.0 required by x/net v0.62.0 |
| `github.com/yuin/goldmark` | v1.7.13 | v1.7.17 | GO-2026-5320 |
| `golang.org/x/term` | v0.36.0 | v0.47.0 | transitive requirement of the upgraded modules |

No blanket `go get -u` was run.

## 5. Static analysis failures and their actual source

All seven came from **staticcheck** (v0.8.2), not `go vet` and not the compiler
(`go vet ./...` was clean): six U1000 unused declarations and one SA4006 in a
test. Each was inspected for callers before removal; none represented missing
functionality. Full reasoning is in
[ci-failure-analysis.md](ci-failure-analysis.md).

## 6. Code changes

- Removed `appendUnique` (orchestra), `httpStream.sent`, `exitCode`,
  `boolProp`, `itoa` (tools), the now-unused `strconv` import, and
  `agentDoneMsg.err`.
- Fixed the TUI test to assert the approval overlay is dismissed, using the
  previously discarded value and increasing coverage.
- Normalized `GOROOT`/`GOTOOLCHAIN` in the verify test helper to remove an
  inherited toolchain mismatch (the parent `go test` exports GOROOT for an
  auto-selected toolchain while a nested `go` may come from PATH). No assertion
  was weakened.

## 7. Tests executed and results

Local verification:

- `gofmt -l .` — clean
- `go mod tidy` — no changes needed
- `go vet ./...` — pass
- `staticcheck ./...` (v0.8.2) — pass
- `go test ./...` — 21 packages pass
- `go test -race ./...` — pass
- `govulncheck ./...` (v1.10.0) — exit 0, **no vulnerabilities found**
- `go build -trimpath -o nimcode ./cmd/nimcode` — pass
- Cross builds: linux/amd64, linux/arm64, darwin/amd64, darwin/arm64,
  windows/amd64, windows/arm64 — all pass
- Binary: `version`, `--help`, `deps`, deterministic `benchmark`
  (100% completion/test pass, precision 1.00, recovery 100%), `memory`,
  `verify` (executed `go test ./...`, PASS, exit 0), `compare` (two mock
  models), TUI launch/exit in a PTY (exit 0)

GitHub Actions verification: **not yet performed** in this report. The workflow
must run after the branch is pushed; local success is not the same as CI
success.

## 8. Remaining vulnerabilities or limitations

- `govulncheck` reports zero vulnerabilities with the current toolchain and
  modules.
- Building requires Go 1.27.4 or a toolchain that can download it.
- Docker isolation and authenticated NVIDIA generation remain externally
  unverified, as documented elsewhere.

## 9. Files modified

`go.mod`, `go.sum`, `internal/orchestra/runner.go`,
`internal/provider/openai/client.go`, `internal/tools/executor.go`,
`internal/tui/model.go`, `internal/tui/tui_test.go`,
`internal/verify/verify_test.go`, `docs/ci-failure-analysis.md`,
`docs/ci-fix-report.md`.

## 10. Git commits and branch status

- `8f7e3bb` build: require Go 1.27.4 and patch vulnerable dependencies
- `fb7da39` cleanup: remove dead code reported by staticcheck
- `a9348d8` test: normalize inherited Go toolchain environment in verify tests
- Final documentation commit: this report and the failure analysis

Branch: `fix/ci-security-static-analysis`, created from
`feature/nimcode-readme-showcase`. This report was written before the push;
the branch is pushed to `origin` after the documentation commit, under the
explicit authorization given for this branch. No merge or pull request was
created.
