# Non-D1 migrations

This directory holds SQL migrations for engines OTHER than Cloudflare D1 / SQLite.

`wrangler d1 migrations apply` globs every `*.sql` file in the configured
`migrations_dir` and executes them against D1's SQLite parser. ClickHouse and
PostgreSQL dialect files (e.g. `String` column types, UDFs) are rejected by D1
with `code: 7500 SQLITE_ERROR`.

To keep `pnpm run deploy` / `pnpm run setup:cf` working, these files live here,
OUTSIDE the directory wrangler reads.

| File | Engine |
|------|--------|
| `001_init_ch.sql` | ClickHouse |
| `002_tei_udf.sql` | ClickHouse (doc: embedding app-side/outbox; las UDFs SQL no pueden llamar a TEI) |
| `006_v0.6_session_keepalive_ch.sql` | ClickHouse |
| `007_v0.10_pg.sql` | PostgreSQL (CHECKs a v0.10, GIN en beliefs, índice sessions, schema_migrations; idempotente) |
| `004_v0.10_ch.sql` | ClickHouse (updated_at DEFAULT now64() en columnas versión; embedding_queue con ORDER BY (obs_id, level)) |
| `008_v0.11_pg.sql` | PostgreSQL (backfill 005 con WHERE extractor IS NULL; config FTS 'ginapse' unaccent+english con pesos A/B/C sin type) |
| `003_v0.9_ch.sql` | ClickHouse (weak_observations = predicado v0.3 de PG; DROP VIEW falla si era MV, ver cabecera) |
| `001_init_pg.sql` | PostgreSQL |
| `002_v0.3_pg.sql` | PostgreSQL |
| `005_v0.5_edge_provenance_pg.sql` | PostgreSQL |
| `006_v0.6_session_keepalive_pg.sql` | PostgreSQL |

Do NOT move these back into `migrations/` unless `wrangler.jsonc` `migrations_dir`
is changed to a SQLite-only subdirectory.
