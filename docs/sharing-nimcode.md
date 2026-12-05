# Sharing NimCode

What to share, what never to share, and how to hand someone a working copy.

## Safe to share

- The source repository: https://github.com/krizzh7/NimCode
- Built binaries/archives from a release (with `checksums.txt`)
- Your own *redacted* configuration example (`nimcode config` never prints keys)
- Documentation links

## Never share

- API keys or `.env` files containing them
- Your session database (`~/.local/share/nimcode/nimcode.db`) and its WAL files
- Project memory (`memory.db`), recovery snapshots, exports, or logs
- Benchmark results that contain private prompts
- A `config.yaml` with any secret (NimCode rejects it anyway)

NimCode stores data under `~/.local/share/nimcode` (override with
`session.data_dir` or `NIMCODE_DATA_DIR`) and configuration under
`~/.config/nimcode/config.yaml`. Treat that whole tree as private.

If `session.encrypt` is enabled, keep the key file *out* of anything you share;
a database plus its key is not protected.

## Giving someone a binary

1. Build from a clean checkout: `go build -trimpath -ldflags "-s -w" -o nimcode ./cmd/nimcode`.
2. For multiple platforms, use the release workflow or GoReleaser.
3. Always ship `checksums.txt` generated from the actual artifacts.
4. Tell them to verify:

   ```sh
   sha256sum -c checksums.txt --ignore-missing
   ```

   (macOS: `shasum -a 256`).
5. Include `LICENSE` (Apache-2.0) with any redistribution.

## Giving someone the source

Point them at the repository and [first-install.md](first-install.md). They need
Go 1.25+ and should run `go test ./...` if they want to trust the build.

## Windows

Share the `.zip` artifact, not the Unix installer. The recipient extracts
`nimcode.exe` and adds the folder to `PATH`.
