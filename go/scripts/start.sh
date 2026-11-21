#!/usr/bin/env bash
# start.sh — build (si falta) y arrancar ginapse-go.
#
# Uso:
#   ./scripts/start.sh              # serve en :7437 (default)
#   ./scripts/start.sh serve 8080   # serve en otro puerto
#   ./scripts/start.sh mcp          # stdio (agentes locales)
#   ./scripts/start.sh search p "query"   # cualquier subcomando CLI
#
# Env: GINAPSE_DB, GINAPSE_EMBEDDER, GINAPSE_VECTORS, GINAPSE_TOKEN,
#      GINAPSE_DECISIONS, GINAPSE_JEV_URL, GINAPSE_JEV_KEY, PORT
set -euo pipefail

cd "$(dirname "$0")/.."

BIN=bin/ginapse
if [[ ! -x "$BIN" || cmd/ginapse/main.go -nt "$BIN" || internal -nt "$BIN" ]]; then
	echo "[start] compilando $BIN..." >&2
	CGO_ENABLED="${CGO_ENABLED:-1}" go build -o "$BIN" ./cmd/ginapse
fi

exec "$BIN" "${@:-serve}"
