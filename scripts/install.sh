#!/usr/bin/env sh
# Install NimCode from an official release artifact.
# Verifies SHA-256 before installing. Never executes the downloaded binary.
set -eu

REPO="krizzh7/NimCode"
VERSION="${NIMCODE_VERSION:-latest}"
INSTALL_DIR="${NIMCODE_INSTALL_DIR:-$HOME/.local/bin}"
BASE_URL="${NIMCODE_BASE_URL:-}"
FORCE=0

usage() {
  cat <<EOF
usage: install.sh [--version VERSION] [--dir DIR] [--force]

  --version VERSION  release version (default: latest)
  --dir DIR          install directory (default: ~/.local/bin)
  --force            overwrite an existing installation without asking

environment:
  NIMCODE_VERSION, NIMCODE_INSTALL_DIR, NIMCODE_BASE_URL
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version) VERSION="$2"; shift 2 ;;
    --dir) INSTALL_DIR="$2"; shift 2 ;;
    --force) FORCE=1; shift ;;
    --help|-h) usage; exit 0 ;;
    *) echo "error: unknown option $1" >&2; usage >&2; exit 2 ;;
  esac
done

die() { echo "error: $*" >&2; exit 1; }

need() { command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"; }
need curl
need tar
need uname

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$OS" in
  linux) OS=linux ;;
  darwin) OS=darwin ;;
  mingw*|msys*|cygwin*) die "Windows is not supported by this installer; download the .zip release manually" ;;
  *) die "unsupported operating system: $OS" ;;
esac

ARCH=$(uname -m)
case "$ARCH" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "unsupported architecture: $ARCH" ;;
esac

VERSION="${VERSION#v}"
if [ -z "$BASE_URL" ]; then
  if [ "$VERSION" = "latest" ]; then
    need sed
    VERSION=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" \
      | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"v\{0,1\}\([^"]*\)".*/\1/p' | head -n1)
    [ -n "$VERSION" ] || die "could not resolve the latest release; set --version"
  fi
  BASE_URL="https://github.com/$REPO/releases/download/v$VERSION"
else
  [ "$VERSION" != "latest" ] || die "NIMCODE_BASE_URL requires an explicit --version"
  BASE_URL="${BASE_URL%/}"
fi

ARCHIVE="nimcode_${VERSION}_${OS}_${ARCH}.tar.gz"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT INT TERM

echo "downloading NimCode $VERSION ($OS/$ARCH)"
curl -fsSL -o "$TMP/$ARCHIVE" "$BASE_URL/$ARCHIVE" || die "download failed: $BASE_URL/$ARCHIVE"
curl -fsSL -o "$TMP/checksums.txt" "$BASE_URL/checksums.txt" || die "checksum download failed"

line=$(grep " $ARCHIVE\$" "$TMP/checksums.txt" || true)
[ -n "$line" ] || die "no checksum published for $ARCHIVE"
expected=$(echo "$line" | awk '{print $1}')

if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$TMP/$ARCHIVE" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  actual=$(shasum -a 256 "$TMP/$ARCHIVE" | awk '{print $1}')
else
  die "no SHA-256 tool found (sha256sum or shasum)"
fi
[ "$expected" = "$actual" ] || die "checksum mismatch for $ARCHIVE (expected $expected, got $actual)"

( cd "$TMP" && tar -xzf "$ARCHIVE" nimcode ) || die "archive did not contain the nimcode binary"
[ -f "$TMP/nimcode" ] || die "extracted binary missing"
chmod +x "$TMP/nimcode"

TARGET="$INSTALL_DIR/nimcode"
if [ -e "$TARGET" ] && [ "$FORCE" -ne 1 ]; then
  if cmp -s "$TMP/nimcode" "$TARGET"; then
    echo "NimCode $VERSION is already installed at $TARGET"
    exit 0
  fi
  if [ -t 0 ]; then
    printf 'NimCode already exists at %s. Overwrite? [y/N] ' "$TARGET"
    read -r answer
    case "$answer" in y|Y|yes|YES) ;; *) die "installation cancelled" ;; esac
  else
    die "$TARGET already exists; rerun with --force to overwrite"
  fi
fi

mkdir -p "$INSTALL_DIR"
install -m 0755 "$TMP/nimcode" "$TARGET" 2>/dev/null || { cp "$TMP/nimcode" "$TARGET" && chmod 0755 "$TARGET"; }
echo "installed NimCode $VERSION to $TARGET"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) echo "note: add $INSTALL_DIR to PATH" ;;
esac
