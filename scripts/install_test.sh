#!/usr/bin/env sh
# Exercises install.sh/uninstall.sh against a local release fixture.
set -eu
cd "$(dirname "$0")/.."

ROOT=$(mktemp -d)
trap 'rm -rf "$ROOT"' EXIT INT TERM
REL="$ROOT/release"
BIN="$ROOT/bin"
mkdir -p "$REL" "$BIN"

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)
case "$OS" in linux|darwin) ;; *) echo "SKIP: unsupported test OS $OS"; exit 0 ;; esac
case "$ARCH" in x86_64|amd64) ARCH=amd64 ;; aarch64|arm64) ARCH=arm64 ;; *) echo "SKIP: unsupported arch"; exit 0 ;; esac

VERSION=9.9.9
ARCHIVE="nimcode_${VERSION}_${OS}_${ARCH}.tar.gz"
printf '#!/bin/sh\necho fixture-nimcode\n' > "$ROOT/nimcode"
chmod +x "$ROOT/nimcode"
( cd "$ROOT" && tar -czf "$REL/$ARCHIVE" nimcode )
if command -v sha256sum >/dev/null 2>&1; then
  ( cd "$REL" && sha256sum "$ARCHIVE" > checksums.txt )
else
  ( cd "$REL" && shasum -a 256 "$ARCHIVE" > checksums.txt )
fi

fail() { echo "FAIL: $*" >&2; exit 1; }

# 1. Successful install.
NIMCODE_VERSION=$VERSION NIMCODE_BASE_URL="file://$REL" NIMCODE_INSTALL_DIR="$BIN" \
  sh scripts/install.sh --force >/dev/null || fail "install failed"
[ -x "$BIN/nimcode" ] || fail "binary not installed"
"$BIN/nimcode" | grep -q fixture-nimcode || fail "wrong binary installed"

# 2. Existing install without --force must not be overwritten non-interactively.
printf '#!/bin/sh\necho original\n' > "$BIN/nimcode"; chmod +x "$BIN/nimcode"
if NIMCODE_VERSION=$VERSION NIMCODE_BASE_URL="file://$REL" NIMCODE_INSTALL_DIR="$BIN" \
  sh scripts/install.sh </dev/null >/dev/null 2>&1; then
  fail "installer overwrote an existing binary without --force"
fi
"$BIN/nimcode" | grep -q original || fail "existing binary was modified"

# 3. Checksum mismatch is fatal and installs nothing.
cp "$REL/checksums.txt" "$ROOT/checksums.good"
echo "0000000000000000000000000000000000000000000000000000000000000000  $ARCHIVE" > "$REL/checksums.txt"
if NIMCODE_VERSION=$VERSION NIMCODE_BASE_URL="file://$REL" NIMCODE_INSTALL_DIR="$ROOT/empty" \
  sh scripts/install.sh --force >/dev/null 2>&1; then
  fail "installer accepted a bad checksum"
fi
[ ! -e "$ROOT/empty/nimcode" ] || fail "binary installed despite checksum mismatch"
cp "$ROOT/checksums.good" "$REL/checksums.txt"

# 4. Uninstall removes only the binary.
mkdir -p "$ROOT/data"; echo keep > "$ROOT/data/config.yaml"
NIMCODE_INSTALL_DIR="$BIN" sh scripts/uninstall.sh >/dev/null
[ ! -e "$BIN/nimcode" ] || fail "binary not removed"
[ -f "$ROOT/data/config.yaml" ] || fail "user data was removed"

# 5. Uninstall is idempotent.
NIMCODE_INSTALL_DIR="$BIN" sh scripts/uninstall.sh >/dev/null || fail "uninstall not idempotent"

echo "installer tests passed"
