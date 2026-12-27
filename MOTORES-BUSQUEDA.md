# Investigación: motores de búsqueda vectorial/lexical para ginapse (dic 2026)

Objetivo: cerrar gap vs Engram (R@50 93% en LoCoMo). Bench propio: R@50 87.4% con
ClickHouse 25.8 + TEI bge-base-en-v1.5 (N=494, k=200, rerank=1, ann=0, run CI 48674883814).

## Resumen ejecutivo

| Motor | FTS/BM25 | Vectores ANN | Multi-vector (ColBERT) | Grafo (BFS) | Veredicto para ginapse |
|---|---|---|---|---|---|
| **ClickHouse 26.2 (actual)** | BM25 Okapi en Go sobre `fts_postings` (índice invertido propio); `text` GA retirado por no cableado | Sí | No | No | En uso |
| ClickHouse 26.2+ | Índice `text` invertido (filtra, no puntúa); sin `token_bm25` | Sí | No | No | Retirado: `HybridV4` usa `RankBM25`, nunca consulta `hasAnyTokens` |
| **DuckDB + ext fts** | **Sí, BM25 real** (`match_bm25`) | No maduro (vss experimental, brute-force) | Sí vía ARRAY | Sí vía recursive CTE | Probado: 75.6% (12 pts bajo CH) |
| Qdrant | Sparse vectors (SPLADE/BM25) nativo + hybrid | HNSW maduro | No nativo | No | Alternativa self-hosted (ya hay entrypoint) |
| pgvector/pgvectorscale | No | HNSW/DiskANN | No | No (pgsql recursivo sí) | Simple, sin lexical |
| LanceDB (local) | FTS nativo | ANN maduro | No | No | Ya usado en entrypoint local |
| Vespa | BM25 nativo + dense hybrid | Sí | No | Sí (graph en ranking) | Overkill para self-hosted |
| Elasticsearch/OpenSearch | BM25 nativo maduro | dense_vector kNN | No | No | Pesado, otro servicio |

## ClickHouse

- **25.8 (CI hasta dic 2026)**: sin índice invertido nativo. Nuestro FTS es score binario
  (match → peso fijo), no BM25 con gradación TF-IDF.
- **25.9 → 25.12 → 26.2 (mar 2026)**: índice invertido columnar — experimental 25.9,
  beta 25.12, **GA en 26.2**. PERO: solo **filtra**, no puntúa. `hasToken`/`hasAnyTokens`/
  `hasAllTokens`/`hasPhrase` devuelven `UInt8` 0/1; el post GA dice textualmente que el
  text index "is not a relevance engine". **No hay `token_bm25` en 26.2.**
- **2026-12-19 — BM25 real ya implementado en Go** (no SQL manual): stats por
  proyecto en `fts_docs(project, doc_id, doc_len)` y `fts_postings(project, term,
  doc_id, tf)`; `EnsureSchema` backfillea desde `observations` (idempotente, skip si
  `count(fts_docs) >= count(observations)`). Scoring en `internal/clickhouse/fts.go`
  (`RankBM25`): Okapi BM25 (k1=1.2, b=0.75) con IDF +1
  (`log1p((N-df+0.5)/(df+0.5))`, siempre >= 0), términos con df > 0.9·N descartados,
  términos duplicados de la query deduplicados. Tokenizador con paridad
  `splitByNonAlpha`+`lowerUTF8`. Señal alimenta hybrid vía max-normalization a
  (0,1] y se escala por `1/(rrfK+1)` para conservar semántica de `GINAPSE_W_FTS`
  (default 0.30). Validado vs referencia (`rank_bm25` con IDF plus-one): overlap@1/5/10/20
  = 1.0/1.0/0.98/0.98, max diff relativo ~5e-16. Divergencia con `rank_bm25` stock
  documentada: stock usa IDF crudo `log((N-df+0.5)/(df+0.5))` y cuenta términos
  duplicados de la query; overlap medido 0.84-0.88. PR #117519 sigue abierto en CH;
  la implementación Go es independiente.
- **BM25 nativo de CH**: PR #117519 añade función `bm25([k1, b])` detrás de
  `allow_experimental_text_index_scoring` (draft #125775 guarda estadísticas por parte:
  nº docs, longitud media, document frequency), apuntando a ~26.11. Si llega, se
  evaluaría reemplazar/complementar el scoring Go; hasta entonces no hay función nativa.
  `hasAnyTokens` sigue siendo solo filtro; la fórmula la aplicamos en Go.
- Los índices `text` de 26.2 se añadieron en `d18e5bc` pero **nunca se
  consultaron**: `HybridV4` (`core/hybrid.go:55-83`) usa `RankBM25` sobre
  `fts_docs`/`fts_postings` y salta `Store.Search` (verificado con
  `system.query_log`: 0 consultas con `hasAnyTokens` en un bench completo).
  Se retiraron en el commit siguiente; el índice invertido que sí se usa es
  `fts_postings`, ordenado por `(project, term, doc_id)` y consultado en una
  sola query `term IN (...)` por búsqueda. Cuando 26.11+ traiga `bm25()`
  nativo, evaluar migración (control total hoy está en Go).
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
- **DuckIR (`GINAPSE_DUCKDB_DUCKIR=1`)**: migrado a `duckdb-go/v2 v2.20001.0`
  (DuckDB **2.0.1**, requisito mínimo de la extensión de comunidad `duckir`).
  Con el flag activo se crea `vectors_duckir` con `FLOAT[d]` fijo + índice
  `DUCKIR_VSS (vec) WITH (metric='cosine', quantization='u8')`, y las queries
  usan `ORDER BY array_cosine_distance(vec, ?::FLOAT[d]) ASC LIMIT k`. Si la
  extensión no carga (sin red / sin AVX2), cae gracefulmente a `DOUBLE[]` +
  scan exacto. Pendiente: validar el bench en host con AVX2.
- **Alternativa chDB (`GINAPSE_BACKEND=chdb-tei`)**: chDB embebido reutiliza
  el mismo `clickhouse.Store` (RankBM25 Go + `w_fts=0.45`), con TEI 768 d y
  sin servidor ClickHouse; requiere AVX2. Útil como respaldo si `duckir` no
  está disponible para la plataforma. Ver `docs/setup.md` sección C.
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

**Alineación de metodología (C4)**: el `N=1536` de Engram son las categorías
1–4 con evidencia de `locomo10.json` (282+321+92+841 = 1536); la categoría 5
son 446 preguntas adversariales (`adversarial_answer`, sin respuesta) que
nuestro `eval-locomo` incluía (1982 con evidencia). `--exclude-adversarial`
alinea el benchmark con Engram. **Resultado inesperado** (`samples=3`, N=382):
R@50 **0,8017** / R@200 0,9817 / MRR 0,4518 — al quitar adversariales R@50
**baja** 4,05 pp frente a A (0,8422): esas preguntas eran más fáciles de
recuperar y elevaban la media. El gap real con Engram (0,9329) sobre el mismo
tipo de preguntas es de **13,12 pp** en R@50 y **9,09 pts** en MRR, aunque en
R@200 vamos ligeramente por delante (0,9817 vs 0,9759): el problema está en
el **ordenamiento del top-50**, no en encontrar la evidencia en la cola.

Ningún motor columnar lo soporta nativo (ni CH 26.2 ni DuckDB). Se implementa como
multi-vector + MaxSim en el reranker (ya tenemos cross-encoder bge-reranker-base como
señal de rerank). Bench: rerank top-200 ayuda (87.4% con rerank vs 82.2% sin), top-40
empeora (83.0%).

## Recomendación (orden de palancas)

1. ✅ **BM25 real en Go** (2026-12-19, commit 2b45952): Okapi BM25 (k1=1.2, b=0.75, IDF +1)
   sobre stats por proyecto (`fts_docs`/`fts_postings`), integrado en HybridV4 vía
   `LexicalRanker` + max-normalization `/(rrfK+1)`. `RankBM25` consulta `fts_postings`
   en una sola query `term IN (...)` (índice invertido `ORDER BY (project, term, doc_id)`).
   Bench CI (n=494, samples=3): w_fts=0.30 → R@50 82.3 / R@200 95.6 / MRR 0.435;
   w_fts=0.45 → R@50 86.0 / R@200 96.7 / MRR 0.472.
   Bench host TEI nativo float32 (n=494, desde BD limpia): w_fts=0.30 → R@50 82,70 /
   R@200 97,67 / MRR 0,4261; **w_fts=0.45 → R@50 84,22 / R@200 98,21 / MRR 0,4700**;
   w_fts=0.45 + rerank top-200 (`bge-reranker-base` float32) → R@50 82,39 / R@200 98,21 /
   MRR 0,4549 (**el reranker empeora en este stack**; el +5,2 pp de CI era con TEI int8).
   **Decisión**: default `GINAPSE_W_FTS=0.45` (commit siguiente). El gap de ~9 pp con
   Engram (93,29 % R@50) no se cierra con tuning ni rerank: exige mejor consolidación.
   Esperar a 26.11+ sigue siendo opción a evaluar cuando llegue `bm25()` nativo.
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
- Verificación dic 2026: CH 26.2 text index GA es solo filtrado (no relevancia);
  BM25 scoring en PR #117519 (flag experimental, ~26.11): https://quanglee.dev/blog/clickhouse-vector-search
  , https://github.com/ClickHouse/ClickHouse/pull/117519 , issue #92097
- ClickHouse FTS índice invertido (prod en 26.2): https://clickhouse.com/blog/clickhouse-full-text-search , changelog 26.2
- Qdrant sparse/hybrid: https://qdrant.tech/documentation/search/text-search/sparse-vector-search/
- LanceDB search: https://docs.lancedb.com/search
- Vespa vs Elasticsearch: https://vespa.ai/elasticsearch-alternative
- ColBERT/MaxSim: https://github.com/stanford-futuredata/ColBERT
