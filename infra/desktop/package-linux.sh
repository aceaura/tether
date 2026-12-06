#!/usr/bin/env bash
# Package the Flutter Linux release bundle into an AppImage and a .deb
# (multi-session-desktop requirement 7.3).
#
#   bash infra/desktop/package-linux.sh <version> [--bundle <dir>] [--out-dir dist/desktop]
#
# Bundle layout is kept FLAT (app + lib/ + data/ at the root) because the
# Flutter runner links with rpath $ORIGIN/lib and reads data/ next to the
# executable; both the AppImage AppDir and /opt/tether-desktop therefore keep
# that shape, with the three tether binaries in bin/:
#
#   <root>/tether-desktop-gui
#   <root>/lib/...            (engine + plugin shared objects)
#   <root>/data/flutter_assets/...
#   <root>/bin/tether-agent
#   <root>/bin/tether-control          \  same directory on purpose
#   <root>/bin/tether-control-daemon   /  (internal/daemon/launch.go)
#
# .deb installs that tree to /opt/tether-desktop and adds
# /usr/share/applications/tether-desktop.desktop + a 128x128 hicolor icon.
#
# Env:
#   APPIMAGETOOL   path to appimagetool (AppImage or binary); PATH is used otherwise
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

die() { echo "ERROR: $*" >&2; exit 1; }

usage() {
  cat >&2 <<'EOF'
usage: package-linux.sh <version> [--bundle <dir>] [--out-dir <dir>]
EOF
}

VERSION=""
BUNDLE=""
OUT_DIR="dist/desktop"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --bundle) shift; BUNDLE="${1:?--bundle needs a value}" ;;
    --bundle=*) BUNDLE="${1#--bundle=}" ;;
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

if [ -z "$BUNDLE" ]; then
  for d in client/build/linux/*/release/bundle; do
    if [ -d "$d" ] && [ -f "$d/tether-desktop-gui" ]; then BUNDLE="$d"; break; fi
  done
fi
[ -n "$BUNDLE" ] && [ -d "$BUNDLE" ] || die "flutter Linux release bundle not found - run 'flutter build linux --release' first"
[ -f "$BUNDLE/tether-desktop-gui" ] || die "bundle has no tether-desktop-gui executable: $BUNDLE"

case "$(uname -m)" in
  x86_64|amd64) ARCH_LABEL=x86_64; DEB_ARCH=amd64 ;;
  aarch64|arm64) ARCH_LABEL=aarch64; DEB_ARCH=arm64 ;;
  *) die "unsupported Linux arch: $(uname -m)" ;;
esac

BIN_SRC="client/assets/bin/linux"
ICON_SRC="client/assets/tray/logo.png"
for b in tether-agent tether-control tether-control-daemon; do
  [ -f "$BIN_SRC/$b" ] || die "missing $BIN_SRC/$b - infra/build-desktop.sh must stage the go binaries first"
done
[ -f "$ICON_SRC" ] || die "missing $ICON_SRC"

DEB_VERSION="${VERSION#v}"
case "$DEB_VERSION" in
  [0-9]*) ;;
  *) die "version '$VERSION' must start with a digit (after an optional 'v') to be a valid Debian version" ;;
esac
DEB_VERSION="${DEB_VERSION//_/+}"

mkdir -p "$OUT_DIR"
STAGE="$OUT_DIR/.stage-linux"
rm -rf "$STAGE"
mkdir -p "$STAGE"

# stage_tree <dir> : copy the flat Flutter bundle + bin/ into <dir>.
stage_tree() {
  local dest="$1"
  mkdir -p "$dest"
  cp -a "$BUNDLE"/. "$dest"/
  mkdir -p "$dest/bin"
  local b
  for b in tether-agent tether-control tether-control-daemon; do
    cp "$BIN_SRC/$b" "$dest/bin/$b"
    chmod 0755 "$dest/bin/$b"
  done
  chmod 0755 "$dest/tether-desktop-gui"
}

# ---------------------------------------------------------------- AppImage --
APPDIR="$STAGE/AppDir"
stage_tree "$APPDIR"

cat > "$APPDIR/AppRun" <<'EOF'
#!/bin/sh
# AppImage entry point. The Flutter bundle stays flat so the runner's
# $ORIGIN/lib rpath and its data/ directory keep resolving.
HERE="$(dirname "$(readlink -f "$0")")"
PATH="$HERE/bin:$PATH"
export PATH
exec "$HERE/tether-desktop-gui" "$@"
EOF
chmod 0755 "$APPDIR/AppRun"

cat > "$APPDIR/tether-desktop.desktop" <<'EOF'
[Desktop Entry]
Type=Application
Name=Tether Desktop
Comment=Tether remote desktop agent and controller
Exec=AppRun
Icon=tether-desktop
Categories=Network;RemoteAccess;Utility;
Terminal=false
StartupWMClass=tether-desktop-gui
EOF

cp "$ICON_SRC" "$APPDIR/tether-desktop.png"
cp "$ICON_SRC" "$APPDIR/.DirIcon"

APPIMAGETOOL_BIN="${APPIMAGETOOL:-}"
if [ -z "$APPIMAGETOOL_BIN" ] && command -v appimagetool >/dev/null 2>&1; then
  APPIMAGETOOL_BIN="$(command -v appimagetool)"
fi
[ -n "$APPIMAGETOOL_BIN" ] || die "appimagetool not found - set APPIMAGETOOL=/path/to/appimagetool-x86_64.AppImage or put appimagetool on PATH"
[ -x "$APPIMAGETOOL_BIN" ] || die "APPIMAGETOOL is not executable: $APPIMAGETOOL_BIN"

APPIMAGE_NAME="TetherDesktop-${VERSION}-linux-${ARCH_LABEL}.AppImage"
rm -f "$OUT_DIR/$APPIMAGE_NAME"
# APPIMAGE_EXTRACT_AND_RUN keeps CI runners without FUSE working.
ARCH="$ARCH_LABEL" APPIMAGE_EXTRACT_AND_RUN=1 \
  "$APPIMAGETOOL_BIN" --no-appstream "$APPDIR" "$OUT_DIR/$APPIMAGE_NAME"
[ -f "$OUT_DIR/$APPIMAGE_NAME" ] || die "appimagetool did not produce $OUT_DIR/$APPIMAGE_NAME"
chmod 0755 "$OUT_DIR/$APPIMAGE_NAME"
echo "[ok] $OUT_DIR/$APPIMAGE_NAME"

# --------------------------------------------------------------------- deb --
PKG="$STAGE/deb"
rm -rf "$PKG"
mkdir -p "$PKG/DEBIAN" "$PKG/opt" "$PKG/usr/share/applications" "$PKG/usr/share/icons/hicolor/128x128/apps"
stage_tree "$PKG/opt/tether-desktop"

cat > "$PKG/usr/share/applications/tether-desktop.desktop" <<'EOF'
[Desktop Entry]
Type=Application
Name=Tether Desktop
Comment=Tether remote desktop agent and controller
Exec=/opt/tether-desktop/tether-desktop-gui
Icon=tether-desktop
Categories=Network;RemoteAccess;Utility;
Terminal=false
StartupWMClass=tether-desktop-gui
EOF
cp "$ICON_SRC" "$PKG/usr/share/icons/hicolor/128x128/apps/tether-desktop.png"

INSTALLED_KB="$(du -sk "$PKG" | cut -f1)"
cat > "$PKG/DEBIAN/control" <<EOF
Package: tether-desktop
Version: ${DEB_VERSION}
Section: utils
Priority: optional
Architecture: ${DEB_ARCH}
Depends: libgtk-3-0 | libgtk-3-0t64
Maintainer: aceaura <aceaura@users.noreply.github.com>
Homepage: https://github.com/aceaura/tether
Installed-Size: ${INSTALLED_KB}
Description: Tether Desktop - remote desktop agent and controller
 Tether Desktop manages several tether-agent (controlled host) and
 tether-control (controller) sessions from a single window.
 The bundled binaries live in /opt/tether-desktop/bin; tether-control and
 tether-control-daemon are installed side by side so the CLI can launch
 its daemon without any PATH help.
EOF

DEB_NAME="TetherDesktop-${VERSION}-linux-${ARCH_LABEL}.deb"
rm -f "$OUT_DIR/$DEB_NAME"
DPKG_HELP="$(dpkg-deb --help 2>/dev/null || true)"
case "$DPKG_HELP" in
  *--root-owner-group*)
    dpkg-deb --build --root-owner-group "$PKG" "$OUT_DIR/$DEB_NAME"
    ;;
  *)
    echo "[warn] dpkg-deb lacks --root-owner-group; .deb entries will be owned by the build user"
    dpkg-deb --build "$PKG" "$OUT_DIR/$DEB_NAME"
    ;;
esac
[ -f "$OUT_DIR/$DEB_NAME" ] || die "dpkg-deb did not produce $OUT_DIR/$DEB_NAME"
echo "[ok] $OUT_DIR/$DEB_NAME"

rm -rf "$STAGE"
echo "artifact: $OUT_DIR/$APPIMAGE_NAME"
echo "artifact: $OUT_DIR/$DEB_NAME"
