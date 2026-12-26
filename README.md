# ginapse-cf

Persistent AI memory — **local-first, cloud-ready**.

Combines ideas from two open-source projects:
- **[MemPalace](https://github.com/mempalace/mempalace)** — verbatim storage, palace structure, hybrid v4 retrieval
- **[json2vec](https://github.com/json2vec/json2vec)** — structure-aware attributed embeddings per palace level

Runs anywhere via ports & adapters — same domain model, zero lock-in. Two
implementations share the architecture: **TypeScript** (`src/`, Node +
Cloudflare Workers, 33 MCP tools) and **Go** (`go/`, active port with the same
33 MCP tools, `chdb` embedded by default and the `eval-locomo` benchmark).

```
Agent (Claude Code / Cursor / Gemini CLI / any MCP)
    ↓ MCP stdio or HTTP/SSE (:7437)
GinapseCore  ←── environment-agnostic business logic
    ├── IStore       → SQLite | D1 | ClickHouse | chDB | DuckDB | Postgres | ScyllaDB
    ├── IVectorStore → LanceDB | Vectorize | ClickHouse | chDB | DuckDB | Qdrant
    ├── IEmbedder    → FastEmbed (ONNX) | Ollama | TEI | Workers AI | hash
    └── IScheduler   → AsyncScheduler | InlineScheduler | WaitUntilScheduler (CF)
```

---

## Quick start (local)

```bash
npm install
ollama pull nomic-embed-text && ollama serve
npm run mcp
```

Full setup: **[SETUP.md](./SETUP.md)**

---

## Deployment modes

### Local — developer, zero infra
```
SQLite + LanceDB + Ollama
```
Zero config, everything on your machine.
[→ Setup](./SETUP.md#local)

### Cloudflare Workers — team, zero ops
```
D1 + Vectorize + Workers AI + Durable Objects
```
Global edge, free tier covers most teams.
[→ Setup](./SETUP.md#cloudflare-workers)

### Self-hosted: ClickHouse + TEI

TEI (HuggingFace Text Embeddings Inference) replaces Ollama with:
- **Automatic batching** — 10 concurrent agents = 1 GPU/CPU pass
- **3× less RAM** — ONNX int8 quantization (~130MB vs ~500MB)
- **Multilingual** — `multilingual-e5-large` covers 100 languages
- **Prometheus metrics** at `:8080/metrics`

```
ClickHouse (FTS + vectors + analytics) + TEI (embeddings)
```

One datacenter, small to medium team.
[→ Setup](./SETUP.md#self-hosted-clickhouse--tei)
[→ docker-compose](./docker/docker-compose.clickhouse-tei.yml)

**TEI auto-embed mode** (optional): ClickHouse calls TEI internally via UDF.
The app writes only text — CH generates and stores vectors automatically.
No `IEmbedder` calls from Node at all.

```sql
-- CH UDF calls TEI on INSERT — app never touches vectors
SELECT embed_text('Fixed N+1 query in UserList');
-- → [0.12, -0.34, 0.89, ...]  (768 dims, Float32)
```

[→ Setup auto-embed mode](./SETUP.md#tei-auto-embed-mode)

### Self-hosted: ClickHouse + ScyllaDB + TEI — medium team, one DC

**Use when:** 10–100 agents write simultaneously.

ScyllaDB absorbs high-frequency writes (decay counters, search log, session
state). ClickHouse handles reads, FTS, vector search. TEI handles embeddings.

```
Agent → mem_save   → ClickHouse (observation + vector via TEI)
Agent → mem_search → ClickHouse (FTS + semantic)
                   → ScyllaDB  (reinforce counter, logSearch)
```

[→ Setup](./SETUP.md#self-hosted-single-dc-clickhouse--scylladb--tei)
[→ docker-compose](./docker/docker-compose.single-dc-tei.yml)

### Self-hosted: multi-region — 100+ agents

ScyllaDB cluster replicates writes across regions. ClickHouse and TEI
are deployed per-region for low-latency reads and embeddings.

```
EU agents → ScyllaDB EU ←─ replication ─→ ScyllaDB US ← US agents
              ↓                                  ↓
          ClickHouse EU                      ClickHouse US
          TEI EU                             TEI US
```

[→ Setup](./SETUP.md#self-hosted-multi-region)
[→ docker-compose](./docker/docker-compose.multi-region.yml)

---

## Stack decision guide

| Scale | Stack | Command |
|---|---|---|
| 1 developer | SQLite + LanceDB + Ollama | `npm run mcp` |
| Small team | ClickHouse + Ollama | `npm run clickhouse` |
| **Any team wanting best embeddings** | **ClickHouse + TEI** | **`npm run clickhouse-tei`** |
| Medium team, 1 DC | ClickHouse + ScyllaDB + TEI | `npm run hybrid-tei` |
| Large / multi-region | ScyllaDB cluster + CH/region + TEI/region | docker-compose |
| Zero-ops | Cloudflare Workers | `npm run deploy` |

---

## TEI model selection

| Model | Dims | RAM | Best for |
|---|---|---|---|
| `BAAI/bge-small-en-v1.5` | 384 | ~60MB | English, very fast |
| `BAAI/bge-base-en-v1.5` *(default)* | 768 | ~130MB | English, best quality/size |
| `BAAI/bge-large-en-v1.5` | 1024 | ~330MB | English, highest quality |
| `intfloat/multilingual-e5-large` | 1024 | ~560MB | 100 languages |
| `intfloat/multilingual-e5-small` | 384 | ~120MB | 100 languages, fast |
| `nomic-ai/nomic-embed-text-v1.5` | 768 | ~130MB | Long context (8192 tokens) |

If your agents write in multiple languages, use `multilingual-e5-large` and
set `TEI_DIMS=1024` — update ClickHouse and LanceDB index dimensions too.

---

## Architecture

### Implementations & backends

| Implementation | Entrypoints | Backends | Status |
|---|---|---|---|
| **TypeScript** (`src/`) | `npm run mcp`, `npm run serve`, `npm run deploy` | SQLite + LanceDB + Ollama; D1 + Vectorize + Workers AI (CF); ClickHouse / ScyllaDB / Postgres + Qdrant (self-hosted) | Original ports & adapters; frozen at Go parity |
| **Go** (`go/`) | `ginapse mcp`, `ginapse serve`, `ginapse eval-locomo` | **`chdb`** (default, embedded), `clickhouse`/`clickhouse-tei`, `duckdb`/`duckdb-tei`, `local`, `selfhosted` | Active port: 32/32 parity + LoCoMo benchmark |

Go backends (`GINAPSE_BACKEND`):

| Backend | Storage + vectors | Embedder |
|---|---|---|
| `chdb` *(default)* / `chdb-tei` | chDB in-process (`$CHDB_PATH`; requires AVX2) | FastEmbed ONNX 384 d, or TEI when `TEI_URL` is set |
| `clickhouse` / `clickhouse-tei` | ClickHouse HTTP: `observations`, `vectors_*` (4 palace levels), `fts_docs`/`fts_postings` | TEI (768 d default) or FastEmbed |
| `duckdb` / `duckdb-tei` | Single-file DuckDB (`-tags duckdb`), `DOUBLE[]` brute-force cosine | TEI or FastEmbed |
| `local` | SQLite + HNSW-in-SQLite | In-process FastEmbed |
| `selfhosted` | Postgres + Qdrant | In-process FastEmbed |

ClickHouse lexical ranking is **Okapi BM25 implemented in Go**
(`go/internal/clickhouse/fts.go`) over the `fts_postings` inverted index
(`ORDER BY (project, term, doc_id)`), queried in a single `term IN (...)`
statement per search. CH 26.2 `TYPE text` indexes are not used.
See **[MOTORES-BUSQUEDA.md](./MOTORES-BUSQUEDA.md)**.

### Hybrid v4 retrieval (5 signals, RRF fusion)

| Signal | Source | Notes |
|---|---|---|
| Lexical | `RankBM25` (Go BM25 on `fts_postings` in CH) or `Store.Search` (FTS5 / tokenbf+ngrambf / LIKE) | `GINAPSE_W_FTS` (default 0.30; 0.45 tuned) |
| Semantic | `vectors_drawer` + `vectors_room` + `vectors_root` (multi-level cosine) | `wing` excluded: measured regression |
| Temporal proximity | Observations ±7 d around top semantic anchor | — |
| Preference patterns | `search_log` last 30 d (`ObsType`/`TopicFamily`) | additive |
| Decay strength | Ebbinghaus curves per ObsType | additive |
| Optional rerank | Cross-encoder `bge-reranker-base` via TEI `/rerank` | `GINAPSE_RERANK=1`, `GINAPSE_RERANK_TOPN=200` (top-40 worsens recall) |

Local benchmark: `ginapse eval-locomo --data locomo10.json --samples 3 --k 200`
with `GINAPSE_SCHED=inline` — full commands in **[docs/setup.md](./docs/setup.md)**.

### HybridStore routing (ClickHouse + ScyllaDB)

| Operation | Backend |
|---|---|
| `mem_save` | ClickHouse (obs + vector) + ScyllaDB (decay init) |
| `mem_search` FTS | ClickHouse |
| `mem_search` semantic | ClickHouse |
| `reinforce` | ScyllaDB (atomic counter++) |
| `logSearch` | ScyllaDB (TTL 90d, TWCS) |
| `getPreferences` | ScyllaDB (pre-aggregated counters) |
| `updateDecay` | ScyllaDB (immediate) + ClickHouse (async) |
| `archive` | both |
| `stats` / eval | ClickHouse |

### Memory decay (Ebbinghaus)

| Type | Stable for | Access boost |
|---|---|---|
| `config` | 180 days | ×1.0 |
| `architecture` | 90 days | ×2.0 |
| `decision` | 60 days | ×1.8 |
| `pattern` | 45 days | ×1.6 |
| `bugfix` | 30 days | ×1.2 |
| `discovery` | 21 days | ×1.3 |
| `learning` | 14 days | ×1.5 |

### Embedder phases (json2vec)

| Phase | Trigger | Embedder |
|---|---|---|
| 1 (cold) | < 500 obs | Ollama or TEI `bge-base` |
| 2 (warm) | ≥ 500 obs + `JSONVEC_URL` | json2vec base checkpoint |
| 3 (tuned) | ≥ 5k obs + weekly retrain | json2vec fine-tuned |

---

## CLI

```bash
npm run mcp                  # MCP stdio (local agents)
npm run serve                # HTTP + MCP/SSE on :7437
npm run clickhouse           # ClickHouse + Ollama
npm run clickhouse-tei       # ClickHouse + TEI (recommended)
npm run hybrid               # ClickHouse + ScyllaDB + Ollama
npm run hybrid-tei           # ClickHouse + ScyllaDB + TEI
npm run self-hosted          # Postgres + Qdrant
npm run deploy               # Cloudflare Workers

npm run search "query"
npm run save "title" "content"
npm run stats [project]
npm run doctor [project]
npm run decay
npm run eval [project]

npm run sync                 # bidirectional local ↔ cloud
npm run sync:push / pull / status

npm run test
npm run test:coverage
npm run typecheck
```

---

## MCP Tools (33)

Mismo registro en TypeScript (`src/mcp/tools.ts`) y Go (`go/internal/mcp`).

### Write
| Tool | Purpose |
|---|---|
| `mem_save` | Save structured observation — agent decides what matters |
| `mem_update` | Update existing observation |
| `mem_delete` | Soft delete (default) or hard delete |
| `mem_capture_passive` | Extract learnings from output — no LLM call |
| `mem_save_prompt` | Store prompt context for next mem_save |

### Read & retrieval — progressive disclosure
| Tool | Purpose |
|---|---|
| `mem_search` | Hybrid v4 (5 signals RRF), compact results + episode expansion |
| `mem_search_planned` | Planned room-scoped search with escalation to project-wide (v0.7) |
| `mem_timeline` | Chronological context around an observation (layer 2) |
| `mem_get_observation` | Full content + verbatim (layer 3) |
| `mem_context` | Previous session injection |
| `mem_related` | Relation graph traversal |
| `mem_graph_expand` | Manual BFS traversal to a given depth (v0.4) |

### Beliefs & consolidation
| Tool | Purpose |
|---|---|
| `mem_beliefs` | List active beliefs for a project, sorted by confidence (v0.3) |
| `mem_belief_get` | Belief with evidence observations and contradictions (v0.3) |
| `mem_consolidate` | Trigger belief formation manually (v0.3) |

### Relations
| Tool | Purpose |
|---|---|
| `mem_link` | Create or update a relation between two observations (v0.6) |
| `mem_unlink` | Remove all relations between two observations (v0.6) |
| `mem_relations` | List relations for an observation (v0.6) |

### Session lifecycle
| Tool | Purpose |
|---|---|
| `mem_session_start` | Register + inject previous context |
| `mem_session_end` | Mark complete + schedule consolidation |
| `mem_session_summary` | Goal/Discoveries/Accomplished/Next/Files |
| `mem_current_project` | Detect project from cwd — never errors |

### Hygiene
| Tool | Purpose |
|---|---|
| `mem_suggest_topic_key` | Stable key for evolving topics (upserts) |
| `mem_judge` | Resolve conflict — soft-delete loser |
| `mem_compare` | Attributed similarity per palace level |
| `mem_merge_projects` | Merge project name variants |

### Portability & addressing
| Tool | Purpose |
|---|---|
| `mem_export` | Export project as a `.ginapsepack` JSON string (v0.6) |
| `mem_import` | Import / merge a `.ginapsepack` (v0.6) |
| `mem_resolve_uri` | Resolve a `ginapse://` URI to its entity (v0.7) |
| `mem_room_overview` | Room-level L0 abstract / L1 overview (v0.7) |
| `mem_session_export` | Export a session as inspectable Markdown (v0.7) |

### Observability
| Tool | Purpose |
|---|---|
| `mem_stats` | Observations, decay strength, embedder info |
| `mem_doctor` | Diagnostics — project detection, store health |

---

## Recommended agent workflow

```
1. mem_current_project(cwd)
2. mem_session_start(project)        → session_id + previous context
3. mem_search("relevant topic")      → layer 1: compact results
4. mem_timeline(obs_id)              → layer 2: session context (if needed)
5. mem_get_observation(id)           → layer 3: full content (if needed)
6. mem_suggest_topic_key(type, title)
7. mem_save(...)                     → agent decides what matters
8. mem_session_summary(...)
9. mem_session_end(session_id)
```

---

## Project structure

```
src/
├── core/
│   ├── ginapse.ts           # 20 MCP tools
│   ├── types.ts            # Domain types
│   ├── interfaces.ts       # IStore, IVectorStore, IEmbedder, IScheduler
│   ├── privacy.ts          # Tag stripping
│   ├── utils.ts            # Shared helpers
│   └── hybrid/index.ts     # Hybrid v4 RRF fusion
├── adapters/
│   ├── cloudflare/         # D1Store, VectorizeStore, WorkersAIEmbedder
│   ├── local/              # SQLiteStore, LanceDBStore, OllamaEmbedder
│   └── self-hosted/
│       ├── ClickHouseStore.ts   # IStore + IVectorStore unified
│       ├── ScyllaStore.ts       # Write-path adapter
│       ├── HybridStore.ts       # Routes CH (reads) ↔ Scylla (writes)
│       ├── TEIEmbedder.ts       # HuggingFace TEI — replaces Ollama
│       ├── PostgresStore.ts
│       └── QdrantStore.ts
├── mcp/
│   ├── server.ts           # MCP Server factory
│   └── tools.ts            # Zod schemas (20 tools)
├── entrypoints/
│   ├── local.ts            # Node CLI
│   ├── worker.ts           # Cloudflare Worker
│   ├── clickhouse.ts       # ClickHouse + Ollama
│   ├── clickhouse-tei.ts   # ClickHouse + TEI (+ auto-embed mode)
│   ├── hybrid.ts           # ClickHouse + ScyllaDB + Ollama
│   ├── hybrid-tei.ts       # ClickHouse + ScyllaDB + TEI
│   ├── self-hosted.ts      # Postgres + Qdrant
│   ├── mcp-stdio.ts        # MCP stdio transport
│   ├── mcp-server.ts       # MCP HTTP/SSE
│   ├── mcp-do.ts           # Durable Object (CF)
│   ├── http-server.ts      # Node HTTP server
│   └── env.ts              # CF Env interface
├── eval/index.ts           # R@5/R@10 evaluator
└── sync/
    ├── index.ts             # SyncableStore + SyncClient
    └── cli.ts               # Sync CLI
docker/
├── docker-compose.clickhouse-tei.yml   # ClickHouse + TEI
├── docker-compose.single-dc-tei.yml    # CH + ScyllaDB + TEI
├── docker-compose.single-dc.yml        # CH + ScyllaDB + Ollama
└── docker-compose.multi-region.yml     # ScyllaDB cluster + CH/TEI per region
migrations/
├── 001_init.sql              # SQLite + D1
├── 001_init_scylla.cql       # ScyllaDB
├── 003_v0.2.sql …            # SQLite/D1 upgrades
└── other-engines/
    ├── clickhouse.sql        # ClickHouse (consolidated, idempotent; embedding app-side + queue outbox)
    └── postgres.sql          # PostgreSQL (consolidated, idempotent)
tests/
├── helpers.ts
├── core.test.ts
├── hybrid.test.ts
├── mcp-tools.test.ts
├── privacy.test.ts
└── sync.test.ts
go/                                     # Go implementation (active)
├── cmd/ginapse/                        # mcp / serve / eval-locomo / CLI
├── internal/
│   ├── core/                           # GinapseCore, HybridV4, BM25, episodes, decay, graph
│   ├── chdb/                           # embedded chDB adapter (AVX2)
│   ├── clickhouse/                     # ClickHouse HTTP + RankBM25 + vectors_*
│   ├── store/                          # SQLite, DuckDB, Postgres
│   ├── embedder/                       # FastEmbed (ONNX), TEI, Ollama, hash
│   ├── mcp/ / httpapi/ / sched/ / workingmem/ / eval/
│   └── decision/ / llmcache/ / syncpkg/ / vector/ / stub/
docs/
├── setup.md                            # ClickHouse + TEI + ginapse-go (Docker / sin Docker)
└── ...
MOTORES-BUSQUEDA.md                     # motor research y resultados del bench
```
