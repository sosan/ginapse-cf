#!/usr/bin/env bash
# start.sh — compilar ginapse-go y arrancar el binario resultante.
#
# Uso:
#   ./scripts/start.sh              # serve en :7437 (default)
#   ./scripts/start.sh serve 8080   # serve en otro puerto
#   ./scripts/start.sh mcp          # stdio (agentes locales)
#   ./scripts/start.sh search p "query"   # cualquier subcomando CLI
#   ./scripts/start.sh build        # solo compila (delega en scripts/build.sh)
#
# Recompila si falta el binario o hay fuentes más nuevas; fuerza con
# FORCE_BUILD=1. Build tags vía BUILD_TAGS (ej. BUILD_TAGS=duckdb).
#
# Env: GINAPSE_DB, GINAPSE_EMBEDDER, GINAPSE_VECTORS, GINAPSE_TOKEN,
#      GINAPSE_BACKEND, GINAPSE_DECISIONS, GINAPSE_JEV_URL, GINAPSE_JEV_KEY,
#      GINAPSE_DECIDE_URL, GINAPSE_DECIDE_KEY, GINAPSE_DECIDE_PATH,
#      GINAPSE_LLM_CACHE, GINAPSE_LLM_CACHE_THRESHOLD, GINAPSE_LLM_CACHE_TTL,
#      GINAPSE_LLM_CACHE_MAX, GINAPSE_LLM_CACHE_PATH, PORT, BUILD_TAGS
set -euo pipefail

cd "$(dirname "$0")/.."

BIN=bin/ginapse
build() {
	OUT="$BIN" ./scripts/build.sh
}

if [[ "${1:-}" == "build" ]]; then
	build
	exit 0
fi

if [[ ! -x "$BIN" || "${FORCE_BUILD:-0}" == "1" || cmd/ginapse/main.go -nt "$BIN" || internal -nt "$BIN" ]]; then
	build
fi

# Tokenizer cache junto al binario (el init de sugarme/tokenizer lee
# GO_TOKENIZER antes de main; sin esto usa $HOME/.cache/tokenizer).
BIN_DIR="$(cd "$(dirname "$BIN")" && pwd)"
export GO_TOKENIZER="${GO_TOKENIZER:-$BIN_DIR/data/cache/tokenizer}"

exec "$BIN" "${@:-serve}"
