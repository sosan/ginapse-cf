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
| `clickhouse.sql` | ClickHouse | Full schema, consolidated and IDEMPOTENT, safe to run on every start. Section 0 guards abort BEFORE touching anything if an existing table has a structure CREATE IF NOT EXISTS cannot fix (wrong ORDER BY, non-ReplacingMergeTree, version column not `updated_at`, legacy `embedding_queue` key, old MV on CH < 26). Guards 0a/0b use `if(count()>0, toUInt8(concat(...)), 0)` because `throwIf` requires a constant message (Code 44 on chDB 26.11 otherwise). Then tables (`index_granularity = 1024` on observations, bloom on `id` for id-only lookups, `vectors_* AS vectors_root`), catch-up columns + CHECK repair (DROP+ADD CONSTRAINT — `ADD CONSTRAINT IF NOT EXISTS` alone leaves a stale CHECK), `MODIFY COLUMN updated_at DEFAULT 0`, and the `weak_observations` view. Includes the write rule for `updated_at` in the header. Embedding is app-side — CH SQL UDFs cannot call HTTP. Smoke-test the file on chDB with `python3 scripts/test_clickhouse_chdb.py`. |
| `clickhouse_queue_migrate.sql` | ClickHouse | ONE-TIME, manual, with embedding workers STOPPED: migrates a legacy `embedding_queue` (ORDER BY (status, obs_id, level)) to (obs_id, level) via copy + EXCHANGE, pending work survives. NOT applied by initdb — copying+EXCHANGE on every start loses rows written between copy and swap. After it, re-run `clickhouse.sql` (guard 0c passes). |
| `postgres.sql` | PostgreSQL | Full schema, consolidated and IDEMPOTENT: `ginapse` FTS config (unaccent + english_stem, weights A/B/C, no `type` token), `superseded_by`, archivable v0.3 view, relations provenance/confidence/extractor (NO backfill UPDATE — it would overwrite manual edits and corrupt app-written `extractor NULL` rows), v0.10 CHECKs, GIN jsonb_ops on beliefs, session/search_log indexes, conditional `search_vec` rebuild (filenode-stable on re-run), `schema_migrations`. |

Apply per engine, single file, multi-statement mode with ON_ERROR_STOP:

```bash
# PostgreSQL
psql -v ON_ERROR_STOP=1 -1 $DATABASE_URL -f migrations/other-engines/postgres.sql

# ClickHouse (clickhouse-client only; the HTTP interface accepts ONE
# statement per request; stop at the first error — the guards abort on purpose)
clickhouse-client --database ginapse --multiquery < migrations/other-engines/clickhouse.sql
```

Re-running `postgres.sql` / `clickhouse.sql` is safe and converges to the same
schema. `clickhouse_queue_migrate.sql` is the only exception: run it ONCE by
hand (workers stopped) on a legacy install, never on every start.

Notes:
- `schema_migrations` records `postgres.sql` as one row; a runner adopting it
  for an old numbered install must seed the old names as already applied.
- GIN on beliefs uses jsonb_ops (supports both `?` and `@>`); jsonb_path_ops
  is ~2.4x smaller but only supports `@>`.

Do NOT move these back into `migrations/` unless `wrangler.jsonc` `migrations_dir`
is changed to a SQLite-only subdirectory.
