# Developer guide

## Setup

```sh
git clone https://github.com/krizzh7/NimCode
cd NimCode
go mod tidy
go build -trimpath -o nimcode ./cmd/nimcode
```

Go 1.25+ is required by the module (the toolchain may select a newer version).

## Tests

```sh
go test ./...
go test -race ./...
go vet ./...
```

Optional real-infrastructure tests (Docker, NVIDIA key) are documented in
[docs/integration-testing.md](docs/integration-testing.md) and run with
`-tags integration`. They skip when the infrastructure is unavailable.

Rendering benchmarks:

```sh
go test ./internal/tui -run '^$' -bench . -benchtime=300ms
```

Installer tests (local release fixture, no network):

```sh
./scripts/install_test.sh
```

Documentation validation:

```sh
./scripts/check-docs.sh
```

## Layout

`cmd/nimcode` is the entry point; `internal/cli` builds the Cobra commands and
`internal/app` wires the runtime. The engines live in their own packages:
`agent`, `orchestra`, `verify`, `review`, `recovery`, `context`, `memory`,
`bench`, `sessions`, `tools`, `permissions`, `sandbox`, `workspace`, `gitx`,
`provider`, and `tui`. See [docs/architecture.md](docs/architecture.md).

## Conventions

- Keep dependencies pointing downward; the UI never decides policy.
- Never bypass `tools.Executor` validation or `permissions.Engine`.
- New tools declare a schema; validation is generic.
- Errors are wrapped with context, not swallowed.
- Tests assert behavior, including failure paths; do not weaken assertions.
- Do not commit credentials or generated binaries.
- Commits are small and descriptive.

## Integration boundaries

Host shell execution is not a sandbox. Docker mode is the isolated option and
must be described honestly. Never claim infrastructure was tested when it was
skipped.
