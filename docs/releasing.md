# Releasing NimCode

Maintainer runbook. Nothing here is executed automatically without
authorization, and the current release workflow **does not publish**.

## Preconditions

- All tests pass: `go test ./...`, `go test -race ./...`, `go vet ./...`.
- Cross builds pass for the six targets.
- The working tree is clean and the release branch is reviewed.
- You have authorization to push, tag, and publish.
- A `LICENSE` is present (Apache-2.0).

## Module path

`go.mod` declares `github.com/nimcode/nimcode`, but the repository is
`github.com/krizzh7/NimCode`. `go install ...@version` resolves through the
module path, so it will not find this repository until one of these is done:

1. Rename the module to `github.com/krizzh7/NimCode` and update every import
   (mechanical but broad), or
2. Serve a vanity module path (for example `nimcode.dev/nimcode`) with
   `go-import` metadata pointing at the repository.

This is an owner decision and was not changed during release engineering.
Release archives and source builds are unaffected.

## 1. Push the branch and open a PR

```sh
git push -u origin feature/nimcode-3.1-release-engineering
```

Then open a pull request against `master` at
https://github.com/krizzh7/NimCode/compare/master...feature/nimcode-3.1-release-engineering
(or `gh pr create --base master --head feature/nimcode-3.1-release-engineering`).

## 2. Merge

Review CI, then merge the PR (squash or merge commit). Do not force-push.

## 3. Tag

```sh
git checkout master
git pull --ff-only origin master
git tag -a v3.1.0 -m "NimCode 3.1.0"
git push origin v3.1.0
```

## 4. Build artifacts

Pushing the tag runs `.github/workflows/release.yml`, which runs GoReleaser with
publishing disabled and uploads `dist/*` as a workflow artifact. You can also
run it manually from the Actions tab.

Locally (GoReleaser v2.20.4 installed):

```sh
goreleaser release --clean
```

## 5. Publish the GitHub release

The workflow intentionally does not publish. After downloading the artifacts:

```sh
gh release create v3.1.0 dist/*.tar.gz dist/*.zip dist/checksums.txt \
  --repo krizzh7/NimCode --title "NimCode 3.1.0" --notes-from-tag
```

Or create the release in the GitHub UI and upload the archives plus
`checksums.txt`. Never upload a binary without its checksum.

## 6. Verify

- Download the published Linux archive on a clean machine.
- `sha256sum -c checksums.txt --ignore-missing`
- `nimcode version` shows `3.1.0`.
- The installer resolves the release and verifies the checksum.

## 7. Announce

Only after the release exists. Do not claim availability earlier.
