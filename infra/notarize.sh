#!/usr/bin/env bash
# macOS code signing + notarization for tether release binaries (v1 task 16).
# Requires: Xcode command line tools, a Developer ID Application certificate,
# and either App Store Connect API key credentials or an app-specific password.
#
#   APPLE_TEAM_ID=XXXX \
#   APPLE_API_KEY=/path/AuthKey_XXXX.p8 APPLE_API_KEY_ID=XXXX APPLE_API_ISSUER=xxxx \
#   bash infra/notarize.sh v0.1.0
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${1:?usage: notarize.sh <version>}"
DIST=dist
TEAM_ID="${APPLE_TEAM_ID:?set APPLE_TEAM_ID}"
IDENTITY="${APPLE_SIGN_IDENTITY:-Developer ID Application}"

for arch in amd64 arm64; do
  for bin in tether-agent tether-control-daemon tether-control; do
    f="$DIST/${bin}-darwin-${arch}"
    [ -f "$f" ] || { echo "missing $f — run infra/build.sh first" >&2; exit 1; }
    codesign --force --options runtime --timestamp \
      --sign "$IDENTITY" "$f"
    codesign --verify --strict "$f"
  done
done

# notarytool needs a zip; submit all darwin artifacts in one submission.
ZIP="$DIST/tether-darwin-${VERSION}.zip"
rm -f "$ZIP"
(cd "$DIST" && zip -q "tether-darwin-${VERSION}.zip" ./*-darwin-*)

if [ -n "${APPLE_API_KEY:-}" ]; then
  xcrun notarytool submit "$ZIP" \
    --key "$APPLE_API_KEY" --key-id "$APPLE_API_KEY_ID" --issuer "$APPLE_API_ISSUER" \
    --wait
else
  : "${APPLE_ID:?set APPLE_ID (Apple ID email) or APPLE_API_KEY}"
  : "${APPLE_APP_PASSWORD:?set APPLE_APP_PASSWORD (app-specific password)}"
  xcrun notarytool submit "$ZIP" \
    --apple-id "$APPLE_ID" --team-id "$TEAM_ID" --password "$APPLE_APP_PASSWORD" \
    --wait
fi

# Stapling does not apply to bare Mach-O binaries; the notarization ticket is
# looked up online by Gatekeeper. Distribute via curl (no quarantine xattr):
#   curl -fsSL <url>/tether-agent-darwin-arm64 -o tether-agent
echo "[ok] notarized: $ZIP"