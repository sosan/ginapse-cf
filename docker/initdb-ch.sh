#!/bin/sh
# Applies the ClickHouse migrations to $CLICKHOUSE_DB.
#
# The official image runs *.sql files in /docker-entrypoint-initdb.d against
# the `default` database. We mount migrations/other-engines under
# /docker-entrypoint-initdb.d/migrations and apply ONLY clickhouse.sql here
# (idempotent, safe on every start) with --database "$CLICKHOUSE_DB"
# --multiquery (HTTP accepts only one statement per request; clickhouse-client
# needs --multiquery). clickhouse_queue_migrate.sql is one-time and manual —
# never applied automatically.
set -e
db="${CLICKHOUSE_DB:-default}"
for f in /docker-entrypoint-initdb.d/migrations/clickhouse.sql; do
  echo "initdb: applying $f to database $db"
  clickhouse-client --database "$db" --multiquery < "$f"
done
