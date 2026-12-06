#!/usr/bin/env bash
# Build Tether Desktop installers for ONE host platform (multi-session-desktop
# task 6.1 / requirements 7.5, 7.6).
#
#   bash infra/build-desktop.sh <version> [windows|macos|linux] [--dart-define=KEY=VALUE ...]
#
# Pipeline:
#   1. go build tether-agent / tether-control / tether-control-daemon
#   2. stage them in client/assets/bin/<os>/ (chmod +x on macOS / Linux)
#   3. flutter build <os> --release
#   4. platform packaging (Inno Setup / hdiutil / AppImage + .deb)
#   5. SHA256SUMS + MANIFEST.tsv, then self-verify with `sha256sum -c`
#
# No relay is baked in by default. Pass --dart-define=TETHER_RELAY=<wss url>
# (or export TETHER_RELAY) to embed one; never commit a production relay token.
#
# Flutter desktop builds are host-bound, so the platform must match the host.
# The release workflow runs one platform per runner (matrix).
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

die() { echo "ERROR: $*" >&2; exit 1; }

usage() {
  cat >&2 <<'EOF'
usage: build-desktop.sh <version> [windows|macos|linux] [--dart-define=KEY=VALUE ...]

  <version>              e.g. v0.1.0 - used for artifact names and -ldflags
  <platform>             defaults to the host platform
  --dart-define=K=V      forwarded to `flutter build` (repeatable)
                         TETHER_RELAY=<url> is also picked up from the env

env:
  FLUTTER        flutter binary (default: flutter)
  ISCC           Inno Setup compiler (default: search PATH / Program Files)
  APPIMAGETOOL   appimagetool path (default: search PATH)
  TETHER_RELAY   embedded default relay; unset by default on purpose
EOF
}

# ----------------------------------------------------------------- helpers --
host_platform() {
  case "$(uname -s)" in
    Darwin) echo macos ;;
    Linux) echo linux ;;
    MINGW*|MSYS*|CYGWIN*) echo windows ;;
    *) die "unsupported host: $(uname -s)" ;;
  esac
}

host_goarch() {
  case "$(uname -m)" in
    x86_64|amd64) echo amd64 ;;
    aarch64|arm64) echo arm64 ;;
    *) die "unsupported host arch: $(uname -m)" ;;
  esac
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | cut -d' ' -f1
  else
    openssl dgst -sha256 "$1" | awk '{print $NF}'
  fi
}

file_size() {
  local n
  n="$(wc -c < "$1")"
  printf '%s' "${n// /}"
}

win_path() {
  if command -v cygpath >/dev/null 2>&1; then
    cygpath -w "$1"
  else
    printf '%s' "$1"
  fi
}

find_iscc() {
  if [ -n "${ISCC:-}" ]; then
    printf '%s' "$ISCC"
    return 0
  fi
  if command -v ISCC.exe >/dev/null 2>&1; then
    command -v ISCC.exe
    return 0
  fi
  local c
  for c in "/c/Program Files (x86)/Inno Setup 6/ISCC.exe" "/c/Program Files/Inno Setup 6/ISCC.exe"; do
    if [ -f "$c" ]; then
      printf '%s' "$c"
      return 0
    fi
  done
  return 1
}

# ------------------------------------------------------------------- args ---
VERSION=""
PLATFORM=""
DART_DEFINES=()
while [ "$#" -gt 0 ]; do
  case "$1" in
    --dart-define=*)
      DART_DEFINES+=("${1#--dart-define=}")
      ;;
    --dart-define)
      shift
      [ "$#" -gt 0 ] || die "--dart-define needs a value"
      DART_DEFINES+=("$1")
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*)
      die "unknown flag: $1"
      ;;
    *)
      if [ -z "$VERSION" ]; then
        VERSION="$1"
      elif [ -z "$PLATFORM" ]; then
        PLATFORM="$1"
      else
        usage
        exit 2
      fi
      ;;
  esac
  shift
done
[ -n "$VERSION" ] || { usage; exit 2; }

HOST_PLATFORM="$(host_platform)"
[ -n "$PLATFORM" ] || PLATFORM="$HOST_PLATFORM"
case "$PLATFORM" in
  windows|macos|linux) ;;
  *) die "unknown platform '$PLATFORM' (want windows|macos|linux)" ;;
esac
[ "$PLATFORM" = "$HOST_PLATFORM" ] || die "flutter desktop builds are host-bound: cannot build '$PLATFORM' on a '$HOST_PLATFORM' host (use the release workflow matrix)"

case "$PLATFORM" in
  windows)
    GOOS=windows
    GOARCH=amd64
    ASSET_DIR=windows
    ARCH_LABEL=x64
    ;;
  macos)
    GOOS=darwin
    GOARCH="$(host_goarch)"
    ASSET_DIR=macos
    if [ "$GOARCH" = arm64 ]; then ARCH_LABEL=arm64; else ARCH_LABEL=x64; fi
    ;;
  linux)
    GOOS=linux
    GOARCH="$(host_goarch)"
    ASSET_DIR=linux
    if [ "$GOARCH" = arm64 ]; then ARCH_LABEL=aarch64; else ARCH_LABEL=x86_64; fi
    ;;
esac

CLEAN_VERSION="${VERSION#v}"
BUILD_NAME_ARGS=()
if [[ "$CLEAN_VERSION" =~ ^[0-9]+(\.[0-9]+){0,2}$ ]]; then
  # CFBundleShortVersionString / Windows file version want plain dotted digits.
  BUILD_NAME_ARGS+=("--build-name=$CLEAN_VERSION")
fi

if [ -n "${TETHER_RELAY:-}" ]; then
  have_relay_define=0
  for d in ${DART_DEFINES[@]+"${DART_DEFINES[@]}"}; do
    case "$d" in
      TETHER_RELAY=*) have_relay_define=1 ;;
    esac
  done
  if [ "$have_relay_define" = 0 ]; then
    DART_DEFINES+=("TETHER_RELAY=${TETHER_RELAY}")
  fi
fi

LDFLAGS="-s -w -X github.com/aceaura/tether/internal/version.Version=${VERSION}"
FLUTTER_BIN="${FLUTTER:-flutter}"
OUT_DIR="$ROOT/dist/desktop"

command -v go >/dev/null 2>&1 || die "go not found on PATH"
command -v "$FLUTTER_BIN" >/dev/null 2>&1 || die "flutter not found on PATH (set FLUTTER=/path/to/flutter)"

# ------------------------------------------------------------- 1. go build --
# client/assets/bin/ is gitignored, and client/pubspec.yaml declares all three
# asset directories, so a fresh clone must materialize the empty ones or
# `flutter build` fails with "unable to find directory for asset".
ensure_asset_dirs() {
  mkdir -p client/assets/bin/windows client/assets/bin/macos client/assets/bin/linux
}

build_go_bins() {
  local ext=""
  if [ "$GOOS" = windows ]; then ext=".exe"; fi
  local outdir="client/assets/bin/$ASSET_DIR"
  mkdir -p "$outdir"
  local b
  for b in tether-agent tether-control tether-control-daemon; do
    echo "[go] $b ($GOOS/$GOARCH)"
    CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
      go build -trimpath -ldflags "$LDFLAGS" -o "$outdir/$b$ext" "./cmd/$b"
  done
  if [ "$GOOS" != windows ]; then
    # flutter copies assets verbatim; without the exec bit the app refuses them.
    chmod 0755 "$outdir/tether-agent" "$outdir/tether-control" "$outdir/tether-control-daemon"
  fi
}

# ---------------------------------------------------------- 2. flutter build --
flutter_build() {
  local args=(build "$PLATFORM" --release)
  local d
  for d in ${BUILD_NAME_ARGS[@]+"${BUILD_NAME_ARGS[@]}"}; do
    args+=("$d")
  done
  for d in ${DART_DEFINES[@]+"${DART_DEFINES[@]}"}; do
    if [ -n "$d" ]; then args+=("--dart-define=$d"); fi
  done
  echo "[flutter] $FLUTTER_BIN ${args[*]}"
  (cd "$ROOT/client" && "$FLUTTER_BIN" "${args[@]}")
}

# ------------------------------------------------------------- 3. packaging --
package_windows() {
  local rel=""
  local d
  for d in client/build/windows/*/runner/Release; do
    if [ -d "$d" ] && [ -f "$d/tether-desktop-gui.exe" ]; then rel="$d"; break; fi
  done
  [ -n "$rel" ] || die "flutter windows release output not found - run 'flutter build windows --release' first"

  local iscc
  iscc="$(find_iscc)" || die "Inno Setup compiler (ISCC.exe) not found - install Inno Setup 6 or set ISCC=/path/to/ISCC.exe"

  local base="TetherDesktop-${VERSION}-windows-x64-setup"
  local icon="$ROOT/client/windows/runner/resources/app_icon.ico"
  [ -f "$icon" ] || die "missing $icon"

  # Git Bash rewrites /D... as paths unless argument conversion is disabled.
  MSYS2_ARG_CONV_EXCL='*' "$iscc" \
    "/DAppVersion=$CLEAN_VERSION" \
    "/DSourceDir=$(win_path "$ROOT/$rel")" \
    "/DBinDir=$(win_path "$ROOT/client/assets/bin/windows")" \
    "/DOutputDir=$(win_path "$OUT_DIR")" \
    "/DOutputBaseFilename=$base" \
    "/DIconFile=$(win_path "$icon")" \
    "$(win_path "$ROOT/infra/desktop/tether-desktop.iss")"

  [ -f "$OUT_DIR/$base.exe" ] || die "ISCC did not produce $OUT_DIR/$base.exe"
  echo "[ok] $OUT_DIR/$base.exe"
}

package_macos() {
  bash "$ROOT/infra/desktop/package-macos.sh" "$VERSION" --out-dir "$OUT_DIR"
}

package_linux() {
  bash "$ROOT/infra/desktop/package-linux.sh" "$VERSION" --out-dir "$OUT_DIR"
}

# ------------------------------------------------- 4. checksums + manifest ---
ARTIFACTS=()

collect_artifacts() {
  ARTIFACTS=()
  local f base
  for f in "$OUT_DIR"/TetherDesktop-"$VERSION"-"$PLATFORM"-*; do
    if [ ! -f "$f" ]; then continue; fi
    base="${f##*/}"
    case "$base" in
      *.exe|*.dmg|*.AppImage|*.deb) ARTIFACTS+=("$f") ;;
    esac
  done
  [ "${#ARTIFACTS[@]}" -gt 0 ] || die "no installer artifacts found in $OUT_DIR"
}

signing_note() {
  case "$PLATFORM" in
    macos)
      case "$1" in
        *-unsigned*) echo "unsigned (no Apple credentials)" ;;
        *) echo "codesigned+notarized" ;;
      esac
      ;;
    windows) echo "unsigned (no Authenticode)" ;;
    *) echo "n/a" ;;
  esac
}

write_manifest() {
  local sums_tmp="$OUT_DIR/.SHA256SUMS.tmp"
  local manifest="$OUT_DIR/MANIFEST.tsv"
  : > "$sums_tmp"
  printf 'file\tsha256\tbytes\tplatform\tsigning\n' > "$manifest"
  local f base sum size
  for f in "${ARTIFACTS[@]}"; do
    base="${f##*/}"
    sum="$(sha256_of "$f")"
    size="$(file_size "$f")"
    printf '%s  %s\n' "$sum" "$base" >> "$sums_tmp"
    printf '%s\t%s\t%s\t%s\t%s\n' "$base" "$sum" "$size" "$PLATFORM" "$(signing_note "$base")" >> "$manifest"
  done
  mv "$sums_tmp" "$OUT_DIR/SHA256SUMS"
  echo "[ok] $OUT_DIR/SHA256SUMS"
  echo "[ok] $manifest"
}

verify_checksums() {
  # Release validation hook: the same command users run after downloading.
  (
    cd "$OUT_DIR"
    if command -v sha256sum >/dev/null 2>&1; then
      sha256sum -c SHA256SUMS
    else
      shasum -a 256 -c SHA256SUMS
    fi
  )
}

# ------------------------------------------------------------------- main ---
mkdir -p "$OUT_DIR"
rm -f "$OUT_DIR"/TetherDesktop-"$VERSION"-"$PLATFORM"-*
rm -f "$OUT_DIR/SHA256SUMS" "$OUT_DIR/MANIFEST.tsv"

echo "== Tether Desktop $VERSION - $PLATFORM ($GOOS/$GOARCH, label $ARCH_LABEL) =="
if [ "${#DART_DEFINES[@]}" -eq 0 ]; then
  echo "[info] no --dart-define given: no relay is embedded in this build"
else
  for d in ${DART_DEFINES[@]+"${DART_DEFINES[@]}"}; do
    case "$d" in
      TETHER_RELAY=*) echo "[info] embedding relay via --dart-define" ;;
      *) echo "[info] dart-define: ${d%%=*}" ;;
    esac
  done
fi

ensure_asset_dirs
build_go_bins
flutter_build

case "$PLATFORM" in
  windows) package_windows ;;
  macos) package_macos ;;
  linux) package_linux ;;
esac

collect_artifacts
write_manifest
verify_checksums

echo "== done =="
for f in "${ARTIFACTS[@]}"; do
  echo "artifact: $f"
done
