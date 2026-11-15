# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

**ginapse-cf** is a persistent AI memory system for software agents. It provides 20 MCP tools for agents to save, search, and manage episodic memory across sessions and projects. The `-cf` suffix means Cloudflare Workers is the primary deployment target, but the codebase is environment-agnostic via a ports-and-adapters architecture.

## Key Commands

```bash
npm run dev        # Local CF Workers dev server (wrangler dev)
npm run deploy     # Deploy to Cloudflare Workers
npm run mcp        # MCP stdio transport (for local AI agents)
npm run serve      # HTTP + MCP/SSE server on :7437
npm run clickhouse # ClickHouse + Ollama stack
npm run hybrid     # ClickHouse + ScyllaDB + Ollama
npm run self-hosted # Postgres + Qdrant

npm test           # vitest run
npm run test:watch # vitest watch mode
npm run typecheck  # tsc --noEmit
```

## Architecture

### Ports & Adapters

The codebase follows strict hexagonal architecture:
- **`src/core/`** — Environment-agnostic business logic. Has zero imports from `adapters/`. Defines interfaces (`IStore`, `IVectorStore`, `IEmbedder`, `IScheduler`, `ISyncable`, `IEvaluator`) and implements all domain logic here.
- **`src/adapters/`** — Pluggable implementations of core interfaces. Three environments: `cloudflare/` (D1, Vectorize, Workers AI, Durable Objects), `local/` (SQLite/LanceDB/Ollama), `self-hosted/` (ClickHouse, ScyllaDB, Postgres, Qdrant).
- **`src/entrypoints/`** — Wires adapters + core together per deployment mode. Each file is a separate runtime entrypoint. Never import logic from here into core or adapters.

### Core Submodules

| File | Purpose |
|---|---|
| `core/ginapse.ts` | Main orchestrator — exposes all 20 MCP tools |
| `core/types.ts` | All domain types (Observation, Session, Belief, etc.) |
| `core/interfaces.ts` | All port interfaces |
| `core/hybrid/index.ts` | RRF fusion of 5 search signals |
| `core/consolidation.ts` | Belief formation pipeline |
| `core/episode.ts` | Episode reconstruction |
| `core/graph-retrieval.ts` | Graph-first retrieval (v0.4) |
| `core/navigator.ts` | Memory navigator |
| `core/relation-service.ts` | Relation CRUD + graph operations |
| `core/topology.ts` | Project topology (room-level) |
| `core/reranking.ts` | Cross-encoder reranking |
| `core/saliency.ts` | Saliency scoring |
| `core/deduplication.ts` | Semantic dedup |
| `core/compaction.ts` | Project compaction |
| `core/enrichment.ts` | Graph enrichment pipeline |

### Key Concepts

**Palace metaphor** — Observations are stored at 4 embedding levels (root → wing → room → drawer), each with its own vector index. Search traverses from narrow to broad when needed.

**5-signal hybrid search** — Retrieval fuses FTS5 keyword, semantic vectors, temporal proximity, preference patterns (from search log), and Ebbinghaus decay strength via Reciprocal Rank Fusion.

**Memory decay** — Ebbinghaus forgetting curves per observation type. Configuration types last ~180 days; learning types decay in ~14 days. Triggered daily via CF cron at 3am.

**Progressive disclosure** — Observation loading has 3 detail levels: L0 (full content), L1 (excerpt), L2 (title/type only) to manage context window size.

**json2vec** — Structured, attribute-aware embeddings for observations with typed key-value content.

## Deployment Modes

| Entrypoint | Storage | Embedder | Use case |
|---|---|---|---|
| `src/entrypoints/worker.ts` | D1 + Vectorize | Workers AI | CF Workers production |
| `src/entrypoints/local.ts` | SQLite + LanceDB | Ollama | Local dev |
| `src/entrypoints/mcp-stdio.ts` | SQLite + LanceDB | Ollama | Local AI agents (stdio) |
| `src/entrypoints/clickhouse.ts` | ClickHouse | Ollama | Self-hosted |
| `src/entrypoints/hybrid.ts` | ClickHouse + ScyllaDB | Ollama | High-write self-hosted |
| `src/entrypoints/self-hosted.ts` | Postgres | Qdrant | Simple self-hosted |

## Conventions

- **TypeScript strict mode** — No ESLint/Prettier config; rely on `tsc --noEmit`.
- **Ports go in `core/interfaces.ts`** — Never create interfaces in adapter directories.
- **Adapters never import core submodules directly** — They only implement the interfaces defined in core.
- **Entrypoints wire dependencies** — They import from both core and adapters; neither imports from entrypoints.
- **Migrations are versioned** — SQLite/D1, PostgreSQL, ClickHouse, and ScyllaDB each have separate migration files under `migrations/`.

## Testing

Unit tests live alongside source files (`.test.ts` suffix). `vitest.config.ts` excludes `src/entrypoints/**` and `src/adapters/cloudflare/**` from coverage — these are integration-level. Write unit tests in `core/` and `adapters/local/` and `adapters/self-hosted/` freely.
