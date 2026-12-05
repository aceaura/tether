#!/bin/sh
# tether installer for Linux / macOS (and Windows Git Bash/MSYS, delegated to install.ps1).
#   curl -fsSL https://raw.githubusercontent.com/aceaura/tether/main/infra/install.sh | sh                # client
#   curl -fsSL https://raw.githubusercontent.com/aceaura/tether/main/infra/install.sh | sh -s -- agent    # remote host
#   curl -fsSL https://raw.githubusercontent.com/aceaura/tether/main/infra/install.sh | sh -s -- all
# Env: TETHER_COMPONENT (client|agent|all), TETHER_VERSION (e.g. v0.1.0, default latest),
#      TETHER_RELAY_URL, TETHER_INSTALL_DIR (default ~/.tether/bin), TETHER_RELEASE_BASE.
set -eu

REPO="aceaura/tether"
COMPONENT="${1:-${TETHER_COMPONENT:-client}}"
VERSION="${TETHER_VERSION:-latest}"
SCRIPT_BASE="${TETHER_SCRIPT_BASE:-https://raw.githubusercontent.com/$REPO/main/infra}"
if [ -n "${TETHER_RELEASE_BASE:-}" ]; then
  RELEASE_BASE="$TETHER_RELEASE_BASE"
elif [ "$VERSION" = latest ]; then
  RELEASE_BASE="https://github.com/$REPO/releases/latest/download"
else
  RELEASE_BASE="https://github.com/$REPO/releases/download/$VERSION"
fi

die() { echo "ERROR: $*" >&2; exit 1; }

case "$COMPONENT" in
  client) BINS="tether-control tether-control-daemon" ;;
  agent) BINS="tether-agent" ;;
  all) BINS="tether-control tether-control-daemon tether-agent" ;;
  *) die "unknown component '$COMPONENT' (want client|agent|all)" ;;
esac

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$OS" in
  linux|darwin) ;;
  mingw*|msys*|cygwin*)
    echo "Windows detected, handing over to install.ps1 ..."
    export TETHER_COMPONENT="$COMPONENT"
    exec powershell -NoProfile -ExecutionPolicy Bypass -Command \
      "[Net.ServicePointManager]::SecurityProtocol=[Net.SecurityProtocolType]::Tls12; iex ((New-Object Net.WebClient).DownloadString('$SCRIPT_BASE/install.ps1'))"
    ;;
  *) die "unsupported OS: $OS" ;;
esac
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "unsupported arch: $ARCH" ;;
esac
# Rosetta reports x86_64 on Apple Silicon; prefer the native build.
if [ "$OS" = darwin ] && [ "$ARCH" = amd64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = 1 ]; then
  ARCH=arm64
fi

command -v curl >/dev/null 2>&1 || die "curl is required"
if command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
  die "sha256sum or shasum is required"
fi

INSTALL_DIR="${TETHER_INSTALL_DIR:-$HOME/.tether/bin}"
mkdir -p "$INSTALL_DIR" "$HOME/.tether"
TMPD="$(mktemp -d)"
trap 'rm -rf "$TMPD"' EXIT

echo "tether installer: component=$COMPONENT target=$OS/$ARCH version=$VERSION"
curl -fsSL -o "$TMPD/SHA256SUMS" "$RELEASE_BASE/SHA256SUMS" || die "cannot fetch $RELEASE_BASE/SHA256SUMS"

for b in $BINS; do
  asset="$b-$OS-$ARCH"
  echo "downloading $asset ..."
  curl -fsSL -o "$TMPD/$asset" "$RELEASE_BASE/$asset" || die "download failed: $RELEASE_BASE/$asset"
  # SHA256SUMS lines look like "<hash>  ./name" or "<hash> *./name".
  want="$(awk -v n="$asset" '{f=$2; sub(/^\*/,"",f); sub(/^\.\//,"",f); if (f==n) {print $1; exit}}' "$TMPD/SHA256SUMS")"
  [ -n "$want" ] || die "$asset not listed in SHA256SUMS"
  got="$(sha256 "$TMPD/$asset")"
  [ "$want" = "$got" ] || die "checksum mismatch for $asset (want $want, got $got)"
  chmod +x "$TMPD/$asset"
  # Rename instead of overwrite: writing over a running binary fails with ETXTBSY.
  mv -f "$TMPD/$asset" "$INSTALL_DIR/.$b.new"
  mv -f "$INSTALL_DIR/.$b.new" "$INSTALL_DIR/$b"
  echo "[ok] $INSTALL_DIR/$b (sha256 verified)"
done

# Link into a directory already on PATH; an export here would die with this subshell.
on_path() { case ":$PATH:" in *":$1:"*) return 0 ;; *) return 1 ;; esac; }
LINK_DIR=""
NEEDS_PATH_EXPORT=0
if on_path "$INSTALL_DIR"; then
  LINK_DIR="$INSTALL_DIR"
else
  for d in "$HOME/.local/bin" "$HOME/bin" /usr/local/bin; do
    if on_path "$d" && [ -d "$d" ] && [ -w "$d" ]; then LINK_DIR="$d"; break; fi
  done
  if [ -z "$LINK_DIR" ]; then
    LINK_DIR="$HOME/.local/bin"
    mkdir -p "$LINK_DIR"
    for rc in "$HOME/.bashrc" "$HOME/.profile" "$HOME/.zshrc" "$HOME/.zprofile"; do
      if [ -f "$rc" ] && ! grep -q '.local/bin' "$rc" 2>/dev/null; then
        echo 'export PATH="$HOME/.local/bin:$PATH"  # tether' >> "$rc"
      fi
    done
    NEEDS_PATH_EXPORT=1
  fi
  # tether-control finds tether-control-daemon next to its own path, so link every binary into the same dir.
  for b in $BINS; do ln -sf "$INSTALL_DIR/$b" "$LINK_DIR/$b"; done
fi
echo "[ok] on PATH via $LINK_DIR"

# Relay URL is public (the pair code is the secret); stored for both CLI and agent.
CONFIG="$HOME/.tether/config"
RELAY="${TETHER_RELAY_URL:-}"
if [ -z "$RELAY" ] && [ -s "$CONFIG" ]; then
  RELAY="$(sed -n 's/^TETHER_RELAY_URL=//p' "$CONFIG" | head -1)"
fi
# Probe in a subshell: a failed redirect on the special builtin ':' aborts a POSIX sh.
if [ -z "$RELAY" ] && (: < /dev/tty) 2>/dev/null; then
  # Under `curl | sh` stdin is the pipe, so read from the terminal.
  printf 'relay URL (wss://... or tether1:<region>:<apiId>, empty to skip): '
  read -r RELAY < /dev/tty || RELAY=""
fi
if [ -n "$RELAY" ] && ! grep -q '^TETHER_RELAY_URL=' "$CONFIG" 2>/dev/null; then
  [ -f "$CONFIG" ] || printf '# tether config (env vars override)\n' > "$CONFIG"
  printf 'TETHER_RELAY_URL=%s\n' "$RELAY" >> "$CONFIG"
  chmod 600 "$CONFIG"
  echo "[ok] relay URL saved to $CONFIG"
fi

echo
echo "Install complete."
if [ "$NEEDS_PATH_EXPORT" = 1 ]; then
  echo "Open a new shell, or run: export PATH=\"\$HOME/.local/bin:\$PATH\""
fi
case "$COMPONENT" in
  agent|all) echo "Remote host: tether-agent${RELAY:+ -relay '$RELAY'}   (prints a pair code)" ;;
esac
case "$COMPONENT" in
  agent|all) echo "  advanced: -mode auto|gui|shell -policy readonly|confirm|auto -ttl 2h -idle 15m -pair-ttl 5m -name <label>   (full list: tether-agent -h)" ;;
esac
case "$COMPONENT" in
  client|all) echo "Local machine: tether-control connect <pair-code>" ;;
esac
if [ -z "$RELAY" ]; then
  echo "Note: no relay URL saved; set TETHER_RELAY_URL or write it into $CONFIG."
fi
exit 0
