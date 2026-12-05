#!/usr/bin/env sh
# Build the NimCode binary.
set -eu
cd "$(dirname "$0")/.."
go build -trimpath -o nimcode ./cmd/nimcode
echo "built ./nimcode"
