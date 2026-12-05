#!/usr/bin/env bash
# L2 live smoke: release exe with a preset relay, real AWS relay, real CLI.
set -euo pipefail

cd "$(dirname "$0")/.."
REPO="$(cd .. && pwd)"
export PATH="/w/QoderCN/flutter/bin:$PATH"
export PUB_HOSTED_URL=https://pub.flutter-io.cn
export FLUTTER_STORAGE_BASE_URL=https://storage.flutter-io.cn
export HTTPS_PROXY="${HTTPS_PROXY:-http://127.0.0.1:7897}"
RELAY="${TETHER_RELAY:-tether1:ap-east-1:x6gt57fq2e}"

SMOKE_HOME="$(mktemp -d)"
SMOKE_HOME_WIN="$(cygpath -w "$SMOKE_HOME")"
CLI_HOME="$(mktemp -d)"
CLI="$REPO/client/.smoke/bin/tether-control.exe"
SHOT="$SMOKE_HOME/l2.png"
PID=""

cleanup() {
  if [ -n "$PID" ]; then taskkill //PID "$PID" //T //F >/dev/null 2>&1 || true; fi
  TETHER_HOME="$CLI_HOME" "$CLI" daemon-stop >/dev/null 2>&1 || true
  rm -rf "$SMOKE_HOME" "$CLI_HOME" || true
}
trap cleanup EXIT

echo "== build release exe (preset relay + policy=auto) =="
flutter build windows --release \
  --dart-define=TETHER_RELAY="$RELAY" \
  --dart-define=TETHER_POLICY=auto \
  --dart-define=TETHER_AUTOSTART=true \
  --dart-define=TETHER_HOME="$SMOKE_HOME_WIN" >/dev/null

EXE="$(ls build/windows/x64/runner/Release/*.exe | head -1)"
[ -f "$EXE" ] || { echo "L2-FAIL: no release exe"; exit 1; }
NAME="$(basename "$EXE" .exe)"

echo "== start app =="
"$EXE" &
sleep 3
PID="$(powershell -NoProfile -Command "(Get-Process -Name $NAME -ErrorAction SilentlyContinue | Select-Object -First 1).Id" | tr -d '\r[:space:]')"
[ -n "$PID" ] || { echo "L2-FAIL: app process not found"; exit 1; }
echo "app pid: $PID"

read_code() {
  [ -f "$SMOKE_HOME/ui-state.json" ] || return 0
  grep -o '"pairCode": *"[^"]*"' "$SMOKE_HOME/ui-state.json" | head -1 | sed 's/.*" *\([^"]*\)"$/\1/'
}

CODE=""
for _ in $(seq 1 180); do
  CODE="$(read_code)"
  [ -n "$CODE" ] && break
  sleep 0.5
done

if [ -z "$CODE" ]; then
  echo "L2-FAIL: no pair code within 90s"
  [ -f "$SMOKE_HOME/ui-comm.log" ] && tail -25 "$SMOKE_HOME/ui-comm.log"
  echo "check HTTPS_PROXY=$HTTPS_PROXY and that the relay token is still valid"
  exit 1
fi
echo "pair code: $CODE"

export TETHER_HOME="$CLI_HOME"
export TETHER_RELAY_URL="$RELAY"
export PATH="$REPO/client/.smoke/bin:$PATH"

echo "== connect =="
# The relay can drop a pairing slot mid-handshake; the agent then rotates its
# code, so retry with a freshly rotated one.
LAST_CODE=""
connected=""
for _ in 1 2 3; do
  if [ -n "$CODE" ] && [ "$CODE" != "$LAST_CODE" ] && "$CLI" connect "$CODE" >/dev/null 2>&1; then
    connected=1
    break
  fi
  LAST_CODE="$CODE"
  "$CLI" daemon-stop >/dev/null 2>&1 || true
  sleep 3
  CODE="$(read_code)"
done
if [ -z "$connected" ]; then
  echo "L2-FAIL: connect failed after 3 attempts"
  [ -f "$SMOKE_HOME/ui-comm.log" ] && tail -25 "$SMOKE_HOME/ui-comm.log"
  echo "relay per-IP rate limit is 20 hello/connect + 10 pair attempts per 10 minutes;"
  echo "the agent and the CLI share one egress IP through HTTPS_PROXY=$HTTPS_PROXY — wait 10 minutes and rerun"
  exit 1
fi

echo "== exec (auto policy) =="
"$CLI" exec -- echo l2-ok | grep -q "l2-ok" || { echo "L2-FAIL: exec output missing"; exit 1; }

echo "== screen in shell mode must be rejected =="
if "$CLI" screen --level 1 -o "$SHOT" >/dev/null 2>&1; then
  echo "L2-FAIL: screen succeeded in shell mode"
  exit 1
fi

echo "== log mirror =="
for needle in cmd result warn; do
  grep -q "$needle" "$SMOKE_HOME/ui-comm.log" || {
    echo "L2-FAIL: ui-comm.log lacks $needle"
    tail -25 "$SMOKE_HOME/ui-comm.log"
    exit 1
  }
done

echo "== close window -> tray (process alive, no main window) =="
# nativeapi intercepts SC_CLOSE (title bar button / Alt+F4 / taskbar close) but
# not a raw WM_CLOSE, which is what CloseMainWindow() posts — that one destroys
# the window and ends the process. Send the message a real user close produces.
HWND="$(powershell -NoProfile -Command "(Get-Process -Id $PID).MainWindowHandle" | tr -d '\r[:space:]')"
powershell -NoProfile -Command "
Add-Type @'
using System;
using System.Runtime.InteropServices;
public class TetherClose {
  [DllImport(\"user32.dll\")] public static extern bool PostMessage(IntPtr hWnd, uint Msg, IntPtr wParam, IntPtr lParam);
}
'@
[TetherClose]::PostMessage([IntPtr]$HWND, 0x0112, [IntPtr]0xF060, [IntPtr]0) | Out-Null
" >/dev/null 2>&1 || true
sleep 2
PS_OUT="$(powershell -NoProfile -Command "\$p = Get-Process -Id $PID -ErrorAction SilentlyContinue; if (\$p) { 'ALIVE ' + \$p.MainWindowHandle } else { 'DEAD' }" | tr -d '\r')"
echo "$PS_OUT"
case "$PS_OUT" in
  "ALIVE 0") ;;
  *) echo "L2-FAIL: app did not survive as a tray process"; exit 1 ;;
esac

taskkill //PID "$PID" //T //F >/dev/null 2>&1 || true
PID=""
echo "L2-PASS"
