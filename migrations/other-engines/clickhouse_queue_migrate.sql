-- clickhouse_queue_migrate.sql — UNA SOLA VEZ, con los workers de embeddings PARADOS.
--
-- Cambia la clave de embedding_queue de (status, obs_id, level) a (obs_id, level)
-- conservando el último estado de cada (obs_id, level), de modo que el trabajo
-- pendiente sobrevive.
--
-- Por qué no está dentro de clickhouse.sql: copiar y hacer EXCHANGE en cada
-- arranque pierde cualquier fila que un worker escriba entre la copia y el
-- intercambio (probado: una fila pendiente escrita en esa ventana desaparece).
-- Con los workers parados no hay ventana.
--
--   clickhouse-client --database ginapse --multiquery < clickhouse_queue_migrate.sql
--   clickhouse-client --database ginapse --multiquery < clickhouse.sql
--
-- Si dos filas de un mismo (obs_id, level) tienen el mismo updated_at, argMax
-- elige una de forma arbitraria: la app debe fijar updated_at en cada escritura.

DROP TABLE IF EXISTS embedding_queue_v2;

CREATE TABLE embedding_queue_v2
(
    obs_id       String,
    content_hash String,
    level        LowCardinality(String),
    status       LowCardinality(String) DEFAULT 'pending',
    attempts     UInt32   DEFAULT 0,
    queued_at    Int64    CODEC(DoubleDelta, ZSTD(1)),
    updated_at   Int64    DEFAULT 0 CODEC(DoubleDelta, ZSTD(1))
)
ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (obs_id, level);

INSERT INTO embedding_queue_v2 (obs_id, content_hash, level, status, attempts, queued_at, updated_at)
SELECT obs_id,
       argMax(content_hash, updated_at),
       level,
       argMax(status, updated_at),
       argMax(attempts, updated_at),
       min(queued_at),
       max(updated_at)
FROM embedding_queue
GROUP BY obs_id, level;

EXCHANGE TABLES embedding_queue AND embedding_queue_v2;
DROP TABLE embedding_queue_v2;
