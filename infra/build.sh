#!/usr/bin/env bash
# Build release artifacts: targets x 3 binaries + relay Lambda + SHA256SUMS.
#   bash infra/build.sh v0.1.0            # all platforms
#   bash infra/build.sh v0.1.0 windows    # windows targets only
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${1:-dev}"
PLATFORM="${2:-all}"
case "$PLATFORM" in
  all|windows|darwin|linux) ;;
  *) echo "unknown platform: $PLATFORM (want all|windows|darwin|linux)" >&2; exit 2 ;;
esac
LDFLAGS="-s -w -X github.com/aceaura/tether/internal/version.Version=${VERSION}"
DIST=dist
mkdir -p "$DIST"

build_matrix() {
  local targets=(
    windows/amd64 windows/arm64
    darwin/amd64 darwin/arm64
    linux/amd64 linux/arm64
  )
  if [ "$PLATFORM" != all ]; then
    local filtered=()
    for t in "${targets[@]}"; do
      case "$t" in "$PLATFORM"/*) filtered+=("$t") ;; esac
    done
    targets=("${filtered[@]}")
  fi
  local bins=(tether-agent tether-control-daemon tether-control)
  for t in "${targets[@]}"; do
    local os="${t%/*}" arch="${t#*/}"
    for b in "${bins[@]}"; do
      local out="$DIST/${b}-${os}-${arch}"
      [ "$os" = windows ] && out="${out}.exe"
      echo "building $out"
      CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
        go build -trimpath -ldflags "$LDFLAGS" -o "$out" "./cmd/${b}"
    done
  done
}

build_lambda() {
  echo "building relay lambda (linux/arm64, provided.al2023)"
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
    go build -trimpath -ldflags "$LDFLAGS" -o "$DIST/bootstrap" ./relay-lambda/handler
  (cd "$DIST" && {
    if command -v zip >/dev/null 2>&1; then
      zip -q relay-lambda.zip bootstrap
    else
      # Git Bash on Windows has no zip; Compress-Archive produces a standard zip.
      powershell -NoProfile -Command "Compress-Archive -Path bootstrap -DestinationPath relay-lambda.zip -Force"
    fi
    rm bootstrap
  })
}

checksums() {
  # Explicit list: a bare ./* would hash the half-written SHA256SUMS and stray local builds.
  (cd "$DIST" && {
    shopt -s nullglob
    local files=(relay-lambda.zip)
    for b in tether-agent tether-control-daemon tether-control; do
      if [ "$PLATFORM" = all ]; then
        files+=("${b}"-*)
      else
        files+=("${b}-${PLATFORM}"-*)
      fi
    done
    sha256sum "${files[@]}" > SHA256SUMS.tmp && mv SHA256SUMS.tmp SHA256SUMS
  })
  echo "[ok] $DIST/SHA256SUMS"
}

build_matrix
build_lambda
checksums