#!/bin/sh
# Applies the ClickHouse migrations to $CLICKHOUSE_DB.
#
# The official image runs *.sql files in /docker-entrypoint-initdb.d against
# the `default` database. We mount migrations/other-engines under
# /docker-entrypoint-initdb.d/migrations and apply the *_ch.sql files here
# with --database "$CLICKHOUSE_DB" --multiquery (HTTP accepts only one
# statement per request; clickhouse-client needs --multiquery).
set -e
db="${CLICKHOUSE_DB:-default}"
for f in /docker-entrypoint-initdb.d/migrations/clickhouse.sql; do
  echo "initdb: applying $f to database $db"
  clickhouse-client --database "$db" --multiquery < "$f"
done
