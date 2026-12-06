#!/usr/bin/env bash
# Package the Flutter macOS release build into a .dmg (multi-session-desktop R7.2).
#
#   bash infra/desktop/package-macos.sh <version> [--app <path/to/Runner.app>] [--out-dir dist/desktop]
#
# Layout inside the image:
#   Tether Desktop.app/Contents/MacOS/tether-desktop-gui
#   Tether Desktop.app/Contents/Resources/flutter_assets/...   (bundled assets)
#   Tether Desktop.app/Contents/Resources/bin/tether-agent
#   Tether Desktop.app/Contents/Resources/bin/tether-control
#   Tether Desktop.app/Contents/Resources/bin/tether-control-daemon   (0755)
#   Applications -> /Applications                                 (drag & drop target)
#
# Signing / notarization goes through infra/notarize.sh. Without usable
# credentials the artifact is named *-unsigned.dmg and a sidecar NOTE explains
# the Gatekeeper consequence (requirement 7.2: an unsigned package must say so
# in both the artifact name and the notes).
#
# Env:
#   TETHER_REQUIRE_SIGN=1   fail instead of shipping an unsigned .dmg
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

die() { echo "ERROR: $*" >&2; exit 1; }

usage() {
  cat >&2 <<'EOF'
usage: package-macos.sh <version> [--app <path/to/App.app>] [--out-dir <dir>]
EOF
}

VERSION=""
APP=""
OUT_DIR="dist/desktop"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --app) shift; APP="${1:?--app needs a value}" ;;
    --app=*) APP="${1#--app=}" ;;
    --out-dir) shift; OUT_DIR="${1:?--out-dir needs a value}" ;;
    --out-dir=*) OUT_DIR="${1#--out-dir=}" ;;
    -h|--help) usage; exit 0 ;;
    -*) die "unknown flag: $1" ;;
    *)
      if [ -z "$VERSION" ]; then VERSION="$1"; else usage; exit 2; fi
      ;;
  esac
  shift
done
[ -n "$VERSION" ] || { usage; exit 2; }

if [ -z "$APP" ]; then
  for d in client/build/macos/Build/Products/Release/*.app; do
    if [ -d "$d" ]; then APP="$d"; break; fi
  done
fi
[ -n "$APP" ] && [ -d "$APP" ] || die "flutter macOS release build not found - run 'flutter build macos --release' first"

case "$(uname -m)" in
  arm64) ARCH_LABEL=arm64 ;;
  x86_64) ARCH_LABEL=x64 ;;
  *) die "unsupported macOS arch: $(uname -m)" ;;
esac

BIN_SRC="client/assets/bin/macos"
for b in tether-agent tether-control tether-control-daemon; do
  [ -f "$BIN_SRC/$b" ] || die "missing $BIN_SRC/$b - infra/build-desktop.sh must stage the go binaries first"
done

mkdir -p "$OUT_DIR"
STAGE="$OUT_DIR/.stage-macos"
rm -rf "$STAGE"
mkdir -p "$STAGE"
STAGE_APP="$STAGE/Tether Desktop.app"
ditto "$APP" "$STAGE_APP"

mkdir -p "$STAGE_APP/Contents/Resources/bin"
for b in tether-agent tether-control tether-control-daemon; do
  cp "$BIN_SRC/$b" "$STAGE_APP/Contents/Resources/bin/$b"
  chmod 0755 "$STAGE_APP/Contents/Resources/bin/$b"
done
ln -s /Applications "$STAGE/Applications"

# Sign the staged bundle before the image is created: anything added afterwards
# would break the sealed signature.
SIGN_MODE=unsigned
CHECK_OUT=""
if CHECK_OUT="$(bash "$ROOT/infra/notarize.sh" --check 2>&1)"; then
  SIGN_MODE=signed
else
  echo "[warn] macOS signing/notarization unavailable: $CHECK_OUT"
  if [ "${TETHER_REQUIRE_SIGN:-0}" = "1" ]; then
    die "TETHER_REQUIRE_SIGN=1 but no usable signing credentials"
  fi
fi

if [ "$SIGN_MODE" = signed ]; then
  bash "$ROOT/infra/notarize.sh" --sign-app "$STAGE_APP"
fi

DMG_NAME="TetherDesktop-${VERSION}-macos-${ARCH_LABEL}.dmg"
DMG_TMP="$OUT_DIR/.tmp-$DMG_NAME"
rm -f "$DMG_TMP"
hdiutil create -volname "Tether Desktop" -srcfolder "$STAGE" -ov -format UDZO "$DMG_TMP"

if [ "$SIGN_MODE" = signed ]; then
  mv "$DMG_TMP" "$OUT_DIR/$DMG_NAME"
  bash "$ROOT/infra/notarize.sh" --dmg "$OUT_DIR/$DMG_NAME"
  FINAL="$OUT_DIR/$DMG_NAME"
  echo "[ok] signed + notarized: $FINAL"
else
  UNSIGNED_NAME="TetherDesktop-${VERSION}-macos-${ARCH_LABEL}-unsigned.dmg"
  mv "$DMG_TMP" "$OUT_DIR/$UNSIGNED_NAME"
  FINAL="$OUT_DIR/$UNSIGNED_NAME"
  NOTE="$OUT_DIR/${UNSIGNED_NAME%.dmg}.NOTE.txt"
  {
    echo "Tether Desktop ${VERSION} - macOS ${ARCH_LABEL} (UNSIGNED build)"
    echo
    echo "This image was produced without a Developer ID signature or a"
    echo "notarization ticket (no usable Apple credentials on the build host)."
    echo "Gatekeeper will refuse to open it on first launch. Either:"
    echo
    echo "  1. Control-click Tether Desktop.app -> Open, then confirm; or"
    echo "  2. strip the quarantine attribute after copying the app out:"
    echo "       xattr -dr com.apple.quarantine \"/Applications/Tether Desktop.app\""
    echo
    echo "Rebuild with APPLE_SIGN_IDENTITY / APPLE_TEAM_ID and either"
    echo "APPLE_API_KEY+APPLE_API_KEY_ID+APPLE_API_ISSUER or"
    echo "APPLE_ID+APPLE_APP_PASSWORD to get a signed, notarized image."
  } > "$NOTE"
  echo "[warn] unsigned artifact: $FINAL"
  echo "[warn] note: $NOTE"
fi

rm -rf "$STAGE"
echo "artifact: $FINAL"
