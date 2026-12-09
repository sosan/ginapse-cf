#!/usr/bin/env bash
# stack.sh — arranca ginapse con el backend pedido, levantando con docker
# compose las dependencias que falten (TEI en :8091, ClickHouse en :8123).
#
# Uso:
#   ./scripts/stack.sh duckdb                 # default, sin dependencias
#   ./scripts/stack.sh duckdb-tei serve 7437  # TEI obligatorio (lo levanta si falta)
#   ./scripts/stack.sh clickhouse-tei         # ClickHouse + TEI (compose completo)
#   ./scripts/stack.sh clickhouse             # solo ClickHouse
#   ./scripts/stack.sh local | selfhosted | chdb | chdb-tei
#
# Tras el backend van los args del binario (default: serve).
# Env: TEI_URL (default http://localhost:8091), CLICKHOUSE_URL (default
# http://localhost:8123), COMPOSE (default ../docker/docker-compose.clickhouse-tei.yml),
# SKIP_DOCKER=1 para no levantar nada (asume que ya corren).
set -euo pipefail

cd "$(dirname "$0")/.."

BACKEND="${1:-duckdb}"
[[ $# -gt 0 ]] && shift || true

export GINAPSE_BACKEND="$BACKEND"
TEI_CHECK="${TEI_URL:-http://localhost:8091}"
export CLICKHOUSE_URL="${CLICKHOUSE_URL:-http://localhost:8123}"
export CLICKHOUSE_USER="${CLICKHOUSE_USER:-ginapse}"
export CLICKHOUSE_PASSWORD="${CLICKHOUSE_PASSWORD:-changeme}"
export CLICKHOUSE_DB="${CLICKHOUSE_DB:-ginapse}"
COMPOSE="${COMPOSE:-../docker/docker-compose.clickhouse-tei.yml}"

need_tei=0
need_ch=0
case "$BACKEND" in
	duckdb|local|selfhosted|chdb) ;;
	duckdb-tei|chdb-tei) need_tei=1 ;;
	clickhouse) need_ch=1 ;;
	clickhouse-tei) need_tei=1; need_ch=1 ;;
	*) echo "[stack] backend desconocido: $BACKEND (duckdb|duckdb-tei|local|selfhosted|clickhouse|clickhouse-tei|chdb|chdb-tei)" >&2; exit 2 ;;
esac
# OJO: TEI_URL solo se exporta si el backend lo exige — duckdb/chdb sin -tei
# lo interpretan como "hay TEI" y fallan si no responde.
[[ $need_tei == 1 ]] && export TEI_URL="$TEI_CHECK"


wait_http() { # url patron-intentos
	local url="$1" tries="${2:-30}" i
	for i in $(seq 1 "$tries"); do
		curl -sf -m 2 "$url" >/dev/null && return 0
		sleep 2
	done
	return 1
}

if [[ "${SKIP_DOCKER:-0}" != "1" ]]; then
	if [[ $need_tei == 1 ]] && ! curl -sf -m 2 "$TEI_CHECK/info" >/dev/null; then
		echo "[stack] levantando TEI: docker compose -f $COMPOSE up -d tei"
		docker compose -f "$COMPOSE" up -d tei
		if ! wait_http "$TEI_CHECK/info" 60; then
			# contenedor en restart loop (env rota, modelo a medias): recrear
			echo "[stack] TEI no respondió; force-recreate"
			docker compose -f "$COMPOSE" up -d --force-recreate tei
			wait_http "$TEI_CHECK/info" 120 || { echo "[stack] TEI no respondió en $TEI_CHECK (revisa: docker logs ginapse-tei)" >&2; exit 1; }
		fi
		echo "[stack] TEI listo en $TEI_CHECK"
	fi
	if [[ $need_ch == 1 ]] && ! curl -sf -m 2 "$CLICKHOUSE_URL/ping" >/dev/null; then
		echo "[stack] levantando ClickHouse: docker compose -f $COMPOSE up -d clickhouse"
		docker compose -f "$COMPOSE" up -d clickhouse
		wait_http "$CLICKHOUSE_URL/ping" 60 || { echo "[stack] ClickHouse no respondió en $CLICKHOUSE_URL" >&2; exit 1; }
		echo "[stack] ClickHouse listo en $CLICKHOUSE_URL"
	fi
fi

exec ./scripts/run.sh "${@:-serve}"
