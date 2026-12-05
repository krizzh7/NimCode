# Roadmap

This is a direction list, not a commitment or a schedule. Items are completed
when they are implemented and verified, not when they are planned.

## Release readiness

- Align the Go module path with the repository (or add a vanity path) so
  `go install` works. The repository is `github.com/krizzh7/NimCode`; the
  module is currently `github.com/nimcode/nimcode`.
- Publish the first tagged release and verify the installer URL.

## Verification

- Run the Docker isolation suite on a host with a container runtime.
- Run the NVIDIA NIM integration suite with an authenticated key.
- Exercise the live-model benchmark suite and record results separately from
  the deterministic suite.
- Profile rendering on very long conversations rather than typical content.

## Intelligence

- Expand review rules and measure precision/recall against labeled fixtures.
- Improve automatic context compaction summaries (currently bounded trimming).
- Extend memory retrieval with project-specific ranking while keeping the
  trust gate.
- Improve model comparison persistence and reporting.

## Platform

- Continue provider compatibility work (tool calling, structured output).
- Extend documentation and integration coverage as features land.
