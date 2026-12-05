# Integration testing

Unit and race tests run everywhere with `go test ./...`. Tests that need real
external infrastructure are behind the `integration` build tag and **skip**
(never fake) when the infrastructure is missing.

```sh
go test -tags integration ./...
```

## Docker isolation

Requirements: Docker installed and a reachable daemon.

```sh
go test -tags integration ./internal/sandbox -run Docker -v
```

The test starts a real container and checks: unprivileged user, workspace-only
read-write mount, no Docker socket, read-only root filesystem, default network
isolation, and the memory limit where cgroups expose it. It uses
`NIMCODE_DOCKER_IMAGE` (default `debian:bookworm-slim`).

The argv-level guarantees (capability drop, no-new-privileges, resource limits,
`--network none`, no privileged mode) are asserted by unit tests that run
without Docker.

## NVIDIA NIM

Requirements: `NVIDIA_API_KEY` in the environment. Optional: `NVIDIA_MODEL`
(default `nvidia/nemotron-3.5-lightning-30b-a3b`).

```sh
NVIDIA_API_KEY=nvapi-... go test -tags integration ./internal/provider/openai -run NVIDIA -v
```

Covered: authenticated streaming, tool-call emission (skipped if the model
chooses not to call a tool), oversized-context error handling, and cancellation.
Keys are never printed. Rate-limit retry and model fallback cannot be forced
reliably against a live service; they are covered by unit tests with mock HTTP
servers.

## Recording results

A run that skipped is not evidence of infrastructure verification. When
reporting release readiness, state separately: passed locally, passed in CI,
passed against real infrastructure, or skipped because infrastructure was
unavailable.
