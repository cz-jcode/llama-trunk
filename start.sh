#!/usr/bin/env bash
# Shared launcher: runs llama-trunk together with the local switch.
set -euo pipefail
cd "$(dirname "$0")"

: "${LLAMA_TRUNK_TOKEN:?Nastav LLAMA_TRUNK_TOKEN (klientsky token routeru)}"
export LLAMA_TRUNK_TOKEN

# Pick this machine's topology. Default "main".
TOPOLOGY="${TOPOLOGY:-main}"
export TOPOLOGY

CONFIG="${1:-config.yaml}"
test -s "$CONFIG" || { echo "Spusť: cp config.example.yaml config.yaml a uprav ho." >&2; exit 1; }

# Optional: start the local switch alongside. Set SWITCH_START to a command
# (e.g. the local-model-gateway start.sh). The switch must listen on
# local_backend.url (loopback). It is killed when the router exits.
if [ -n "${SWITCH_START:-}" ]; then
  eval "$SWITCH_START" &
  SWITCH_PID=$!
  trap 'kill "$SWITCH_PID" 2>/dev/null || true' EXIT
fi

exec bin/llama-trunk serve "$CONFIG"