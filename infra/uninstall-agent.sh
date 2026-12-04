#!/bin/sh
# Remove the tether-agent install. Audit log (~/.tether/audit.log) is kept.
set -eu
rm -f "$HOME/.tether/bin/tether-agent" "$HOME/.tether/bin/.tether-agent.new"
for d in "$HOME/.local/bin" "$HOME/bin" /usr/local/bin; do
  if [ -L "$d/tether-agent" ]; then rm -f "$d/tether-agent"; fi
done
rm -rf "$HOME/.tether/sessions"
echo "[ok] tether-agent removed (audit log kept at ~/.tether/audit.log)"