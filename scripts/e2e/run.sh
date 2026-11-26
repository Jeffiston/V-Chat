#!/usr/bin/env bash
# Runs three real vchat processes on this machine (Alice, Bob, Carol) that
# discover each other over UDP, then drives their web UIs with Playwright.
# Requires: Go, Node.js and the "playwright" npm package with Chromium.
# Screenshots are written to $E2E_DIR/shots.
set -euo pipefail
cd "$(dirname "$0")/../.."
export E2E_DIR="${E2E_DIR:-$(mktemp -d)}"
go build -o "$E2E_DIR/vchat" ./cmd/vchat

# Allow whatever subnets this machine is on (CI runners may use non-RFC1918 ranges).
allow=()
for ip in $(hostname -I 2>/dev/null || true); do
  [[ $ip == *.*.*.* ]] && allow+=(--allow-net "${ip%.*}.0/24")
done

pids=()
cleanup() { kill "${pids[@]}" 2>/dev/null || true; }
trap cleanup EXIT
i=0
for name in Alice Bob Carol; do
  i=$((i + 1))
  "$E2E_DIR/vchat" --data "$E2E_DIR/$name" --name "$name" --ui-port $((48800 + i)) --p2p-port $((48810 + i)) \
    --no-tray --background "${allow[@]}" >"$E2E_DIR/$name.out" 2>&1 &
  pids+=($!)
done
sleep 3
NODE_PATH="${NODE_PATH:-$(npm root -g)}" node scripts/e2e/ui_e2e.js
echo "screenshots: $E2E_DIR/shots"
