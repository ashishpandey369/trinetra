#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DIST_DIR="$ROOT_DIR/dist"
GO_BIN="${GO_BIN:-go}"

if ! command -v "$GO_BIN" >/dev/null 2>&1; then
  if [ -x "$HOME/.local/go/bin/go" ]; then
    GO_BIN="$HOME/.local/go/bin/go"
  else
    echo "Error: Go toolchain not found. Install Go 1.24+ or set GO_BIN." >&2
    exit 1
  fi
fi

rm -rf "$DIST_DIR"
mkdir -p "$DIST_DIR"

cd "$ROOT_DIR"

echo "Building MineHost for Linux (amd64)…"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$DIST_DIR/minehost-linux-amd64" ./cmd/minehost

echo "Building MineHost for Linux (arm64)…"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$DIST_DIR/minehost-linux-arm64" ./cmd/minehost

echo "Building MineHost for Windows (amd64)…"
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$DIST_DIR/minehost-windows-amd64.exe" ./cmd/minehost

echo "Building MineHost for Windows (arm64)…"
CGO_ENABLED=0 GOOS=windows GOARCH=arm64 "$GO_BIN" build -trimpath -ldflags="-s -w" -o "$DIST_DIR/minehost-windows-arm64.exe" ./cmd/minehost

echo ""
echo "Built artifacts in $DIST_DIR:"
ls -lh "$DIST_DIR"
