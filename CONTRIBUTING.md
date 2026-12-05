# Contributing

Thanks for helping NimCode.

## Before you start

- Open an issue for substantial changes so the design can be discussed.
- Keep the change focused; do not mix refactors with behavior changes.

## Workflow

1. Fork and branch from `master`.
2. Make the change with tests.
3. Run:

   ```sh
   gofmt -w .
   go vet ./...
   go test ./...
   go test -race ./...
   go build -trimpath -o nimcode ./cmd/nimcode
   ```

4. Describe the behavior change and the tests you ran in the commit message.

## Rules

- No credentials, generated binaries, or session databases in commits.
- No placeholder implementations or TODOs presented as finished work.
- Do not weaken tests to make a build pass.
- Security-sensitive changes (permissions, workspace containment, shell
  execution, credential handling) need regression tests.
- Never describe Docker/network isolation as verified unless it was executed
  against real infrastructure.
- The model is untrusted: never let model output bypass validation or
  approval.

## Commit style

Short imperative subject, then a body explaining what changed and why.
Logical, reviewable commits are preferred over one large commit.
