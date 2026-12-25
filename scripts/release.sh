#!/usr/bin/env bash
# Build multi-platform Athanor release binaries (with embedded web_dist) and SHA256SUMS.
#
# Usage:
#   ./scripts/release.sh [version]
#
# Environment variables:
#   OUT_DIR   Output directory (default: dist)
#   BUILD_UI  Set to 1 to force rebuilding web/ into pkg/server/web_dist
#   SKIP_UI   Set to 1 to skip UI build check (uses existing pkg/server/web_dist)

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

VERSION="${1:-${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}}"
OUT_DIR="${OUT_DIR:-$ROOT_DIR/dist}"

TARGETS=(
  "linux/amd64"
  "linux/arm64"
  "darwin/arm64"
  "darwin/amd64"
  "windows/amd64"
)

if [[ "${SKIP_UI:-0}" != "1" ]]; then
  if [[ "${BUILD_UI:-0}" == "1" || ! -f "$ROOT_DIR/pkg/server/web_dist/index.html" ]]; then
    echo "==> Building embedded web UI into pkg/server/web_dist"
    (cd "$ROOT_DIR/web" && pnpm install --frozen-lockfile && pnpm build)
  fi
fi

mkdir -p "$OUT_DIR"
rm -f "$OUT_DIR/SHA256SUMS"

echo "==> Building athanor $VERSION -> $OUT_DIR"

ARTIFACTS=()
for target in "${TARGETS[@]}"; do
  GOOS="${target%/*}"
  GOARCH="${target#*/}"
  EXT=""
  if [[ "$GOOS" == "windows" ]]; then
    EXT=".exe"
  fi

  BIN_NAME="athanor-${VERSION}-${GOOS}-${GOARCH}${EXT}"
  BIN_PATH="$OUT_DIR/$BIN_NAME"

  echo "  -> $GOOS/$GOARCH ($BIN_NAME)"
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
    go build -trimpath -ldflags="-s -w" -o "$BIN_PATH" ./cmd/athanor

  ARTIFACTS+=("$BIN_NAME")
done

echo "==> Writing SHA256SUMS"
(
  cd "$OUT_DIR"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${ARTIFACTS[@]}" > SHA256SUMS
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "${ARTIFACTS[@]}" > SHA256SUMS
  else
    echo "error: neither sha256sum nor shasum found in PATH" >&2
    exit 1
  fi
)

echo "==> Done. Artifacts in $OUT_DIR:"
cat "$OUT_DIR/SHA256SUMS"
