# Non-D1 migrations

This directory holds SQL schemas for engines OTHER than Cloudflare D1 / SQLite.

`wrangler d1 migrations apply` globs every `*.sql` file in the configured
`migrations_dir` and executes them against D1's SQLite parser. ClickHouse and
PostgreSQL dialect files (e.g. `String` column types, UDFs) are rejected by D1
with `code: 7500 SQLITE_ERROR`.

To keep `pnpm run deploy` / `pnpm run setup:cf` working, these files live here,
OUTSIDE the directory wrangler reads.

## Files

| File | Engine | What |
|------|--------|------|
| `clickhouse.sql` | ClickHouse | Full schema, consolidated and IDEMPOTENT: safe on a fresh install AND on top of an existing deployment (CREATE IF NOT EXISTS / OR REPLACE / EXCHANGE). Includes the write rule for `updated_at` in the header, the `weak_observations` view, `sessions.last_activity`, and the `embedding_queue` outbox with its EXCHANGE migration (ORDER BY (obs_id, level), pending work survives). Embedding is app-side — CH SQL UDFs cannot call HTTP. |
| `postgres.sql` | PostgreSQL | Full schema, consolidated and IDEMPOTENT: `ginapse` FTS config (unaccent + english_stem, weights A/B/C, no `type` token), `superseded_by`, archivable v0.3 view, relations provenance/confidence/extractor (NO backfill UPDATE — it would overwrite manual edits and corrupt app-written `extractor NULL` rows), v0.10 CHECKs, GIN jsonb_ops on beliefs, session/search_log indexes, conditional `search_vec` rebuild (filenode-stable on re-run), `schema_migrations`. |

Apply per engine, single file, multi-statement mode with ON_ERROR_STOP:

```bash
# PostgreSQL
psql -v ON_ERROR_STOP=1 -1 $DATABASE_URL -f migrations/other-engines/postgres.sql

# ClickHouse (clickhouse-client only; the HTTP interface accepts ONE
# statement per request)
clickhouse-client --multiquery < migrations/other-engines/clickhouse.sql
clickhouse-client --database ginapse --multiquery < migrations/other-engines/clickhouse.sql
```

Re-running either file is safe and converges to the same schema.

Notes:
- `schema_migrations` records `postgres.sql` as one row; a runner adopting it
  for an old numbered install must seed the old names as already applied.
- GIN on beliefs uses jsonb_ops (supports both `?` and `@>`); jsonb_path_ops
  is ~2.4x smaller but only supports `@>`.

Do NOT move these back into `migrations/` unless `wrangler.jsonc` `migrations_dir`
is changed to a SQLite-only subdirectory.
