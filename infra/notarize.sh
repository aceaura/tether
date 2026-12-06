#!/usr/bin/env bash
# macOS code signing + notarization for tether release artifacts.
#
# Two modes:
#
#   1) release binaries (v1 task 16 - behaviour unchanged):
#        APPLE_TEAM_ID=XXXX \
#        APPLE_API_KEY=/path/AuthKey_XXXX.p8 APPLE_API_KEY_ID=XXXX APPLE_API_ISSUER=xxxx \
#        bash infra/notarize.sh v0.1.0
#      or: APPLE_ID=you@example.com APPLE_APP_PASSWORD=xxxx bash infra/notarize.sh v0.1.0
#
#   2) Tether Desktop installer (multi-session-desktop requirement 7.2):
#        bash infra/notarize.sh --check                       # exit 0 = credentials usable
#        bash infra/notarize.sh --sign-app "<stage>/Tether Desktop.app"
#        bash infra/notarize.sh --dmg "<dist>/TetherDesktop-v0.1.0-macos-arm64.dmg"
#      infra/desktop/package-macos.sh drives both calls; when --check fails it
#      skips this script and ships *-unsigned.dmg instead.
#
# Requires: Xcode command line tools, a Developer ID Application certificate,
# and either App Store Connect API key credentials or an app-specific password.
set -euo pipefail
cd "$(dirname "$0")/.."

IDENTITY="${APPLE_SIGN_IDENTITY:-Developer ID Application}"
BINS=(tether-agent tether-control tether-control-daemon)

usage() {
  cat >&2 <<'EOF'
usage:
  notarize.sh <version>                      sign + notarize dist/*-darwin-* binaries
  notarize.sh --check                        exit 0 when signing + notary credentials are usable
  notarize.sh --sign-app <path/to/App.app>   codesign the app bundle and its bundled binaries
  notarize.sh --dmg <path/to/file.dmg>       codesign + notarize + staple a .dmg
EOF
}

die() { echo "ERROR: $*" >&2; exit 1; }

sign_file() {
  codesign --force --options runtime --timestamp --sign "$IDENTITY" "$1"
  codesign --verify --strict "$1"
}

notary_submit() {
  local target="$1"
  if [ -n "${APPLE_API_KEY:-}" ]; then
    : "${APPLE_API_KEY_ID:?set APPLE_API_KEY_ID}"
    : "${APPLE_API_ISSUER:?set APPLE_API_ISSUER}"
    xcrun notarytool submit "$target" \
      --key "$APPLE_API_KEY" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER" \
      --wait
  else
    : "${APPLE_ID:?set APPLE_ID (Apple ID email) or APPLE_API_KEY}"
    : "${APPLE_APP_PASSWORD:?set APPLE_APP_PASSWORD (app-specific password)}"
    : "${APPLE_TEAM_ID:?set APPLE_TEAM_ID}"
    xcrun notarytool submit "$target" \
      --apple-id "$APPLE_ID" --team-id "$APPLE_TEAM_ID" --password "$APPLE_APP_PASSWORD" \
      --wait
  fi
}

# --check: single source of truth for "can we sign and notarize here?".
# Never exits non-zero for a plain "no credentials" answer - callers decide.
check() {
  command -v codesign >/dev/null 2>&1 || { echo "codesign not available" >&2; return 1; }
  command -v xcrun >/dev/null 2>&1 || { echo "xcrun not available" >&2; return 1; }
  local ids
  ids="$(security find-identity -v -p codesigning 2>/dev/null || true)"
  case "$ids" in
    *"$IDENTITY"*) ;;
    *) echo "no codesigning identity matching '$IDENTITY' in the keychain" >&2; return 1 ;;
  esac
  if [ -n "${APPLE_API_KEY:-}" ]; then
    [ -f "$APPLE_API_KEY" ] || { echo "APPLE_API_KEY is not a readable file: $APPLE_API_KEY" >&2; return 1; }
    if [ -z "${APPLE_API_KEY_ID:-}" ] || [ -z "${APPLE_API_ISSUER:-}" ]; then
      echo "APPLE_API_KEY_ID / APPLE_API_ISSUER missing" >&2
      return 1
    fi
  else
    if [ -z "${APPLE_ID:-}" ] || [ -z "${APPLE_APP_PASSWORD:-}" ] || [ -z "${APPLE_TEAM_ID:-}" ]; then
      echo "APPLE_ID / APPLE_APP_PASSWORD / APPLE_TEAM_ID missing" >&2
      return 1
    fi
  fi
  return 0
}

# --sign-app: sign the bundled binaries first, then the bundle itself (a
# signature created before the payload is complete would be invalidated).
sign_app() {
  local app="$1"
  [ -d "$app" ] || die "not an app bundle: $app"
  local bindir="$app/Contents/Resources/bin"
  if [ -d "$bindir" ]; then
    local b
    for b in "${BINS[@]}"; do
      [ -f "$bindir/$b" ] || die "missing $bindir/$b (pack script must stage binaries first)"
      sign_file "$bindir/$b"
    done
  fi
  codesign --force --options runtime --timestamp --sign "$IDENTITY" "$app"
  codesign --verify --strict --deep "$app"
  echo "[ok] signed: $app"
}

# --dmg: a .dmg can be submitted to notarytool directly and takes a stapled
# ticket, so users can double-click it without an online Gatekeeper lookup.
sign_dmg() {
  local dmg="$1"
  [ -f "$dmg" ] || die "not a file: $dmg"
  codesign --force --timestamp --sign "$IDENTITY" "$dmg"
  codesign --verify --strict "$dmg"
  notary_submit "$dmg"
  xcrun stapler staple "$dmg"
  xcrun stapler validate "$dmg"
  echo "[ok] notarized: $dmg"
}

legacy_binaries() {
  local VERSION="$1"
  local DIST=dist
  : "${APPLE_TEAM_ID:?set APPLE_TEAM_ID}"
  local arch bin f
  for arch in amd64 arm64; do
    for bin in "${BINS[@]}"; do
      f="$DIST/${bin}-darwin-${arch}"
      [ -f "$f" ] || { echo "missing $f - run infra/build.sh first" >&2; exit 1; }
      sign_file "$f"
    done
  done

  # notarytool needs a zip; submit all darwin artifacts in one submission.
  local ZIP="$DIST/tether-darwin-${VERSION}.zip"
  rm -f "$ZIP"
  (cd "$DIST" && zip -q "tether-darwin-${VERSION}.zip" ./*-darwin-*)

  notary_submit "$ZIP"

  # Stapling does not apply to bare Mach-O binaries; the notarization ticket is
  # looked up online by Gatekeeper. Distribute via curl (no quarantine xattr):
  #   curl -fsSL <url>/tether-agent-darwin-arm64 -o tether-agent
  echo "[ok] notarized: $ZIP"
}

case "${1:-}" in
  --check)
    check
    ;;
  --sign-app)
    [ "$#" -ge 2 ] || { usage; exit 2; }
    sign_app "$2"
    ;;
  --dmg)
    [ "$#" -ge 2 ] || { usage; exit 2; }
    sign_dmg "$2"
    ;;
  -h|--help)
    usage
    exit 0
    ;;
  "")
    usage
    exit 2
    ;;
  *)
    legacy_binaries "$1"
    ;;
esac
