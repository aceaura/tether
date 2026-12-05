#!/bin/sh
# tether-agent installer for Unix (Linux/macOS), no root required.
#   curl -fsSL <base>/install-agent.sh | sh
# Non-interactive when TETHER_RELAY_URL is preset:
#   curl -fsSL <base>/install-agent.sh | TETHER_RELAY_URL=wss://… sh
set -eu

RELEASE_BASE="${TETHER_RELEASE_BASE:-https://github.com/aceaura/tether/releases/latest/download}"
INSTALL_DIR="$HOME/.tether/bin"
mkdir -p "$INSTALL_DIR" "$HOME/.tether"

# --- 1. locate or download the binary ---
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "unsupported arch: $ARCH" >&2; exit 1 ;;
esac
SRC="${1:-}"
# Writing straight over a running binary fails with ETXTBSY ("Text file busy").
# Write .new then rename: the live process keeps the old inode until it exits.
TMP_BIN="$INSTALL_DIR/.tether-agent.new"
if [ -n "$SRC" ] && [ -f "$SRC" ]; then
  cp "$SRC" "$TMP_BIN"
else
  echo "downloading tether-agent-${OS}-${ARCH} ..."
  curl -fsSL -o "$TMP_BIN" "$RELEASE_BASE/tether-agent-${OS}-${ARCH}"
fi
chmod +x "$TMP_BIN"
mv -f "$TMP_BIN" "$INSTALL_DIR/tether-agent"
echo "[ok] binary installed: $INSTALL_DIR/tether-agent"

# --- 2. link into a directory already on PATH ---
# A PATH export here would die with this subshell, so link into the filesystem.
on_path() { case ":$PATH:" in *":$1:"*) return 0 ;; *) return 1 ;; esac; }
LINK_DIR=""
for d in "$HOME/.local/bin" "$HOME/bin" /usr/local/bin; do
  if on_path "$d" && [ -d "$d" ] && [ -w "$d" ]; then LINK_DIR="$d"; break; fi
done
NEEDS_PATH_EXPORT=0
if [ -n "$LINK_DIR" ]; then
  ln -sf "$INSTALL_DIR/tether-agent" "$LINK_DIR/tether-agent"
  echo "[ok] linked into $LINK_DIR (already on PATH)"
else
  mkdir -p "$HOME/.local/bin"
  ln -sf "$INSTALL_DIR/tether-agent" "$HOME/.local/bin/tether-agent"
  for rc in "$HOME/.bashrc" "$HOME/.profile" "$HOME/.zshrc" "$HOME/.zprofile"; do
    if [ -f "$rc" ] && ! grep -q '.local/bin' "$rc" 2>/dev/null; then
      echo 'export PATH="$HOME/.local/bin:$PATH"  # tether' >> "$rc"
    fi
  done
  echo "[ok] linked into ~/.local/bin (PATH added to shell rc)"
  NEEDS_PATH_EXPORT=1
fi

# --- 3. relay URL (no secrets involved — the URL is public, the pair code is the secret) ---
RELAY="${TETHER_RELAY_URL:-}"
if [ -z "$RELAY" ] && [ -s "$HOME/.tether/config" ]; then
  RELAY="$(sed -n 's/^TETHER_RELAY_URL=//p' "$HOME/.tether/config" | head -1)"
fi
if [ -z "$RELAY" ]; then
  # Under `curl ... | sh` stdin is the pipe, so read must come from the terminal.
  if [ -r /dev/tty ]; then
    printf 'relay URL (wss://… or tether1:<region>:<apiId>): '
    read -r RELAY < /dev/tty
  fi
fi
if [ -z "$RELAY" ]; then
  echo "ERROR: no relay URL. Re-run with TETHER_RELAY_URL=<url> preset," >&2
  echo "or write TETHER_RELAY_URL=<url> into ~/.tether/config manually." >&2
  exit 1
fi
if [ ! -s "$HOME/.tether/config" ]; then
  printf '# tether config (env vars override)\nTETHER_RELAY_URL=%s\n' "$RELAY" > "$HOME/.tether/config"
  chmod 600 "$HOME/.tether/config"
  echo "[ok] config written: ~/.tether/config"
fi

echo
echo "Install complete. Start the agent (default policy: auto):"
if [ "$NEEDS_PATH_EXPORT" = 1 ]; then
  echo "    export PATH=\"\$HOME/.local/bin:\$PATH\" && tether-agent -relay '$RELAY'"
else
  echo "    tether-agent -relay '$RELAY'"
fi
echo "It prints a pair code; on your local machine run: tether-control connect <code>"