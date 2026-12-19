# SDD-023 — Backlog Go (`go/`): qué queda por implementar

Fecha: 2026-11-22. Estado base: tag `v0.7-go`, paridad **32/32** (ambos targets),
29/29 herramientas MCP, suite 11/11 paquetes, Fases 0–7 completas.
TS está congelado post-paridad; features nuevas son Go-only.

## 1. Paridad lograda (referencia, no trabajo pendiente)

- Contrato paridad: `pnpm parity check --target go --bin go/bin/ginapse` → 32/32.
- MCP: 29/29 tools (`go/internal/mcp/tools.go` ≡ `src/mcp/tools.ts`).
- Core: todos los módulos TS portados (mapeo de nombres: `graph-retrieval`→`graph.go`,
  `hierarchical`→`topology.go`, `relation-service`→`relations.go`, `saliency`/`deduplication`/
  `reranking`→dentro de `hybrid.go`/`saliency.go`/`dedup.go`, `privacy`→`util.go:StripPrivate`,
  `working-memory`→`internal/workingmem`, `project-pack`→`compact`/`export`).
- CLI: `search stats decay doctor compact sync navigate enrich eval decide version mcp serve`.
- Go-only ya hecho: `internal/eval` (Fase 6), `internal/decision` + `decide` (Fase 7),
  `go/scripts/start.sh`, `make release` (5 binarios estáticos en `dist/`).

## 2. Entrypoints TS sin equivalente Go — PARCIAL (Fases 8–9 hechas)

| TS entrypoint | Estado Go | Notas |
|---|---|---|
| `self-hosted.ts` (Postgres + Qdrant) | ✅ `GINAPSE_BACKEND=selfhosted` | `internal/store/postgres.go` + `internal/vector/qdrant.go`; compose `docker/docker-compose.selfhosted.yml` (añadido — faltaba, era el drift) |
| `clickhouse.ts` / `clickhouse-tei.ts` | ✅ `GINAPSE_BACKEND=clickhouse[-tei]` | `internal/clickhouse` (Store+Vectors vía HTTP API, parámetros bindeados `{name:Type}`); `EnsureSchema` crea DB + tablas base + columnas compat + vista `weak_observations` idempotente (el initdb del compose corre en `default` y su MV con `FINAL` falla en CH ≥24). Sin índice ANN (`usearch` eliminado en CH 24.10; `vector_similarity` es experimental) — búsqueda por `cosineDistance` exacto. Verificado contra CH real vía compose (integración `GINAPSE_TEST_CH_URL` verde) + TEI real (bge-base-en-v1.5, 768d) con E2E CLI; healthcheck compose corregido a `127.0.0.1` (IPv6 rompía `localhost`) |
| `hybrid.ts` (ClickHouse + ScyllaDB) | ❌ no portado | ScyllaStore (304 líneas TS) pendiente; comp compose `single-dc.yml` ya corregido (rutas de migraciones) |
| `worker.ts` / `mcp-do.ts` | ⛔ N/A por diseño | Cloudflare Workers + DO siguen en TS |
| `hono/` REST (23 rutas) | ⚠️ parcial | Go `internal/httpapi` expone 12 rutas `mem_*`; faltan ~11 |

## 3. Deuda técnica explícita

- ~~`internal/core/lifecycle.go:63` — relation decay pass~~ ✅ Fase 25: implementado en `RunDecayJob` (factor 0.99/job, floor 0.01, campo `relations_decayed` en el resultado; test `TestRunDecayJobDecaysRelations`). TS sigue con su TODO (congelado).
- ~~`internal/mcp/server.go:45` — `panic(err)`~~ ✅ Fase 25: `NewServer` devuelve `(*mcp.Server, error)`; `mustMarshalSchema`→`marshalSchema` sin panic; `main.go` y `httpapi` propagan (log + exit(1) en arranque).
- Cobertura: `src/entrypoints/**` y adapters cloudflare excluidos por diseño; en Go los entrypoints CLI quedan cubiertos solo vía paridad, no tests unitarios directos.

## 4. Fase 7 — decision engine: integración pendiente (intencional)

Solo existe la superficie explícita `ginapse decide`. Los 5 puntos de integración del plan
**no** están cableados (guardarraíl: Jev nunca en critical path):

1. Clasificación de intent (sustituir regex de `intent.go`).
2. Re-ranking de candidatos del hybrid.
3. Detección de relaciones `mem_related`.
4. Decisiones consolidation/dedup (supersession/merge).
5. Clasificación type/privacy en ingest (`mem_save`).

Gate para promover Jev a default en cualquier flujo: comparativa medible R@k/P@k
con/sin gate usando `internal/eval` (harness ya existe). Hasta entonces: opt-in permanente.

## 5. Roadmap post-paridad sugerido (orden)

1. ~~Backends externos~~ ✅ Fases 8–9: Postgres+Qdrant y ClickHouse(+TEI) hechos.
   ✅ Fase 10: DuckDB embebido (`GINAPSE_BACKEND=duckdb[-tei]`, build `-tags duckdb`,
   archivo en `$DUCKDB_PATH` o `<dir-binario>/data/ginapse.duckdb`; store+vectores DOUBLE[]
   en un archivo, FTS por LIKE tokenizado).
   ✅ Fase 11: cache de decisiones LLM (`internal/llmcache`, sidecar JSON
   `~<dir-binario>/data/llm_cache.json`, modos off|hash|semantic vía `GINAPSE_LLM_CACHE*`,
   envuelve cualquier engine; guardrail session/redacted nunca se cachea) +
   engine HTTP genérico `GINAPSE_DECISIONS=http` (`GINAPSE_DECIDE_URL/KEY/PATH`,
   contrato `/v1/decide`) como alternativa a jev.
   ✅ Default backend `duckdb` (scan O(n) en vectores; migrar a `clickhouse-tei`
   con HNSW al pasar ~100k vectores — ver nota en go/README.md).
   TEI solo si TEI_URL; TEI default port 8090,
   tokenizer cache en <bin>/data vía GO_TOKENIZER en scripts/run.sh);
   chdb pasa a opcional: requiere AVX2,
   `buildRuntime` falla con error claro antes del SIGILL; `scripts/build.sh`
   compila con `-tags duckdb` por defecto).
2. Completar REST hono faltante en `internal/httpapi` (barato, cierra superficie pública).
3. ~~Fix `panic` en `mcp/server.go` + relation decay pass~~ ✅ Fase 25.
4. Hybrid ClickHouse+ScyllaDB (`single-dc.yml`) — solo si hay despliegue real que lo pida.
5. Integración del decision engine en 1–2 puntos (empezar por classify_ingest, el de
   menor riesgo) con gate de eval R@k/P@k antes de tocar re-ranking.

## 5b. Benchmark LoCoMo (Fase 25) ✅ harness + CI
- `go/internal/eval/locomo.go`: `LoadLoCoMo` / `IngestLoCoMo` (turnos con ID
  `<sample>_<dia_id>`, embeddings reales vía embedder, ingest paralelo ×8) /
  `RunLoCoMo` → R@1/R@50/R@200/MRR/P@50 sobre `EvaluateRetrieval` (mismo hybrid
  que `mem_search`). CLI: `ginapse eval-locomo --data locomo10.json [--samples N] [--skip N] [--k 200]`.
- Fix durante el bench: `internal/clickhouse` — `hasToken` fallaba con needles
  con separadores (puntuación unicode); ahora los términos se limpian a
  letras/números.
- Ingest 100% nativo: `IngestLoCoMo` usa `MemSave` (topic_key
  `session_N/dia_id` → room = session_N vía BuildRoom, embed+index incluidos);
  el evidence `D1:3` se traduce al ID que asigna el core (map dia_id→ID, o
  `FindByTopicKey` con `--skip-ingest`). Nada de lógica propia de búsqueda.
- Fixes durante el bench: cliente TEI timeout 30s→120s; términos FTS de CH
  sanitizados (hasToken rompía con puntuación unicode).
- Resultados: CI (10 muestras, CH+TEI bge-base, N=1982): R@1 24.6%, R@50 64.7%,
  R@200 65.5%, MRR 0.331, P@50 1.6%.
- **Caída 64.7%→53% aislada (2026-12-10)**: no era HNSW ni BFloat16 (scan
  exacto BFloat16 = HNSW BFloat16 = HNSW Float32 ≈ 53%); era el scheduler async:
  MemSave embedifica vía `scheduler.Schedule`, y bajo carga TEI los embeds
  fallaban (timeout) sin reintento → solo 109/1451 obs con vector. Fix:
  `GINAPSE_SCHED=inline` (sched.InlineScheduler) en el bench → embed síncrono,
  ~99% cobertura. Verificado local: 246/248 vectores con inline vs 109/1451 async.
- CI con inline (samples=3, k=200, N=494, 1451 turnos, ~24 min): ann=1 (HNSW)
  R@1 25.9% / R@50 69.0% / MRR 0.340; ann=0 (scan exacto) R@50 68.8% / MRR 0.341
  → HNSW nativo ≈ scan exacto, queda como default. Supera al base histórico
  (64.7%/0.331 con ingest directo, N=1982). Límite del job CI: 1h30m → samples=3.
- Gap vs Engram (R@50 93%) cerrado en core (commits f9d1b7b, e98e21e): dos causas
  raíz — HybridV4 topeaba candidatos en 20/20/30 fijos aunque k=200 (ahora escala
  topK con limit), y no había episodios consolidados por room buscables. Fix:
  `MemConsolidateEpisodes(project)` crea obs tipo `episode` (topic_key
  `room/episode`, upsert con skip si content igual) vía MemSave → entran al índice
  vectorial; `EvaluateRetrieval` expande episodio recuperado con los turnos de su
  room (hits por ID único). Episodio global por proyecto probado y descartado
  (baja R@50 en CI 84.2%→79.7%: desplaza turnos del top-50).
- CI final (samples=3, k=200, rerank=1, ann=0, N=494, 1451 turnos, run 48647288442,
  ~18 min): **R@1 25.1% / R@50 84.2% / R@200 98.1% / MRR 0.352** vs 69.0%/0.340
  previo. ann=1 da 74.9–84.2% (varianza HNSW) → ann=0 (scan exacto) recomendado
  para el bench. Local (N=301, datos parciales): R@50 85.8% / R@200 99.8%.
- **Semántica multi-nivel (commit 2c23f22, 00ba599)**: HybridV4 antes solo
  consultaba el índice `drawer`; los niveles `room` y `root` ya se indexaban por
  obs pero no se usaban. Ahora se consultan drawer+room+root (RRF interno) y el
  rerank reordena top-k completo vía `GINAPSE_RERANK_TOPN` (default 50). CI
  (k=200, rerank=1, ann=0, run 48674883814): **R@50 87.4% / R@200 98.3% /
  MRR 0.332**. k=300 baja a 84.5% → k=200 es el sweet spot. Local multi-nivel
  (N=301): R@50 95.9%. Queda ~5.6 puntos vs Engram 93%; el límite es ranking
  top-50 tras rerank, no recall (R@200 98%).
- **Negativos probados en CI (k=200, rerank=1, ann=0, N=494)**: rerank top-40
  → R@50 83.0% (48684580481); nivel wing → 79.0% (48688778956); centralityBoost
  activo → 85.2% (48692353083); bge-large-en-v1.5 1024d → 80.6% MRR 0.380
  (48696934690); bge-m3 no arranca en TEI cpu-1.7.4 (sin model.onnx); k=300 →
  84.5% (48677325569). Ganadora: multi-nivel drawer+room+root + rerank top-k +
  bge-base 768d = 87.4%.
- **Señal de grafo BFS (depth 2 desde top-3 anchors, peso 0.10)**: probada y
  revertida — R@50 87.4%→77.5% (run 48738417861); las relations del bench son
  ruido para LoCoMo.
- **Backend DuckDB comparado en CI** (`backend=duckdb-tei`, mismo core):
  45.7% → 75.8% → 75.6% R@50 (runs 48747400947, 48752152170, 48758837379).
  Tres bugs reales del backend duckdb corregidos en el proceso: ignoraba
  `GINAPSE_SCHED=inline` (eval corría sin vectores), chk_type sin 'episode',
  y `GetAll(limit=0)` devolvía 0 filas (LIMIT 0). Con todo corregido DuckDB
  queda 12 puntos por debajo de ClickHouse (75.6% vs 87.4%, R@200 90.2% vs
  98.3%). Conclusión: quedarse en ClickHouse; BM25 real vía ext fts de DuckDB
  sería la palanca si se insiste en DuckDB.
- CI: `.github/workflows/bench-locomo.yml` (workflow_dispatch) — levanta
  ClickHouse 25.8 + TEI (bge-base-en-v1.5) como services, descarga
  `locomo10.json`, corre el benchmark y sube el JSON como artifact
  `locomo-report`. Local en CPU el ingest tarda ~13 min/muestra (TEI tarda
  ~12 s por batch con textos largos) → el workflow es la vía recomendada.
- Microbenchmarks Go: `go/internal/core/bench_test.go` (Search FTS/all,
  MemSearchFlat, HybridV4, RunDecayJob, MemSave, EvaluateRetrieval).

## 5c. Reranker cross-encoder en el hybrid (post-RRF, en Go) ✅
- Puerto `core.Reranker` (`Rerank(query, docs) → scores`) en `ports.go`.
- `HybridV4` reordena el top-N (default 50) tras el RRF y marca `rerank` en
  Sources. ClickHouse no participa (no tiene rerank cross-encoder vía SQL:
  `aiSimilarity` es coseno, `vector_search_with_rescoring` es del índice ANN).
- Adapter: `TEI.Rerank` → `POST {TEI_RERANK_URL}/rerank` (modelo reranker
  aparte, p. ej. bge-reranker-base; TEI sirve un modelo por instancia).
- Activación: `GINAPSE_RERANK=1` + embedder que implemente `Reranker`
  (`cmd/ginapse/main.go` hace type-assert y `SetReranker`).
- Nota (2026-12-09): ClickHouse 26.4+ tiene 8 funciones AI en beta
  (`aiGenerate/aiClassify/aiExtract/aiTranslate/aiFilter/aiRedact/aiEmbed/aiSimilarity`),
  pero **ninguna es rerank cross-encoder** (`aiSimilarity` = coseno texto↔texto),
  no están en ClickHouse Cloud y nuestra versión es 25.8 → no aplican. El rerank
  se queda en Go vía TEI `/rerank`.
- Test `TestHybridV4Rerank` (stub reranker reordena top-N). Workflow
  `bench-locomo.yml` levanta segundo TEI (bge-reranker-base :8092) y corre el
  bench con `GINAPSE_RERANK=1`.

## 5d. Índice vectorial HNSW nativo de ClickHouse 25.8 ✅
- `vector_similarity('hnsw', 'cosineDistance', dims)` en cada `vectors_<level>`
  cuando `CLICKHOUSE_VECTOR_DIMS` (default 768) > 0 (`ensureANNIndexes` en
  `internal/clickhouse/store.go`). Si el índice existe con otras dims (cambió
  el embedder) se dropea y recrea. `system.indexes` no existe en 25.8 → se
  lee `system.tables.create_table_query`.
- `queryVector` con índice: `ORDER BY cosineDistance(vector, ref) ASC LIMIT k`
  sin GROUP BY (el índice no aplica con agregación) + dedup en Go; CH aplica
  rescoring por defecto. Sin índice: scan exacto con `argMax(score, updated_at)`.
- Verificado en CH 25.8.33.6 local: índice creado (768d) y `EXPLAIN indexes=1`
  muestra `vector_similarity GRANULARITY`. Workflow bench-locomo exporta
  `CLICKHOUSE_VECTOR_DIMS=768`.

## 5e. Vector binario en queries CH (sin parseo de texto) ✅
- `vectorLiteral` envía el embedding como hex de float32 LE y CH lo
  reinterpreta: `reinterpret(unhex({vec:String}), 'Array(Float32)')` — con 768
  dims evita parsear ~5KB de texto por query. `HexString` como tipo de param
  no existe en CH 25.8 → param `String`. Verificado en 25.8.33.6: el índice
  HNSW sigue aplicándose (`EXPLAIN indexes=1` → `vector_similarity`).
- BFloat16 descartado con datos (ver 5f): pierde recall, no gana.

## 5f. Vectores BFloat16 en CH ❌ revertido (2026-12-10, datos CI)
- Probado en CI LoCoMo (samples=10, k=200): run 48419222091 con `ann=0`
  (scan exacto + BFloat16) dio R@50 52.66% / MRR 0.0981 vs base Float32
  scan exacto R@50 64.69% / MRR 0.3305 — la pérdida es de BFloat16, no del
  índice HNSW (HNSW+BFloat16 dio 53.19%/0.0930, igual al scan exacto).
- Revertido a `Array(Float32)` (commit c468501): `vectorLiteral` envía
  float32 LE 4 bytes, DDL `Array(Float32)`, detección de tipo viejo dropea
  tablas BFloat16 en dev. Suite local verde + integración CH OK.

## 5g. BM25 real en señal léxica (Okapi) ✅ (2026-12-19, commit 2b45952)
- Okapi BM25 implementado en Go sobre stats por proyecto en ClickHouse:
  - IDF plus-one: `log1p((N-df+0.5)/(df+0.5))` (siempre >= 0), k1=1.2, b=0.75.
  - Tokenizador con paridad `splitByNonAlpha`+`lowerUTF8` (Unicode lowercase, mismo
    split que CH); test de paridad PASS.
  - Stats en `fts_docs(project, doc_id, doc_len)` y `fts_postings(project, term,
    doc_id, tf)`; `EnsureSchema` backfillea desde `observations` (idempotente, skip si
    `count(fts_docs) >= count(observations)`); verificado en CI local (818 obs:
    818 docs, 28712 postings; re-run skip en ~1.7s).
  - Documento BM25 = `title + " " + content` (mismo criterio que FTS nativo CH).
  - Hooks `Store: Save / update (sólo title|content) / Delete` mantienen stats; `updateState`
    no las toca. Deletes vía lightweight `DELETE FROM <t> WHERE ...`.
  - Candidatos propios (no intersección con resultados vectoriales): `RankBM25` trae
    términos con df > 0.9·N descartados, términos duplicados de la query deduplicados,
    puntúa en Go todos los matches hasta tope implícito.
  - Señal al hybrid vía max-normalization a (0,1] y escala `/(rrfK+1)` para conservar
    semántica de `GINAPSE_W_FTS` (default 0.30); candidatos BM25 se suman a `allIDs` y
    se hidratan vía `GetBatch`. Stores sin `LexicalRanker` conservan path FTS→RRF.
  - Error en BM25 → error en la pipeline (sin fallback silencioso).
- Interfaz `LexicalRanker` en `internal/core/ports.go`; scoring en
  `internal/clickhouse/fts.go` (`RankBM25`); BM25 puro en `internal/core/bm25.go`.
- Validación numérica vs referencia (`rank_bm25` con IDF plus-one, queries
  deduplicadas): overlap@1/5/10/20 = 1.0/1.0/1.0/0.997, max diff relativo ~5e-16.
  Divergencia vs `rank_bm25` stock documentada: stock usa IDF crudo y cuenta términos
  duplicados → overlap@1=1.0, @5=0.946, @10=0.922, @20=0.915, Spearman 0.851.
  Validación local sobre corpus LoCoMo reducido (818 obs, 303/1986 queries rankeables).
- Bench LoCoMo completo (samples=3, k=200, rerank=1, ann=0, n=494), commit 2b45952 —
  runs CI 50356371764 / 50356380268 (2026-12-19):
  - w_fts=0.30 → R@1 31.6 / R@50 82.3 / R@200 95.6 / MRR 0.435
  - w_fts=0.45 → R@1 35.6 / R@50 86.0 / R@200 96.7 / MRR 0.472
  - Baselines pre-BM25 (FTS binario RRF): w_fts=0.30 → R@50 86.2 / R@200 98.1 / MRR 0.342;
    w_fts=0 → R@50 74.8 / R@200 90.8 / MRR 0.194.
  - 0.45 domina 0.30 en las cuatro métricas; MRR +0.13 vs baseline pre-BM25.
  - Decisión de default (0.30 → 0.45) pendiente de confirmación de usuario.
## 6. No es trabajo pendiente

- `worker.ts`, `mcp-do.ts`, wrangler deploy: permanecen en TS (Cloudflare es target TS).
- Migraciones compartidas `migrations/` y schema embebido: congelados (`make schema-check`).
- `GINAPSE_VECTORS=file` (FileStore legacy): soportado como fallback, no se extiende.
