# Investigación: motores de búsqueda vectorial/lexical para ginapse (dic 2026)

Objetivo: cerrar gap vs Engram (R@50 93% en LoCoMo). Bench propio: R@50 87.4% con
ClickHouse 25.8 + TEI bge-base-en-v1.5 (N=494, k=200, rerank=1, ann=0, run CI 48674883814).

## Resumen ejecutivo

| Motor | FTS/BM25 | Vectores ANN | Multi-vector (ColBERT) | Grafo (BFS) | Veredicto para ginapse |
|---|---|---|---|---|---|
| **ClickHouse 25.8 (actual)** | No nativo (FTS binario propio) | Sí (experimental) | No | No (BFS en Go) | **Ganador del bench: 87.4%** |
| ClickHouse 26.2+ | **Sí, índice invertido en producción** (`token_bm25`) | Sí | No | No | Candidato a upgrade |
| **DuckDB + ext fts** | **Sí, BM25 real** (`match_bm25`) | No maduro (vss experimental, brute-force) | Sí vía ARRAY | Sí vía recursive CTE | Probado: 75.6% (12 pts bajo CH) |
| Qdrant | Sparse vectors (SPLADE/BM25) nativo + hybrid | HNSW maduro | No nativo | No | Alternativa self-hosted (ya hay entrypoint) |
| pgvector/pgvectorscale | No | HNSW/DiskANN | No | No (pgsql recursivo sí) | Simple, sin lexical |
| LanceDB (local) | FTS nativo | ANN maduro | No | No | Ya usado en entrypoint local |
| Vespa | BM25 nativo + dense hybrid | Sí | No | Sí (graph en ranking) | Overkill para self-hosted |
| Elasticsearch/OpenSearch | BM25 nativo maduro | dense_vector kNN | No | No | Pesado, otro servicio |

## ClickHouse

- **25.8 (el que corre CI)**: sin BM25 ni sparse nativo. Nuestro FTS es score binario
  (match → peso fijo), no BM25 con gradación TF-IDF.
- **25.9 → 25.12 → 26.2 (mar 2026)**: índice invertido columnar — experimental 25.9,
  beta 25.12, **producción en 26.2** con función `token_bm25`. Upgrade de versión del
  contenedor daría BM25 real sin cambiar código de store salvo la query FTS.
- ANN vectorial: índice vector similarity experimental (HNSW-like); en el bench usamos
  scan exacto (`ann=0`, determinista).
- Sin ColBERT/MaxSim nativo; sin BFS nativo (el grafo vive en Go, `graph.go`).

## DuckDB (embebido, `-tags duckdb`)

Probado en CI con el mismo core (`backend=duckdb-tei`): **R@50 75.6% vs 87.4% de CH**
(runs 48747400947 → 48752152170 → 48758837379). Tres bugs reales corregidos en el proceso:

1. `cmd/ginapse/duckdb.go` ignoraba `GINAPSE_SCHED=inline` → eval sin vectores (45.7%).
2. `chk_type` del schema sin `'episode'` → episodios en 0.
3. `GetAll(project, 0)` → `LIMIT 0` → 0 filas → episodios en 0 de nuevo.

Capacidades (verificadas en docs oficiales dic 2026):

- **FTS real**: ext `fts` (autoload), `PRAGMA create_fts_index(...)` + `match_bm25(col, query)`
  con score BM25 continuo y stemmer. **No implementado en nuestro código** — nuestro FTS en
  duckdb es binario igual que en CH.
- **Multi-vector**: columnas `DOUBLE[]` + `list_cosine_similarity` (brute-force, sin ANN).
  ColBERT MaxSim se podría implementar en SQL con listas, pero O(n·m) sin índice.
- **Grafo**: recursive CTE (`WITH RECURSIVE`) con benchmark BFS propio en el repo de DuckDB.
  BFS semántico en Go probado y **revertido** (87.4% → 77.5%, run 48738417861).
- **vss ext**: HNSW experimental, no maduro para producción.

Conclusión: DuckDB pierde por vectores (brute-force sin ANN ni umbral fino), no por FTS.

## Otras herramientas

- **Qdrant**: sparse vectors (BM25/SPLADE) + dense + hybrid nativo en una query; HNSW maduro.
  Ya existe entrypoint `self-hosted` con Qdrant. Es el candidato más serio si queremos
  lexical+semántico nativo sin cambiar de stack self-hosted.
- **pgvector + pgvectorscale**: HNSW/DiskANN decentes, sin lexical. Sirve para el modo
  simple (Postgres), no para cerrar el gap.
- **LanceDB**: embebido local, FTS + ANN. Ya es el store del entrypoint local.
- **Vespa**: BM25 + dense + grafos en ranking, producción a escala; overkill para self-hosted.
- **Elasticsearch/OpenSearch**: BM25 maduro, dense kNN; otro servicio pesado que operar.

## ColBERT / late interaction (MaxSim)

Ningún motor columnar lo soporta nativo (ni CH 26.2 ni DuckDB). Se implementa como
multi-vector + MaxSim en el reranker (ya tenemos cross-encoder bge-reranker-base como
señal de rerank). Bench: rerank top-200 ayuda (87.4% con rerank vs 82.2% sin), top-40
empeora (83.0%).

## Recomendación (orden de palancas)

1. **Upgrade ClickHouse 25.8 → 26.2** en CI y usar `token_bm25` en la señal FTS
   (de binaria a BM25 continuo, peso 0.30 en HybridV4). Coste: cambiar tag del contenedor
   + query FTS. Es la palanca más barata con potencial real.
2. Si eso no basta: **Qdrant sparse (BM25) + dense hybrid** en entrypoint self-hosted,
   comparar contra CH 26.2.
3. DuckDB solo si se implementa `match_bm25` vía ext fts **y** se cierra primero la brecha
   de vectores (parity test duckdb vs CH sobre el mismo set de vectores).
4. ColBERT/MaxSim como reranker multi-vector: último recurso, coste de cómputo alto en CPU.

## Fuentes

- DuckDB FTS ext: https://duckdb.org/docs/stable/core_extensions/full_text_search
- DuckDB vss ext: https://duckdb.org/docs/extensions/vss
- DuckDB list functions (`list_cosine_similarity`): https://duckdb.org/docs/stable/sql/functions/list
- DuckDB recursive CTE BFS benchmark: https://github.com/duckdb/duckdb/blob/main/benchmark/recursive_cte/queries/performance/bfs.sql
- ClickHouse FTS índice invertido (prod en 26.2): https://clickhouse.com/blog/clickhouse-full-text-search , changelog 26.2
- Qdrant sparse/hybrid: https://qdrant.tech/documentation/search/text-search/sparse-vector-search/
- LanceDB search: https://docs.lancedb.com/search
- Vespa vs Elasticsearch: https://vespa.ai/elasticsearch-alternative
- ColBERT/MaxSim: https://github.com/stanford-futuredata/ColBERT
