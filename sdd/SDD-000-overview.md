# SDD-000 — Project Overview

**ginapse-cf** — Persistent cognitive memory for AI agents  
**Version:** 0.2.0-dev  
**Last updated:** 2025-05

---

## What this project is

A persistent memory runtime for AI coding agents. Not a RAG wrapper.
The distinction matters for every architectural decision.

```
RAG wrapper:     text → chunk → embed → retrieve → LLM
ginapse-cf:       event → consolidate → knowledge graph → episodic retrieval → continuity
```

Core thesis: the differentiator is **temporal + reinforcement + episodic continuity**,
not vector search (commodity). Embeddings are an index, not the primary artifact.

---

## Source of truth: three combined projects

| Project | What we take |
|---|---|
| [Ginapse](https://github.com/Gentleman-Programming/ginapse) | 23 MCP tools, session lifecycle, agent-curated philosophy |
| [MemPalace](https://mempalaceofficial.com) | Palace structure (Wing/Room/Drawer), hybrid v4 retrieval, verbatim storage |
| [json2vec](https://github.com/json2vec) | Attributed embeddings per palace level, structure-aware encoding |

---

## Architecture layers

```
┌─────────────────────────────────────────────────────────────┐
│  Agent (Claude Code / Cursor / Gemini CLI / any MCP)        │
│  Transport: MCP stdio (local) or HTTP/SSE (cloud)           │
└──────────────────────┬──────────────────────────────────────┘
                       │ 23 MCP tools
┌──────────────────────▼──────────────────────────────────────┐
│  GinapseCore  (src/core/ginapse.ts)                           │
│  ├── SemanticDeduplicator  (v0.2)                           │
│  ├── SaliencyEngine        (v0.2)                           │
│  └── IWorkingMemory        (v0.2)                           │
└──────────┬──────────────┬───────────────┬───────────────────┘
           │              │               │
    IStore          IVectorStore    IEmbedder + IScheduler
           │              │               │
┌──────────▼──────────────▼───────────────▼───────────────────┐
│  Adapters (environment-specific implementations)             │
│                                                             │
│  Local:         SQLiteStore + LanceDBStore + OllamaEmbedder │
│  Cloudflare:    D1Store + VectorizeStore + WorkersAIEmbedder│
│  Self-hosted A: ClickHouseStore (IStore + IVectorStore)     │
│  Self-hosted B: HybridStore (ClickHouse reads + Scylla writes)│
│  Self-hosted C: PostgresStore + QdrantStore                 │
│                                                             │
│  Embedders:     OllamaEmbedder | TEIEmbedder | WorkersAI   │
│  Working mem:   InMemory | Redis | DurableObject            │
└─────────────────────────────────────────────────────────────┘
```

---

## Deployment matrix

| Mode | IStore | IVectorStore | IEmbedder | IWorkingMemory | Entry |
|---|---|---|---|---|---|
| Local | SQLiteStore | LanceDBStore | OllamaEmbedder | InMemory | local.ts |
| CF Workers | D1Store | VectorizeStore | WorkersAIEmbedder | DurableObject | worker.ts |
| CH only | ClickHouseStore | ClickHouseStore | OllamaEmbedder | InMemory | clickhouse.ts |
| CH + TEI | ClickHouseStore | ClickHouseStore | TEIEmbedder | InMemory/Redis | clickhouse-tei.ts |
| Hybrid | HybridStore | HybridStore | OllamaEmbedder | Redis | hybrid.ts |
| Hybrid + TEI | HybridStore | HybridStore | TEIEmbedder | Redis | hybrid-tei.ts |
| Self-hosted | PostgresStore | QdrantStore | OllamaEmbedder | Redis | self-hosted.ts |

---

## Memory model

```
Observation (raw event, input unit)
    ↓ SemanticDeduplicator (v0.2)
Memory (Observation + saliency + pinning + evidence_count)
    ↓ ConsolidationPipeline (v0.3 — not yet implemented)
Belief (stable conclusion, high confidence)
    ↓ EpisodeReconstructor (v0.3 — not yet implemented)
Episode (temporal sequence, coherent narrative)
```

### Memory TTL tiers

| Tier | TTL | Backend |
|---|---|---|
| working | 30 min | IWorkingMemory |
| episodic | days | IStore (session context) |
| semantic | months | IStore (full observations) |
| pinned | permanent | IStore (pinned=true, saliency=1.0) |

---

## Cognitive signals per memory

| Signal | v0.1 | v0.2 | Purpose |
|---|---|---|---|
| `strength` | ✅ | ✅ | Ebbinghaus decay (forgetting) |
| `access_count` | ✅ | ✅ | Spaced repetition input |
| `saliency` | ❌ | ✅ | Importance, orthogonal to decay |
| `pinned` | ❌ | ✅ | Never archive, saliency=1.0 |
| `relation_degree` | ❌ | ✅ | Graph centrality signal |
| `contradiction_count` | ❌ | ✅ | Contested = noticed = relevant |
| `evidence_count` | ❌ | ✅ | Observations merged via dedup |
| `project_centrality` | ❌ | ✅ | Topic frequency in project |

---

## Retrieval pipeline (hybrid v4)

```
mem_search(query)
    │
    ├── embedder.embedQuery()           → query vector (drawer level)
    │
    ├── hybridV4()                      → 5 signals in parallel
    │    ├── FTS5 / tokenbf keyword     weight 0.30
    │    ├── Semantic (drawer vector)   weight 0.35
    │    ├── Temporal proximity         weight 0.20
    │    ├── Preference patterns        additive (search_log)
    │    └── Decay × saliency          additive (v0.2)
    │
    ├── RRF fusion                      → ranked results
    │
    └── scheduler.schedule()            → async reinforce (spaced repetition)
```

---

## File inventory

### Core (src/core/)
| File | Status | Purpose |
|---|---|---|
| ginapse.ts | ✅ v0.2 | 23 MCP tools |
| types.ts | ✅ v0.2 | All domain types |
| interfaces.ts | ✅ v0.2 | IStore, IVectorStore, IEmbedder, IScheduler, ISyncable, IWorkingMemory |
| saliency.ts | ✅ v0.2 | 6-signal saliency engine |
| deduplication.ts | ✅ v0.2 | Semantic dedup with per-type thresholds |
| working-memory.ts | ✅ v0.2 | IWorkingMemory interface |
| privacy.ts | ✅ | Tag stripping (2 layers) |
| utils.ts | ✅ | ID generation, hashing, room extraction |
| hybrid/index.ts | ✅ | Hybrid v4 RRF fusion |

### Adapters
| File | Status | v0.2 fields |
|---|---|---|
| local/SQLiteStore.ts | ✅ | ✅ save, getById, stats updated |
| local/LanceDBStore.ts | ✅ | N/A (vectors only) |
| local/OllamaEmbedder.ts | ✅ | N/A |
| local/AsyncScheduler.ts | ✅ | N/A |
| local/InMemoryWorkingMemory.ts | ✅ v0.2 | New |
| cloudflare/D1Store.ts | ✅ | ✅ save, getById, stats updated |
| cloudflare/VectorizeStore.ts | ✅ | N/A |
| cloudflare/WorkersAIEmbedder.ts | ✅ | N/A |
| cloudflare/WaitUntilScheduler.ts | ✅ | N/A |
| cloudflare/DurableObjectWorkingMemory.ts | ✅ v0.2 | New |
| self-hosted/ClickHouseStore.ts | ✅ | ✅ _obsToRow, _rowToObs, stats updated |
| self-hosted/ScyllaStore.ts | ✅ | N/A (write-path only) |
| self-hosted/HybridStore.ts | ✅ | N/A (delegates) |
| self-hosted/TEIEmbedder.ts | ✅ | N/A |
| self-hosted/RedisWorkingMemory.ts | ✅ v0.2 | New |
| self-hosted/PostgresStore.ts | ⚠️ PARTIAL | Missing v0.2 fields in save/stats |
| self-hosted/QdrantStore.ts | ✅ | N/A |

### Entrypoints
| File | Status | Working memory |
|---|---|---|
| local.ts | ✅ | InMemoryWorkingMemory |
| worker.ts | ⚠️ | DurableObjectWorkingMemory not wired |
| clickhouse.ts | ⚠️ | No working memory |
| clickhouse-tei.ts | ⚠️ | No working memory |
| hybrid.ts | ⚠️ | No Redis working memory |
| hybrid-tei.ts | ✅ | Redis + InMemory fallback |
| self-hosted.ts | ⚠️ | No Redis working memory |
| mcp-stdio.ts | ✅ | N/A |
| mcp-server.ts | ✅ | N/A |
| mcp-do.ts | ⚠️ | DurableObjectWorkingMemory not integrated |
| http-server.ts | ✅ | N/A |
| env.ts | ✅ | N/A |

### Tests
| File | Status | Coverage |
|---|---|---|
| core.test.ts | ✅ | mem_save, dedup, sessions, graph, decay |
| hybrid.test.ts | ✅ | Hybrid v4, progressive disclosure |
| mcp-tools.test.ts | ⚠️ | Count says 20, registry has 23 |
| privacy.test.ts | ✅ | Tag stripping, privacy tiers |
| sync.test.ts | ✅ | Export/import, conflict resolution |
| v0.2.test.ts | ✅ | Saliency, dedup, working memory, mem_pin |

### Migrations
| File | Status | Purpose |
|---|---|---|
| 001_init.sql | ✅ v0.2 | SQLite/D1 with all v0.2 fields |
| 001_init_pg.sql | ⚠️ PARTIAL | Missing v0.2 fields |
| 001_init_ch.sql | ✅ v0.2 | ClickHouse with all v0.2 fields |
| 001_init_scylla.cql | ✅ | Write-path tables |
| 002_tei_udf.sql | ✅ | ClickHouse TEI UDF + MVs |
| 003_v0.2.sql | ✅ | Upgrade path from v0.1 |

---

## Versioning plan

| Version | Theme | Status |
|---|---|---|
| v0.1 | Foundation: store, search, decay, graph, sync | ✅ Complete |
| v0.2 | Cognitive: saliency, dedup, working memory | 🔄 In progress (~80%) |
| v0.3 | Episodic: consolidation pipeline, beliefs, episode reconstruction | ⬜ Planned |
| v0.4 | Graph-first: graph retrieval, temporal expansion, cross-encoder reranking | ⬜ Planned |
| v0.5 | Cognitive architecture: multilevel embeddings, project centrality, async enrichment | ⬜ Planned |
