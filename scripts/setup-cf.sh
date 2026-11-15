#!/usr/bin/env bash
#
# scripts/setup-cf.sh
#
# Provisions the Cloudflare resources the ginapse Worker needs so that
# `pnpm run deploy` can succeed. This script does NOT deploy — it leaves
# the environment ready and validates the config with `wrangler deploy --dry-run`.
#
# Idempotent: re-running it never duplicates resources.
#
set -euo pipefail

DB_NAME="ginapse"
VECTOR_INDEXES=("root" "wing" "room" "drawer")
VECTOR_DIMS=768
VECTOR_METRIC="cosine"
CONFIG_FILE="wrangler.jsonc"

echo "==> [0/5] Checking Cloudflare auth"
if ! wrangler whoami >/dev/null 2>&1; then
  echo "✗ Not authenticated with Cloudflare."
  echo "  Run: wrangler login   (or export CLOUDFLARE_API_TOKEN)"
  exit 1
fi
echo "    ok"

echo "==> [1/5] Ensuring D1 database '$DB_NAME'"
# Parse the uuid from structured JSON output (robust against wrangler's
# Unicode table borders that break column-based parsing like awk $1).
parse_d1_uuid() {
  wrangler d1 list --json 2>/dev/null | grep -oE '"uuid":[[:space:]]*"[0-9a-f-]{36}"' | head -1 | grep -oE '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}'
}
if wrangler d1 list --json 2>/dev/null | grep -q "\"name\":[[:space:]]*\"${DB_NAME}\""; then
  echo "    '$DB_NAME' already exists"
  D1_ID=$(parse_d1_uuid)
else
  echo "    creating '$DB_NAME'..."
  OUT=$(wrangler d1 create "$DB_NAME" --yes 2>&1)
  echo "$OUT"
  D1_ID=$(printf '%s' "$OUT" | grep -oiE '[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}' | head -1)
fi
if [ -z "${D1_ID:-}" ]; then
  echo "✗ Could not parse database_id from Cloudflare output."
  exit 1
fi
export D1_ID
echo "    D1_ID=$D1_ID"

echo "==> [2/5] Ensuring Vectorize indexes"
for idx in "${VECTOR_INDEXES[@]}"; do
  name="ginapse-${idx}"
  if wrangler vectorize list 2>/dev/null | grep -q "\b${name}\b"; then
    echo "    '$name' already exists"
  else
    echo "    creating '$name' (dims=$VECTOR_DIMS, metric=$VECTOR_METRIC)..."
    wrangler vectorize create "$name" --dimensions="$VECTOR_DIMS" --metric="$VECTOR_METRIC" --yes
  fi
done

echo "==> [3/5] Wiring database_id into $CONFIG_FILE"
if [ ! -f "$CONFIG_FILE" ]; then
  echo "✗ $CONFIG_FILE not found"
  exit 1
fi
# Write the parsed uuid LITERALLY. Wrangler does NOT interpolate ${VAR} in
# database_id (confirmed: it sends the literal string to the API → 7400 Invalid uuid).
# Edit ONLY the database_id value; never touch vectorize bindings.
tmp="$(mktemp)"
sed -E "s#(\"database_id\":[[:space:]]*\")[^\"]*(\")#\1${D1_ID}\2#g" "$CONFIG_FILE" > "$tmp"
mv "$tmp" "$CONFIG_FILE"
echo "    database_id set to literal uuid"

echo "==> [4/5] Applying D1 migrations (remote)"
wrangler d1 migrations apply "$DB_NAME" --remote

echo "==> [5/5] Validating config with dry-run (no deploy)"
if wrangler deploy --dry-run >/dev/null 2>&1; then
  echo "    dry-run passed"
else
  echo "⚠  wrangler deploy --dry-run failed. Inspect the error above."
  echo "    (database_id should be a literal uuid, not \${D1_ID}.)"
  exit 1
fi

echo ""
echo "✅ Entorno listo → pnpm run deploy"
echo "    (tip: export D1_ID=$D1_ID in your shell profile to persist it)"
