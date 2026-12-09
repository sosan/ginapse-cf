#!/usr/bin/env bash
# build.sh — compilar ginapse-go → bin/ginapse (siempre recompila).
#
# Uso:
#   ./scripts/build.sh                 # bin/ginapse con -tags duckdb (default backend)
#   BUILD_TAGS= ./scripts/build.sh     # build slim (sin tags)
#   OUT=/tmp/ginapse ./scripts/build.sh    # otra ruta de salida
#
# Env: BUILD_TAGS (default duckdb; vacío = slim), CGO_ENABLED (default 1),
#      OUT (default bin/ginapse)
set -euo pipefail

cd "$(dirname "$0")/.."

BIN="${OUT:-bin/ginapse}"
tags=()
BT="${BUILD_TAGS-duckdb}"
[[ -n "$BT" ]] && tags=(-tags "$BT")

echo "[build] go build ${tags[*]:-} -o $BIN ./cmd/ginapse (CGO_ENABLED=${CGO_ENABLED:-1})" >&2
CGO_ENABLED="${CGO_ENABLED:-1}" go build "${tags[@]}" -o "$BIN" ./cmd/ginapse
echo "[build] OK → $BIN" >&2
