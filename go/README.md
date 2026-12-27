# ginapse-go

Versión Go del servidor de memoria (`ginapse-cf` en TypeScript se **congela** cuando esto alcance paridad).

Estado actual: **Fases 1–4 — paridad 32/32 GREEN** (`pnpm parity check
--target go` pasa contra `tests/parity/fixtures/expected.json`, bugs de la
referencia TS incluidos). MCP stdio con los 29 tools registrados. Fase 2
completa: embeddings semánticos reales **in-process** (FastEmbed/ONNX,
BGE-small-en-v1.5 384d — sin Ollama ni ningún daemon externo) y vector store
**HNSW puro Go sobre SQLite** (misma DB que las observaciones, sin fichero
aparte). Fase 3 completa: `serve` HTTP (REST `/api/*` + MCP SSE `/mcp` +
`/health`, net/http stdlib, auth por bearer token). Fase 4 completa: ciclo de
vida — decay Ebbinghaus (`/api/decay`), session keep-alive
(`/api/sessions/keep-alive`), compaction de proyecto/sesión con extracción de
memorias, `mem_session_end` en forma objeto (compress) y working memory
in-memory (`internal/workingmem`); CLI subcomandos + sync (Fase 5) y la
capa cognitiva v0.5 completas: ProjectTopology (PageRank room-level con
fallback por frecuencia, hubs/orphans/gaps, clusters de contradicción,
topic evolution + stale beliefs), MemoryNavigator (questions estructurales
free-text) y GraphEnrichmentPipeline (rescore de relaciones INFERRED,
extracción retroactiva de rationale, re-embed con detección de drift).
Pendiente: eval + release (Fase 6).

## Layout previsto

```
go/
├── cmd/ginapse/       # entrypoint del binario (mcp / serve / …)
├── internal/
│   ├── core/          # port de src/core/* (IStore, IVectorStore, IEmbedder, IScheduler)
│   ├── adapters/      # SQLiteStore, HNSW vector store, embedders (ollama/llama.cpp/onnx)
│   └── mcp/           # 20 tools, mismo wire protocol que src/mcp/*
└── Makefile           # build / test / lint
```

## Comandos

```bash
make build          # go build ./...
make bin/ginapse    # binario estático (CGO_ENABLED=0)
make test
make lint           # golangci-lint run (requiere golangci-lint en PATH)
```

### Subcomandos (Fase 5)

```bash
ginapse mcp                            # MCP stdio (default)
ginapse serve                          # HTTP REST + MCP-over-SSE
ginapse search "query" [--project p] [--limit n] [--detail L1] [--flat]
ginapse stats [--project p]            # StoreStats como JSON
ginapse decay                          # RunDecayJob ahora (serve tiene el ticker)
ginapse doctor <project>               # informe de salud del proyecto
ginapse doctor <project> --fix         # re-embeda vectores con dims legacy (extensión Go)
ginapse compact <project> [--threshold n]  # pipeline de compactación (extensión Go)
ginapse sync [sync|push|pull|status]   # sync bidireccional con un peer cloud
ginapse navigate <project> "pregunta" [--target id] [--refresh]  # v0.5 navigator (extensión Go)
ginapse enrich <project> <rescore_relations|extract_rationale|refresh_topology|re_embed> [--rate n]  # v0.5 (extensión Go)
ginapse eval [project]                 # R@5/R@10 por estrategia (fts5/semantic/hybrid_v4)
ginapse version
```

Los subcomandos imprimen JS-JSON en stdout (el mismo writer que la
superficie MCP), así que son pipeables. `sync` es el port de
`src/sync/cli.ts`: `ENGRAM_CLOUD_URL` + `GINAPSE_TOKEN`, y `JSONVEC_URL`
selecciona la estrategia de vectores igual que TS (`shared-model` si está,
`re-embed` si no). El chunk `SyncChunk` es byte-compatible con los nodos
TS congelados (`node_id`/`obs_count`/`checksum` en `sync_manifest`).

Desviación documentada: el `node_id` se genera una vez y se persiste
(fila marcadora en `sync_manifest`); TS lo regenera en cada ejecución,
con lo que su `last_sync_at` siempre perdía (re-export completo en cada
push). El formato de intercambio no cambia.

`POST /api/compact` (extensión Go, como decay/keep-alive) ejecuta
`maybeCompact` por REST — TS nunca expuso un caller para
`ProjectCompaction`.

## Embeddings

Sin servidores externos. `GINAPSE_EMBEDDER` selecciona el backend:

| Valor | Backend | Dims |
|---|---|---|
| `fastembed` (default) | ONNX in-process, BGE-small-en-v1.5 (`fastembed-go`) | 384 |
| `ollama` | HTTP a Ollama local (opt-in, se mantiene por compatibilidad) | 256* |
| `hash` | proyección hash offline determinista | 256 |

\* el embedder Ollama del port usa proyección hash a 256d salvo round-trip HTTP
exitoso.

En el primer arranque, fastembed descarga el modelo (~127MB) desde HuggingFace
a `<dir-binario>/data/models/`. Requiere `libonnxruntime` (`apt install
libonnxruntime1.23` en Ubuntu; ruta detectable vía `GINAPSE_ONNX_PATH`). Si el
runtime o el modelo no están disponibles, degrada automáticamente al embedder
hash offline con un aviso en stderr — el binario sigue funcional sin red y sin
dependencias del sistema.

## Vector store (Fase 2)

Los vectores viven **dentro de la misma SQLite DB** que las observaciones
(tabla `vectors`, blobs float32 por nivel palace: root/wing/room/drawer). El
índice es **HNSW puro Go** (sin cgo) en memoria, reconstruido al abrir la DB;
parámetros M=16, M0=32, efConstruction=200. Clave del índice: (nivel, dims) —
los vectores de 256d heredados y los de 384d de fastembed conviven en índices
separados (cos entre dims distintas = 0, ya gestionado).

- Recall@10 medido: 1.00 (ef=200) sobre 2000 vectores aleatorios 384d;
  el ancho de haz de query se auto-ajusta a la dimensión (`efFor`).
- `GINAPSE_VECTORS=/ruta/vectors.json` fuerza el store legacy JSON (pre-Fase 2).
- Sin `GINAPSE_VECTORS`, si `~/.ginapse/vectors.json` existe y la tabla SQLite
  está vacía, se importa automáticamente una vez (migración).
- Postgres gestionado (p. ej. **tigerdata.com**, pgvector) es opción del modo
  self-hosted TS (`DATABASE_URL`), no del binario Go — ver `.env.example`.

## Backends (Go)

`GINAPSE_BACKEND` elige el almacenamiento (también `--backend` en `serve`).
El harness de paridad (`GINAPSE_FIXTURE=1`) no usa ninguno: va con stubs.

| Backend | Store | Vectores | Embedder |
|---|---|---|---|
| `duckdb` (default) | DuckDB embebido en `$DUCKDB_PATH` (build `-tags duckdb`) | `vectors` DOUBLE[] en el mismo archivo (scan cosine O(n)) | `GINAPSE_EMBEDDER`, o TEI si `TEI_URL` |
| `duckdb-tei` | igual que `duckdb` | igual | TEI obligatorio (falla si no responde) |
| `chdb` | ClickHouse embebido (chDB) en `$CHDB_PATH` — **requiere AVX2** (SIGILL si no) | `vectors_*` en el mismo engine | `GINAPSE_EMBEDDER`, o TEI si `TEI_URL` |
| `chdb-tei` | igual que `chdb` | igual | TEI obligatorio (falla si no responde) |
| `local` | SQLite | HNSW en SQLite | `GINAPSE_EMBEDDER` |
| `selfhosted` | Postgres | Qdrant | `GINAPSE_EMBEDDER` |
| `clickhouse` | ClickHouse remoto (HTTP) | ClickHouse (`vectors_*`, usearch HNSW) | TEI si `TEI_URL`, si no `GINAPSE_EMBEDDER` |
| `clickhouse-tei` | ClickHouse remoto | ClickHouse (`vectors_*`, usearch HNSW) | TEI obligatorio |

**Elegir backend con un script**: `go/scripts/stack.sh <backend> [args...]`
levanta con docker compose lo que falte (TEI en :8091, ClickHouse en :8123) y
arranca el binario con `GINAPSE_BACKEND` ya puesto:

```bash
./scripts/stack.sh duckdb                  # default, sin dependencias
./scripts/stack.sh duckdb-tei serve 7437   # levanta TEI si no está
./scripts/stack.sh clickhouse-tei          # levanta ClickHouse + TEI
SKIP_DOCKER=1 ./scripts/stack.sh duckdb    # sin tocar docker
```

**Migración duckdb → clickhouse**: duckdb (default) es scan lineal O(n) en
vectores; con miles/millones de observaciones pasa a `clickhouse-tei`
(HNSW real) levantando `docker compose -f docker/docker-compose.clickhouse-tei.yml`
y exportando los datos. Umbral orientativo: >100k vectores o búsquedas >200ms.

### chDB embebido (opcional, requiere AVX2)

```bash
go/bin/ginapse serve            # datos en ~/.ginapse/chdb, engine in-process
CHDB_PATH=/tmp/test CHDB_DB=ginapse go/bin/ginapse mcp
```

- Motor ClickHouse embebido vía [chdb-go](https://github.com/chdb-io/chdb-go):
  el binario crece ~113MB (engine comprimido, extraído a caché en el primer
  uso). Build slim sin engine: `go build -tags chdb_system_engine` + libchdb
  del sistema (`curl -sL https://lib.chdb.io | bash`) o `CHDB_LIB_PATH`.
- Requiere CPU con **AVX2+** (el engine 26.x muere con SIGILL en CPUs
  anteriores). En CI/tests el engine real solo se toca con
  `GINAPSE_CHDB_LIVE=1` (`internal/chdb`); el resto usa driver falso.
- `internal/chdb` implementa `clickhouse.Querier` sobre `database/sql`, así
  que schema y semántica son idénticos al backend ClickHouse remoto
  (`EnsureSchema`, upserts por `ReplacingMergeTree`, `{name:Type}` → `?`).
- Cada conexión pooleada es una sesión nativa; el conector hace `USE <db>`
  en cada `Connect`. Los INSERT van con el body JSONEachRow inline (sin args,
  para que `?` en el contenido no se interpole).
- `sync` sigue siendo solo-local (`sync_manifest` vive en SQLite).

### Postgres + Qdrant, ClickHouse remoto (Fases 8–9)

### Postgres + Qdrant (Fase 8)

```bash
docker compose -f docker/docker-compose.selfhosted.yml up -d
DATABASE_URL='postgres://ginapse:changeme@localhost:5432/ginapse?sslmode=disable' \
QDRANT_URL=http://localhost:6333 \
  go/bin/ginapse serve --backend selfhosted
```

- El compose aplica `postgres.sql` (consolidado e idempotente) de
  `migrations/other-engines/` al crear el volumen; en volúmenes existentes
  basta reaplicarlo a mano.
- `GINAPSE_QDRANT_DIMS` (default: `Dims()` del embedder) debe coincidir con el
  tamaño real de los vectores; si no, el insert falla con un mensaje explícito.
- `sync` sigue siendo solo-local (`sync_manifest` vive en SQLite).

### ClickHouse + TEI (Fase 9)

```bash
docker compose -f docker/docker-compose.clickhouse-tei.yml up -d
CLICKHOUSE_URL=http://127.0.0.1:8123 CLICKHOUSE_DB=ginapse \
CLICKHOUSE_USER=ginapse CLICKHOUSE_PASSWORD=changeme \
TEI_URL=http://127.0.0.1:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
  go/bin/ginapse serve --backend clickhouse-tei
```

- Un solo ClickHouse sirve `Store` y `Vectors`; los vectores van a
  `vectors_root|wing|room|drawer`.
- El adaptador crea la base y las tablas de forma idempotente al arrancar
  (`EnsureSchema`), calcadas sobre `migrations/other-engines/clickhouse.sql`
  (CH >= 26.2 en los compose). El compose aplica las migraciones a la db
  correcta vía `docker/initdb-ch.sh`; el adapter no depende de initdb.
- `observations` es `ReplacingMergeTree(updated_at) ORDER BY (project, id)`:
  el upsert por id reemplaza de verdad (en CH no hay UNIQUE; el upsert por
  `topic_key` es find-then-update en la app). Skip indexes bloom/minmax cubren
  los lookups fuera del ORDER BY (`session_id`, `content_hash`, `topic_key`,
  `room`, `created_at`).
- Sin índice ANN por defecto: los dims varían por embedder (256 hash, 768
  TEI) y `vector_similarity` es GA solo en CH >= 25.8. La búsqueda usa
  `cosineDistance` exacto (`1 - distance` = score), portable entre versiones.
  Para activar el ANN: índice comentado en `clickhouse.sql`.
- `weak_observations` es una VIEW con `FINAL` (un MV no vale: solo ve bloques
  nuevos y CH rechaza `FINAL` dentro de MVs).
- `CLICKHOUSE_VECTOR_DIMS` (default 768) debe coincidir con `TEI_DIMS` y con el
  embedder local si no hay TEI.
- Embedding siempre app-side (patrón outbox): CH no puede llamar a TEI desde
  SQL (no existe `http()` ni `CREATE PROCEDURE`; verificado en 24.10 y 25.8).
  Ver el bloque embedding_queue en `migrations/other-engines/clickhouse.sql`;
  instalaciones legacy con clave vieja: `clickhouse_queue_migrate.sql` una vez
  con los workers parados.

### DuckDB embebido (Fase 10)

```bash
go build -tags duckdb -o go/bin/ginapse ./cmd/ginapse   # driver CGO con libduckdb embebida
DUCKDB_PATH=/tmp/ginapse.duckdb GINAPSE_BACKEND=duckdb GINAPSE_EMBEDDER=hash go/bin/ginapse serve
TEI_URL=http://127.0.0.1:8091 TEI_DIMS=768 GINAPSE_BACKEND=duckdb-tei go/bin/ginapse serve
```

- Un solo archivo DuckDB sirve `Store` y `Vectors`: tabla `vectors(obs_id, level, vec DOUBLE[])`
  con `list_cosine_similarity` (búsqueda exacta brute-force; sin índice ANN, vss requiere red).
  Acepta cualquier dim de embedder (hash 256, fastembed 384, TEI 768) — no hay chequeo de dims fijo.
- Path: `$DUCKDB_PATH` o, por defecto, `<dir-del-binario>/data/ginapse.duckdb` (junto al binario,
  no en `~/.ginapse`). El schema (`internal/store/duckdb_schema.sql`, espejo de
  `migrations/other-engines/duckdb.sql`) se aplica solo al arrancar.
- FTS vía LIKE tokenizado en Go (DuckDB no tiene tsvector); score = nº de términos matcheados.
- `SetMaxOpenConns(1)`: DuckDB es single-writer.
- El build default (sin `-tags duckdb`) sigue siendo slim/pure-Go: `OpenDuckDB` devuelve un error
  que indica recompilar con el tag. El driver es
  [duckdb-go](https://github.com/duckdb/duckdb-go) v2 `v2.20001.0` (DuckDB **2.0.1**, bindings
  prebuilt embebidos, CGO; requiere CPU con **AVX2**). Versión mínima para la extensión
  `duckir` (índice vectorial `DUCKIR_VSS`, Fase 2).

## `serve` HTTP (Fase 3)

`go/bin/ginapse serve [port]` — puerto: argv > `$PORT` > **7437** (original).
Port de `src/entrypoints/http-server.ts` + `auth.ts` con `net/http` stdlib:

| Ruta | Auth | Descripción |
|---|---|---|
| `GET /health` | ninguna | `{status, observations, ts}` |
| `GET /mcp` | ninguna | MCP sobre SSE; cada sesión crea su instancia MCP |
| `POST /mcp?sessionid=N` | ninguna | mensajes de la sesión (el evento `endpoint` del stream indica la URL) |
| `/api/*` | bearer (`GINAPSE_TOKEN`) | REST: save/search/update/observations/:id (GET+DELETE ?hard=)/timeline/:id/context/:p/related/:id/sessions/*/judge/compare/stats/doctor/:p/project/merge-projects |

- Token vacío = modo dev sin auth (idéntico a TS). Comparación en tiempo
  constante: SHA-256 de ambos lados + `subtle.ConstantTimeCompare` (port de
  `timingSafeEqual`).
- Errores de `/api/*` con envelope `auth.ts`: `{error:{code,message,requestId,ts}}`.
- Las rutas REST reutilizan el mapeo snake_case→core de `mcp.Dispatch`
  (mismos campos que los tools MCP; el body REST de TS usa los mismos).
- Los resultados se serializan con `JSJSON` (NaN→null, 2-space indent) — la
  misma forma de wire que MCP.

## Ciclo de vida (Fase 4)

Port de `runDecayJob` / `mem_session_keep_alive` / `compaction.ts`, con una
peculiaridad importante del schema compartido: `001_init.sql` (local y
fixture) NO tiene las columnas `last_activity`, `compressed_blob`,
`archived_at` (sessions) ni `pinned`/`saliency` (observations), y la vista
`archivable_observations` referencia esas columnas — es decir, **el TS local
tiene estos features latentemente rotos** (`touchSession`, `mem_pin`, decay y
compaction lanzarían "no such column"). El binario Go los implementa contra
una extensión de schema **solo en prod**:

- `store.EnsureSessionExt()` — tabla complementaria `session_ext`
  (`last_activity`, `compressed_blob`, `archived_at` por sesión). Fuera de
  `SchemaSQL`, así que `make schema-check` y fixture-mode quedan intactos.
- `store.EnsureProdSchema()` — añade `pinned`/`saliency` a observations
  (`ALTER ... ADD COLUMN` al final; el scanner de filas es por nombre, así
  que `SELECT *` sigue funcionando) y recrea la vista rota con su definición
  original, ya válida.
- `core.RunDecayJob()` — perfiles `DECAY_PROFILES`, fuerza Ebbinghaus
  `exp(-días / max(log(acceso+1)·base_stability, 1))`, umbral 0.5 vía
  `getWeak`, archivado por `archive_threshold`. Las pinned son inmunes (la
  vista filtra `pinned = 0`, igual que la rama prod de TS).
- `core.MemSessionKeepAlive` — `expires_at = now + 30min`; sesión desconocida
  → `null`.
- `core.Compaction*` (`compaction.go`) — `MemoryExtractor` (regexes de
  categoría idénticas, incluyendo el fallo fiel: dos líneas "Learning: …"
  chocan en el índice único `topic_key` como en TS), `CompactProject`
  (ageDays 30 / maxArchive 100, orden por access_count/created_at),
  `MaybeCompact` (threshold 1000), `CompactSession` (keepRounds 10, blob →
  `session_ext`), `saveExtractedMemories` (dedup por hash + reinforce,
  embeddings inline).
- `core.MemSessionEndObj` — forma objeto `{session_id, compress?, keepRounds?}`
  (el dispatch MCP pasa solo la forma string, como TS).
- `core.MemPin` — columna `pinned` solo existe en prod; en schema local
  falla como el TS local.
- REST extensión Go: `POST /api/decay` y `POST /api/sessions/keep-alive`
  (TS solo las expone vía cron del Worker / RPC hono interno).
- `internal/workingmem` — `InMemoryWorkingMemory` (KV + contexto de agente +
  staged saves, TTL 30min, sweep cada 5min), con tests. Igual que en TS, el
  core no la invoca desde los tools; se cableará en la CLI (Fase 5).
- Diferido a Fase 5+: `mem_enrich` (GraphEnrichmentPipeline 345 líneas +
  topology 557) — se decide su alcance junto con la CLI.

## Robustez del runtime

- **Scheduler asíncrono** (`internal/sched.AsyncScheduler`) — embeds y
  consolidaciones corren fire-and-forget en goroutines (paridad con el
  `AsyncScheduler` de TS local; errores a stderr). `buildProdCore` lo devuelve
  para que `mcp`/`serve` hagan **drain** al salir.
- **Graceful shutdown** — `serve` atrapa SIGINT/SIGTERM: shutdown HTTP
  (budget 10s, `WriteTimeout` en 0 por las streams SSE, `ReadHeaderTimeout`
  10s), cierre del ticker de decay, drain del scheduler.
- **Decay automático opcional** — `GINAPSE_DECAY_INTERVAL` (ej. `24h`) lanza
  un ticker que ejecuta `RunDecayJob` y loguea `updated/archived/skipped`
  (equivalente del cron del Worker en TS). Unset → solo `POST /api/decay`.
- **`internal/httpapi` con tests httptest** — auth 401 + envelope, token
  incorrecto, comparación constant-time, dev-mode abierto, body malformado →
  500, 404, roundtrip save/search (forma Episode), keep-alive, decay,
  preflight CORS.

## Hardening (auditoría adicional)

- **Containment de panics** — en TS un throw no controlado es per-request;
  en Go un panic mata el proceso. Tres contenedores:
  - `sched.AsyncScheduler.Schedule` — panic en una tarea de fondo
    (embed/consolidación) se recupera y loguea con stack a stderr.
  - `httpapi.cors` (wrapper de todo el mux) — panic en cualquier handler
    REST/SSE responde un envelope 500 `{error: {code: "internal", ...}}`.
  - `mcp.handleCall` — panic en un método del core se convierte en tool
    error (`Error: internal panic in <tool>: …`), igual que un throw TS
    que llega como `String(err)` al wire.
- **`workingmem.Close()`** — el sweeper de 5 min era un ticker sin stop
  (una goroutine fugada por cada `New()`); ahora hay canal de stop con
  `sync.Once` y tests de no-fuga (`runtime.NumGoroutine`).
- **Thread-safety de `FastEmbed`** — el scheduler async lanza `Embed`/
  `EmbedQuery` desde goroutines concurrentes (varios `mem_save` en
  vuelo); las llamadas ONNX se serializan con mutex (~50ms/embed en
  caliente, coste despreciable frente a un segfault en la sesión ONNX).
- El vector store ya era thread-safe (`SQLiteVec.mu`); `store.Open` usa
  `MaxOpenConns(1)` + WAL, por lo que SQLite nunca ve escritores
  concurrentes.

## Contrato de paridad

La suite que valida este binario contra la referencia TypeScript vive en
`tests/parity/` (repo raíz): fixtures deterministas, casos que cubren los 20
tools MCP y diff canónico de outputs. Ver `tests/parity/README.md`.

En Fase 0 el binario no implementaba MCP todavía. Ahora el binario responde
initialize y los 32 casos del contrato pasan en verde (bugs de TS replicados:
el error `unknown special query` de las búsquedas es parte del expected).

## Release

```
make release VERSION=0.7.0-go
```

Genera binarios estáticos (`CGO_ENABLED=0`, `-ldflags "-s -w"`) en `dist/`:
linux/amd64+arm64, darwin/amd64+arm64, windows/amd64, más `SHA256SUMS`.

Nota: el embedder FastEmbed (ONNX) requiere CGO. En binarios estáticos
(`CGO_ENABLED=0`) `NewFastEmbed` falla y el binario degrada a hash con
warning en stderr; usa `GINAPSE_EMBEDDER=ollama` o un build con CGO para
embeddings semánticos reales.

## Decision engine (Fase 7, Go-only)

```
ginapse decide <project> <task> "query" [--candidate id]...
# tasks: classify_intent | rank_candidates | detect_relation | dedup | classify_ingest
```

Decisiones tipadas con probabilidades (`label`, `confidence`, `scores`).
Engine default: heurística local (`internal/decision`, determinista).
Opt-in cloud: `GINAPSE_DECISIONS=jev GINAPSE_JEV_URL=... GINAPSE_JEV_KEY=...`
Engine genérico: `GINAPSE_DECISIONS=http GINAPSE_DECIDE_URL=...` acepta
cualquier endpoint contrato `/v1/decide` (Jev vía gateway, o self-hosted);
`GINAPSE_DECIDE_KEY` y `GINAPSE_DECIDE_PATH` (default `/v1/decide`) opcionales.

### Cache de decisiones LLM (`internal/llmcache`)

Envuelve cualquier engine (`jev`/`http`/heurística) y reusa respuestas:

```
GINAPSE_LLM_CACHE=off|hash|semantic   # default off
GINAPSE_LLM_CACHE_THRESHOLD=0.95      # solo semantic: coseno mínimo
GINAPSE_LLM_CACHE_TTL=24h
GINAPSE_LLM_CACHE_MAX=1000            # LRU
GINAPSE_LLM_CACHE_PATH=<dir-binario>/data/llm_cache.json
```

`hash` = match exacto (sha256 del input canónico + engine). `semantic` =
hash primero y luego coseno sobre embeddings del mismo engine+task (requiere
embedder real: fastembed/ollama/tei; el hash embedder no sirve). Almacenamiento:
sidecar JSON (no toca los schemas congelados, portable a los 5 backends).
La key incluye el engine → jev/http/heuristic no comparten entradas.
En hit, `Decision.Engine` sale como `<engine>+cache`.

Guardarraíl: inputs con candidatos `session`/`redacted` nunca se cachean
(igual que el adapter Jev).

Guardarraíles: los candidatos con privacy `session`/`redacted` nunca se
envían fuera del binario (el adapter Jev rechaza la llamada antes de
cualquier HTTP); Jev nunca está en el critical path.
