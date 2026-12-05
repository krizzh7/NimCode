#!/usr/bin/env sh
# Remove the NimCode binary. Configuration, session databases, memories, and
# project data are never deleted.
set -eu
INSTALL_DIR="${NIMCODE_INSTALL_DIR:-$HOME/.local/bin}"
while [ $# -gt 0 ]; do
  case "$1" in
    --dir) INSTALL_DIR="$2"; shift 2 ;;
    --help|-h) echo "usage: uninstall.sh [--dir DIR]"; exit 0 ;;
    *) echo "error: unknown option $1" >&2; exit 2 ;;
  esac
done
TARGET="$INSTALL_DIR/nimcode"
if [ ! -e "$TARGET" ]; then
  echo "NimCode is not installed at $TARGET"
  exit 0
fi
rm -f "$TARGET"
echo "removed $TARGET"
echo "kept configuration, sessions, memories, and project data"
