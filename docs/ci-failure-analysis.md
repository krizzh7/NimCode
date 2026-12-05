# CI failure analysis

Date: 2026-12-06 · Branch: `fix/ci-security-static-analysis`
Base: `feature/nimcode-readme-showcase` at `549606e`

GitHub CLI is not available in this environment, so the GitHub Actions logs
could not be downloaded. Both jobs were reproduced locally with the same tool
versions pinned in `.github/workflows/ci.yml`: `govulncheck@v1.10.0` and
`staticcheck@v0.8.2`.

## govulncheck

Exit code: **3** (vulnerabilities found). `go vet` and the compiler were clean;
these were genuine vulnerability findings.

Twelve vulnerabilities were reachable from NimCode code:

| # | ID | Module / package | Found in | Fixed in |
|---|---|---|---|---|
| 1 | GO-2026-6859 | net/http | go1.27.1 | go1.27.4 |
| 2 | GO-2026-6809 | crypto/x509 | go1.27.1 | go1.27.3 |
| 3 | GO-2026-6617 | x/net + net/http/http2 | x/net v0.38.0, go1.27.1 | x/net v0.60.0, go1.27.2 |
| 4 | GO-2026-6613 | net/http | go1.27.1 | go1.27.2 |
| 5 | GO-2026-6611 | x/net + net/http/http2 | x/net v0.38.0, go1.27.1 | x/net v0.60.0, go1.27.2 |
| 6 | GO-2026-6610 | x/net + net/http/http2 | x/net v0.38.0, go1.27.1 | x/net v0.60.0, go1.27.2 |
| 7 | GO-2026-6608 | net/textproto | go1.27.1 | go1.27.2 |
| 8 | GO-2026-6607 | crypto/tls | go1.27.1 | go1.27.2 |
| 9 | GO-2026-6605 | net/http | go1.27.1 | go1.27.2 |
| 10 | GO-2026-6603 | x/net + net/http/http2 | x/net v0.38.0, go1.27.1 | x/net v0.60.0, go1.27.2 |
| 11 | GO-2026-5970 | x/text | v0.30.0 | v0.39.0 |
| 12 | GO-2026-5320 | goldmark | v1.7.13 | v1.7.17 |

Reachability was real: govulncheck printed example traces through
`openai.Client.post → http.Client.Do → http2`, `tui.renderMarkdown →
glamour.TermRenderer.Render → html.Renderer`, `cli.Execute → fmt.Fprintln →
norm.Form.Properties`, and config loading.

After the first round of upgrades, two more x/net vulnerabilities remained in
imported packages (GO-2026-6866, GO-2026-6860, found in v0.60.0, fixed in
v0.62.0). They were not called, but were upgraded anyway rather than ignored.

### Toolchain

- `go.mod` declared `go 1.26.0`; the local toolchain was go1.27.1; CI
  `setup-go` uses `go-version-file: go.mod`.
- Authoritative release data (`https://go.dev/dl/?mode=json`) listed the
  supported lines as **go1.27.4** and **go1.26.11**.
- The vulnerable standard library was go1.27.1; go1.27.4 includes every fix
  above.

## staticcheck

Exit code: **1**. All diagnostics came from **staticcheck**, not `go vet` and
not the compiler (`go vet ./...` was clean). They are U1000 (unused) and
SA4006 (assigned value never used):

```
internal/orchestra/runner.go:141:6: func appendUnique is unused (U1000)
internal/provider/openai/client.go:456:2: field sent is unused (U1000)
internal/tools/executor.go:374:6: func exitCode is unused (U1000)
internal/tools/executor.go:385:6: func boolProp is unused (U1000)
internal/tools/executor.go:402:6: func itoa is unused (U1000)
internal/tui/model.go:96:27: field err is unused (U1000)
internal/tui/tui_test.go:257:2: this value of m is never used (SA4006)
```

Determination for each:

- `appendUnique` (orchestra): leftover from an earlier runner version; the
  multi-model runner no longer calls it. Other packages have their own helpers.
  Removed.
- `sent` (httpStream): a request-accounting field that was never written or
  read. Streaming state is tracked by the channel and context. Removed.
- `exitCode` (tools): helper superseded by direct `&code`. Removed.
- `boolProp` (tools): schema helper with no boolean tool parameters. Removed.
- `itoa` (tools): unused; `strconv` was imported only for it, so the import was
  removed too. `tui/markdown.go` has its own `itoa`, which is used.
- `err` in `agentDoneMsg`: never read because run errors are already delivered
  as `agent.EventError`/`EventDone` stream events. Removed the field rather
  than leaving dead state.
- SA4006 in the TUI test: the updated model value was discarded. The test now
  asserts that the approval overlay was dismissed, which uses the value and
  adds coverage instead of deleting it.
