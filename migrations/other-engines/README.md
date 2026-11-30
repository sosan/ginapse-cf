# Non-D1 migrations

This directory holds SQL migrations for engines OTHER than Cloudflare D1 / SQLite.

`wrangler d1 migrations apply` globs every `*.sql` file in the configured
`migrations_dir` and executes them against D1's SQLite parser. ClickHouse and
PostgreSQL dialect files (e.g. `String` column types, UDFs) are rejected by D1
with `code: 7500 SQLITE_ERROR`.

To keep `pnpm run deploy` / `pnpm run setup:cf` working, these files live here,
OUTSIDE the directory wrangler reads.

Apply per engine, in this order, each file with multi-statement mode and
ON_ERROR_STOP (PG: `psql -v ON_ERROR_STOP=1 -1 -f`; CH: `clickhouse-client
--multiquery <`):

| Order | File | Engine | What |
|------|------|--------|------|
| 1 | `001_init_ch.sql` | ClickHouse | base schema; write rule for updated_at in header |
| 2 | `002_tei_udf.sql` | ClickHouse | doc-only: embedding app-side/outbox; embedding_queue DDL with ORDER BY (obs_id, level) |
| 3 | `003_v0.9_ch.sql` | ClickHouse | weak_observations = v0.3 predicate (CREATE OR REPLACE VIEW, atomic, replaces MV on CH>=26) |
| 4 | `004_v0.10_ch.sql` | ClickHouse | embedding_queue migration via EXCHANGE TABLES (pending work survives); write rule in header. Idempotent |
| 5 | `006_v0.6_session_keepalive_ch.sql` | ClickHouse | sessions.last_activity |
| 1 | `001_init_pg.sql` | PostgreSQL | base schema (search_vec still 'english' here) |
| 2 | `002_v0.3_pg.sql` | PostgreSQL | superseded_by, archivable_observations v0.3 |
| 3 | `005_v0.5_edge_provenance_pg.sql` | PostgreSQL | relations provenance/confidence/extractor + backfill UPDATE (NOT re-runnable by hand — overwrites manual edits) |
| 4 | `006_v0.6_session_keepalive_pg.sql` | PostgreSQL | sessions.last_activity |
| 5 | `007_v0.10_pg.sql` | PostgreSQL | CHECKs a v0.10 (rationale/rationale_for/provenance), GIN jsonb_ops en beliefs, idx sessions, schema_migrations. Idempotent |
| 6 | `008_v0.11_pg.sql` | PostgreSQL | FTS config 'ginapse' (unaccent + english_stem, weights A/B/C, no type); rebuilds search_vec ONLY if needed (filenode-stable on re-run). Idempotent |
| 7 | `009_v0.12_pg.sql` | PostgreSQL | idx_search_log_created (retention purge commented, run from cron). Idempotent |

Notes:
- schema_migrations only records 007+; a runner adopting it must seed the
  earlier files as already applied, or it will re-run 005 (which overwrites
  manual relation edits).
- GIN on beliefs uses jsonb_ops (supports both `?` and `@>`); jsonb_path_ops
  is ~2.4x smaller but only supports `@>`.

Do NOT move these back into `migrations/` unless `wrangler.jsonc` `migrations_dir`
is changed to a SQLite-only subdirectory.
