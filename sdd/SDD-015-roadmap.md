# SDD-015 — Master Roadmap & Task Tracker

**Last updated:** 2025-05  
**Purpose:** Single source of truth for all pending work across all SDDs

---

## Version status

| Version | Theme | Status | Completion |
|---|---|---|---|
| v0.1 | Foundation: store, search, decay, graph, sync | ✅ Complete | 100% |
| v0.2 | Cognitive: saliency, dedup, working memory, mem_pin | 🔄 In progress | ~80% |
| v0.3 | Episodic: consolidation, beliefs, episode reconstruction | ⬜ Planned | 0% |
| v0.4 | Graph-first: graph retrieval, cross-encoder reranking | ⬜ Planned | 0% |
| v0.5 | Cognitive architecture: topology, enrichment, multilevel embed | ⬜ Planned | 0% |

---

## Priority legend

```
🔴 CRITICAL  — blocks a version from shipping
🟠 HIGH      — should be in the version
🟡 MEDIUM    — nice to have in the version
🟢 LOW       — can defer to next version
```

---

## v0.2 tasks (target: current sprint)

All from SDD-001 unless noted.

| ID | Task | Priority | File(s) | Done |
|---|---|---|---|---|
| **BLOCKING** | | | | |
| 001-01 | PostgresStore: add v0.2 fields to save() | 🔴 | PostgresStore.ts | ⬜ |
| 001-02 | PostgresStore: stats() with pinned/saliency/reinforced | 🔴 | PostgresStore.ts | ⬜ |
| 001-03 | PostgreSQL migration 001_init_pg.sql: v0.2 fields | 🔴 | 001_init_pg.sql | ⬜ |
| 001-10 | getWeak() use archivable view in all stores | 🔴 | SQLiteStore, D1Store, ClickHouseStore | ⬜ |
| **HIGH** | | | | |
| 001-03b | worker.ts: wire DurableObjectWorkingMemory in mcp-do.ts | 🟠 | mcp-do.ts | ⬜ |
| 001-04 | clickhouse-tei.ts: add Redis working memory | 🟠 | clickhouse-tei.ts | ⬜ |
| 001-05 | clickhouse.ts: add InMemory working memory | 🟠 | clickhouse.ts | ⬜ |
| 001-05b | hybrid.ts: add Redis working memory | 🟠 | hybrid.ts | ⬜ |
| 001-06 | self-hosted.ts: add Redis working memory | 🟠 | self-hosted.ts | ⬜ |
| 001-08 | docker single-dc-tei: add Redis service | 🟠 | docker-compose.single-dc-tei.yml | ⬜ |
| 001-09 | SETUP.md: v0.2 migration section + Redis docs | 🟠 | SETUP.md | ⬜ |
| SEC-01 | session privacy cleanup on session end | 🟠 | ginapse.ts | ⬜ |
| SCH-07 | Backfill project_centrality for existing obs | 🟠 | CLI command | ⬜ |
| **MEDIUM** | | | | |
| 001-11 | core.test.ts: use makeObs() for v0.2 fields | 🟡 | core.test.ts | ⬜ |
| **LOW** | | | | |
| 001-07 | mcp-tools.test.ts: update count to 23 | 🟢 | mcp-tools.test.ts | ⬜ |
| TEST-02 | SQLiteStore v0.2 field tests | 🟢 | sqlite-store.test.ts | ⬜ |
| TEST-03 | TEIEmbedder mock tests | 🟢 | tei-embedder.test.ts | ⬜ |
| TEST-04 | Eval framework runner tests | 🟢 | eval.test.ts | ⬜ |
| TEST-06 | MCP server dispatch tests | 🟢 | mcp-server.test.ts | ⬜ |

---

## v0.3 tasks (target: next sprint)

All from SDD-002 unless noted.

### New files to create

| File | Purpose |
|---|---|
| `src/core/consolidation.ts` | ConsolidationPipeline — forms beliefs from observations |
| `src/core/episode.ts` | EpisodeReconstructor — temporal + graph expansion |

### New MCP tools (3)

| Tool | Description |
|---|---|
| `mem_beliefs` | List active beliefs sorted by confidence |
| `mem_belief_get` | Full belief + evidence observations |
| `mem_consolidate` | Trigger manual consolidation |

### IStore additions

```typescript
// Add to src/core/interfaces.ts:
saveBelief(belief: Belief): Promise<void>;
updateBelief(id: string, patch: Partial<Belief>): Promise<void>;
getBelief(id: string): Promise<Belief | null>;
listBeliefs(project: string, minConfidence?: number): Promise<Belief[]>;
deleteBelief(id: string): Promise<void>;
getObsByRoom(room: string, project: string, limit?: number): Promise<Observation[]>;
markSuperseded(obsId: string, beliefId: string): Promise<void>;
getByTimeRange(project: string, from: number, to: number): Promise<Observation[]>;
```

### Schema additions (003 migration already created)

```sql
-- Add to observations:
ALTER TABLE observations ADD COLUMN IF NOT EXISTS
  superseded_by TEXT;  -- belief_id

-- Belief quality index:
CREATE INDEX IF NOT EXISTS idx_beliefs_confidence
  ON beliefs(project, confidence DESC, pinned DESC)
  WHERE deleted_at IS NULL;
```

### Task list

| ID | Task | Priority | Done |
|---|---|---|---|
| 002-01 | ConsolidationPipeline implementation | 🔴 | ⬜ |
| 002-02 | EpisodeReconstructor implementation | 🔴 | ⬜ |
| 002-03 | mem_beliefs tool | 🔴 | ⬜ |
| 002-04 | mem_belief_get tool | 🔴 | ⬜ |
| 002-05 | mem_consolidate tool | 🟠 | ⬜ |
| 002-06 | IStore: belief CRUD methods | 🔴 | ⬜ |
| 002-07 | IStore: getObsByRoom() | 🔴 | ⬜ |
| 002-08 | IStore: getByTimeRange() | 🟠 | ⬜ |
| 002-09 | Implement in SQLiteStore | 🔴 | ⬜ |
| 002-10 | Implement in D1Store | 🔴 | ⬜ |
| 002-11 | Implement in ClickHouseStore | 🟠 | ⬜ |
| 002-12 | mem_session_end triggers async consolidation | 🟠 | ⬜ |
| 002-13 | Session summary as episodic backbone | 🟡 | ⬜ |
| 002-14 | mem_search expand_episode integration | 🟠 | ⬜ |
| 002-15 | Tests: belief formation | 🟠 | ⬜ |
| 002-16 | Tests: episode reconstruction | 🟠 | ⬜ |
| 002-17 | CLI: `npm run consolidate` command | 🟡 | ⬜ |
| 002-18 | CLI: `npm run beliefs` command | 🟡 | ⬜ |
| 002-19 | Update SETUP.md with v0.3 section | 🟡 | ⬜ |
| 002-20 | Update README.md with v0.3 tools | 🟡 | ⬜ |

---

## v0.4 tasks (planned)

All from SDD-003.

### New files to create

| File | Purpose |
|---|---|
| `src/core/graph-retrieval.ts` | GraphRetriever — graph-first retrieval |
| `src/core/cross-encoder.ts` | ICrossEncoder interface |
| `src/core/contradiction.ts` | ContradictionDetector |
| `src/adapters/self-hosted/TEICrossEncoder.ts` | TEI rerank endpoint |
| `src/adapters/cloudflare/WorkersAICrossEncoder.ts` | LLM-based reranking |

### New MCP tools (2)

| Tool | Description |
|---|---|
| `mem_contradictions` | List unresolved contradictions in a project |
| `mem_graph_stats` | Graph statistics: most connected, orphaned, contradiction density |

### Task list

| ID | Task | Priority | Done |
|---|---|---|---|
| 003-01 | GraphRetriever: vector + graph expansion | 🔴 | ⬜ |
| 003-02 | GraphRetriever: temporal graph expansion | 🔴 | ⬜ |
| 003-03 | ICrossEncoder interface | 🔴 | ⬜ |
| 003-04 | TEICrossEncoder implementation | 🔴 | ⬜ |
| 003-05 | ContradictionDetector: heuristic rules | 🟠 | ⬜ |
| 003-06 | ContradictionDetector: negation pattern | 🟠 | ⬜ |
| 003-07 | ContradictionDetector: same topic_key detection | 🔴 | ⬜ |
| 003-08 | caused_by auto-detection (file overlap) | 🟡 | ⬜ |
| 003-09 | mem_contradictions tool | 🟠 | ⬜ |
| 003-10 | mem_graph_stats tool | 🟡 | ⬜ |
| 003-11 | IStore: getHighSaliency(), getContradictions() | 🟠 | ⬜ |
| 003-12 | IStore: getMostConnected() | 🟠 | ⬜ |
| 003-13 | IStore: getByTimeRange() (if not in v0.3) | 🔴 | ⬜ |
| 003-14 | Add TEI rerank service to docker-composes | 🟠 | ⬜ |
| 003-15 | CROSS_ENCODER_URL env var support | 🟠 | ⬜ |
| 003-16 | mem_search: graph_depth, rerank, candidate_k options | 🟠 | ⬜ |
| 003-17 | Eval: measure R@5 improvement from reranking | 🔴 | ⬜ |
| 003-18 | Tests: graph retrieval beats pure vector at 500+ obs | 🟠 | ⬜ |
| 003-19 | Tests: cross-encoder reranking improves R@5 | 🟠 | ⬜ |
| 003-20 | Update README.md with v0.4 section | 🟡 | ⬜ |

---

## v0.5 tasks (planned)

All from SDD-004.

### New files to create

| File | Purpose |
|---|---|
| `src/core/topology.ts` | ProjectTopology — knowledge map |
| `src/core/enrichment.ts` | EnrichmentPipeline — async background processing |
| `src/core/gap-detector.ts` | KnowledgeGapDetector |

### New MCP tools (3)

| Tool | Description |
|---|---|
| `mem_topology` | Project knowledge topology |
| `mem_gaps` | Knowledge gap detection |
| `mem_enrichment_status` | Enrichment pipeline status |

### Task list

| ID | Task | Priority | Done |
|---|---|---|---|
| 004-01 | ProjectTopology: PageRank for topic centrality | 🔴 | ⬜ |
| 004-02 | ProjectTopology: contradiction clusters | 🟠 | ⬜ |
| 004-03 | ProjectTopology: temporal analysis | 🟡 | ⬜ |
| 004-04 | EnrichmentPipeline: project_centrality backfill | 🔴 | ⬜ |
| 004-05 | EnrichmentPipeline: stale belief detection | 🟠 | ⬜ |
| 004-06 | EnrichmentPipeline: room embedding cache | 🟡 | ⬜ |
| 004-07 | KnowledgeGapDetector: missing topics | 🟡 | ⬜ |
| 004-08 | KnowledgeGapDetector: stale beliefs | 🟠 | ⬜ |
| 004-09 | KnowledgeGapDetector: orphaned observations | 🟡 | ⬜ |
| 004-10 | mem_topology tool | 🔴 | ⬜ |
| 004-11 | mem_gaps tool | 🟠 | ⬜ |
| 004-12 | mem_enrichment_status tool | 🟡 | ⬜ |
| 004-13 | IEmbedder: embedQueryAtLevel() | 🟠 | ⬜ |
| 004-14 | IEmbedder: isCompatibleWith() | 🟡 | ⬜ |
| 004-15 | Multilevel TEI config (per-level endpoints) | 🟡 | ⬜ |
| 004-16 | Schema: enrichment_queue table | 🟡 | ⬜ |
| 004-17 | Schema: topology_cache table | 🟡 | ⬜ |
| 004-18 | Schema: room_embeddings cache | 🟡 | ⬜ |
| 004-19 | CF Cron: weekly enrichment trigger | 🟡 | ⬜ |
| 004-20 | Update README.md with v0.5 section | 🟡 | ⬜ |

---

## Infrastructure tasks (all versions)

From SDD-005.

| ID | Task | Priority | Done |
|---|---|---|---|
| INFRA-01 | Structured logging (JsonLogger, WorkersLogger) | 🟠 | ⬜ |
| INFRA-02 | Rich /health endpoint (store ping, embedder ping, stats) | 🟠 | ⬜ |
| INFRA-03 | Rate limiting on HTTP API | 🟡 | ⬜ |
| INFRA-04 | Backup CLI (export/import JSON) | 🟠 | ⬜ |
| INFRA-05 | Prometheus metrics at /metrics | 🟡 | ⬜ |
| INFRA-06 | Correlation IDs in HTTP requests | 🟢 | ⬜ |
| INFRA-07 | CF cron decay job verification | 🟠 | ⬜ |
| INFRA-08 | Vectorize index size monitoring in /health | 🟡 | ⬜ |
| INFRA-09 | Docker compose: resource limits + network isolation | 🟡 | ⬜ |
| INFRA-10 | Security: strong passwords in all composes | 🟠 | ⬜ |

---

## Testing tasks (all versions)

From SDD-006.

| ID | Task | Priority | Done |
|---|---|---|---|
| TEST-01 | mcp-tools.test.ts count → 23 | 🟢 | ⬜ |
| TEST-02 | SQLiteStore v0.2 field tests | 🟠 | ⬜ |
| TEST-03 | TEIEmbedder mock tests | 🟡 | ⬜ |
| TEST-04 | Eval framework runner tests | 🟠 | ⬜ |
| TEST-05 | Integration tests (local stack, skip in CI) | 🟠 | ⬜ |
| TEST-06 | MCP server dispatch tests | 🟡 | ⬜ |
| TEST-07 | Sync property tests (idempotency, convergence) | 🟢 | ⬜ |
| CI-01 | GitHub Actions workflow (.github/workflows/ci.yml) | 🟠 | ⬜ |

---

## Security tasks (all versions)

From SDD-014.

| ID | Task | Priority | Done |
|---|---|---|---|
| SEC-01 | session privacy cleanup on session end | 🟠 | ⬜ |
| SEC-02 | Redis password + localhost binding in compose | 🟠 | ⬜ |
| SEC-03 | ClickHouse strong password in compose | 🟠 | ⬜ |
| SEC-04 | nginx/Caddy setup guide in SETUP.md | 🟠 | ⬜ |
| SEC-05 | ScyllaDB auth for production compose | 🟡 | ⬜ |
| SEC-06 | SQLite search_log purge in decay cron | 🟡 | ⬜ |
| SEC-07 | ClickHouse parameterized queries | 🟡 | ⬜ |
| SEC-08 | Rate limiting | 🟡 | ⬜ |
| SEC-09 | Content XSS sanitization | 🟢 | ⬜ |
| SEC-10 | GDPR erasure endpoint | 🟢 | ⬜ |
| SEC-11 | Audit log for auth failures | 🟢 | ⬜ |
| SEC-12 | Token rotation docs | 🟢 | ⬜ |
| SEC-13 | Soft delete purge job (90 day retention) | 🟡 | ⬜ |

---

## Performance tasks (all versions)

From SDD-013.

| ID | Task | Priority | Done |
|---|---|---|---|
| OPT-01 | Query embedding cache (5min LRU) | 🟠 | ⬜ |
| OPT-02 | BatchScheduler (3x parallel embed) | 🟠 | ⬜ |
| OPT-03 | TEI warmup on startup | 🟡 | ⬜ |
| OPT-04 | ClickHouse OPTIMIZE in decay cron | 🟡 | ⬜ |
| OPT-05 | SQLite busy_timeout tuning | 🟢 | ⬜ |
| OPT-06 | D1 batch writes for bulk import | 🟡 | ⬜ |
| OPT-07 | Vectorize warmup cron (CF) | 🟡 | ⬜ |
| OPT-08 | Search result cache (Redis, 30s TTL) | 🟢 | ⬜ |
| OPT-09 | Stats cache (5min) | 🟢 | ⬜ |
| OPT-10 | Benchmark suite (actual measurements) | 🟠 | ⬜ |

---

## json2vec tasks (all versions)

From SDD-007.

| ID | Task | Priority | Done |
|---|---|---|---|
| JV-01 | Export observations as ndjson CLI command | 🟠 | ⬜ |
| JV-02 | IEmbedder: embedQueryAtLevel() | 🟡 | ⬜ |
| JV-03 | IEmbedder: isCompatibleWith() | 🟡 | ⬜ |
| JV-04 | Phase transition detection in all entrypoints | 🟠 | ⬜ |
| JV-05 | Dockerfile.jsonvec | 🟡 | ⬜ |
| JV-06 | docker-compose.jsonvec.yml | 🟡 | ⬜ |
| JV-07 | CF cron for weekly retraining trigger | 🟢 | ⬜ |
| JV-08 | eval-compare CLI command | 🟡 | ⬜ |
| JV-09 | phase() method on all IEmbedder implementations | 🟢 | ⬜ |
| JV-10 | Training pipeline docs in SETUP.md | 🟡 | ⬜ |

---

## Sync tasks (all versions)

From SDD-012.

| ID | Task | Priority | Done |
|---|---|---|---|
| SYN-01 | Cloud sync endpoints in worker.ts | 🟠 | ⬜ |
| SYN-02 | SyncableStore persist last_sync_at in D1 | 🟠 | ⬜ |
| SYN-03 | Checksum computation in SyncableStore | 🟡 | ⬜ |
| SYN-04 | Private obs exclusion from export | 🟠 | ⬜ |
| SYN-05 | Decay state merge during importChunk | 🟡 | ⬜ |
| SYN-06 | Conflict surfacing to CLI output | 🟡 | ⬜ |
| SYN-07 | npm run sync:status command | 🟡 | ⬜ |
| SYN-08 | Relation sync improvements | 🟢 | ⬜ |
| SYN-09 | v0.2 fields (saliency, pinned) in SyncChunk | 🟡 | ⬜ |
| SYN-10 | Belief sync (v0.3) | 🟢 | ⬜ |

---

## Agent integration tasks

From SDD-010.

| ID | Task | Priority | Done |
|---|---|---|---|
| AGT-01 | Claude Code hooks (session_start, post_compaction) | 🟠 | ⬜ |
| AGT-02 | OpenCode plugin update for v0.2 | 🟡 | ⬜ |
| AGT-03 | Cursor integration testing | 🟡 | ⬜ |
| AGT-04 | Windsurf integration testing | 🟢 | ⬜ |
| AGT-05 | VS Code Copilot integration testing | 🟢 | ⬜ |
| AGT-06 | Skills/SKILL.md for Claude Code | 🟠 | ⬜ |
| AGT-07 | Multi-agent shared HTTP server docs | 🟡 | ⬜ |
| AGT-08 | ENGRAM_PROJECT env var support | 🟡 | ⬜ |

---

## Adapter tasks

From SDD-011.

| ID | Task | Priority | Done |
|---|---|---|---|
| ADP-01 | PostgresStore: complete v0.2 (= 001-01, 001-02) | 🔴 | ⬜ |
| ADP-02 | OpenAIEmbedder adapter | 🟡 | ⬜ |
| ADP-03 | CohereEmbedder adapter (multilingual) | 🟡 | ⬜ |
| ADP-04 | pgvectorStore adapter | 🟢 | ⬜ |
| ADP-05 | WeaviateStore adapter | 🟢 | ⬜ |
| ADP-06 | Adapter contract test suite (shared) | 🟠 | ⬜ |

---

## Schema tasks

From SDD-009.

| ID | Task | Priority | Done |
|---|---|---|---|
| SCH-01 | Add superseded_by to observations (v0.3) | 🟡 | ⬜ |
| SCH-02 | Add episode_id to sessions (v0.3) | 🟡 | ⬜ |
| SCH-03 | Add room_embeddings cache table (v0.5) | 🟢 | ⬜ |
| SCH-04 | Add enrichment_queue table (v0.5) | 🟢 | ⬜ |
| SCH-05 | Add topology_cache table (v0.5) | 🟢 | ⬜ |
| SCH-06 | Add caused_by_files to relations (v0.4) | 🟢 | ⬜ |
| SCH-07 | Backfill project_centrality for existing obs | 🟠 | ⬜ |
| SCH-08 | PostgreSQL migration: add v0.2 fields | 🔴 | ⬜ |
| SCH-09 | ClickHouse: add beliefs + working_memory_log | 🟡 | ⬜ |

---

## Total task count

| Category | Total | Critical/High | Medium | Low |
|---|---|---|---|---|
| v0.2 completion | 20 | 12 | 4 | 4 |
| v0.3 (episodic) | 20 | 8 | 7 | 5 |
| v0.4 (graph) | 20 | 7 | 9 | 4 |
| v0.5 (cognitive) | 20 | 4 | 8 | 8 |
| Infrastructure | 10 | 4 | 4 | 2 |
| Testing | 8 | 3 | 3 | 2 |
| Security | 13 | 4 | 5 | 4 |
| Performance | 10 | 2 | 4 | 4 |
| json2vec | 10 | 2 | 5 | 3 |
| Sync | 10 | 3 | 5 | 2 |
| Agents | 8 | 2 | 4 | 2 |
| Adapters | 6 | 2 | 2 | 2 |
| Schema | 9 | 3 | 3 | 3 |
| **Total** | **164** | **56** | **63** | **45** |

---

## Recommended sprint order

### Sprint 1 — v0.2 completion (~1 week)

```
Priority: unblock v0.2 shipping

Day 1-2: Storage
  001-01  PostgresStore v0.2 fields
  001-02  PostgresStore stats()
  001-03  PostgreSQL migration
  001-10  getWeak() archivable view (all stores)

Day 3: Entrypoints
  001-03b DurableObjectWorkingMemory in mcp-do.ts
  001-04  clickhouse-tei.ts working memory
  001-05  clickhouse.ts + hybrid.ts working memory
  001-06  self-hosted.ts Redis working memory

Day 4: Security + Ops
  SEC-01  session privacy cleanup
  SEC-02  Redis password in compose
  SEC-03  ClickHouse password in compose
  001-08  single-dc-tei compose: add Redis

Day 5: Tests + Docs
  TEST-01 mcp-tools count fix
  TEST-02 SQLiteStore v0.2 tests
  001-09  SETUP.md v0.2 section
  001-07  mcp-tools count 23
```

### Sprint 2 — Infrastructure + Testing (~1 week)

```
INFRA-01 Structured logging
INFRA-02 Rich /health endpoint
INFRA-04 Backup CLI
CI-01    GitHub Actions
TEST-04  Eval framework tests
TEST-05  Integration tests
OPT-01   Query embedding cache
OPT-02   BatchScheduler
OPT-10   Benchmark suite
```

### Sprint 3 — v0.3 foundation (~2 weeks)

```
002-06  IStore: belief CRUD methods
002-07  IStore: getObsByRoom()
002-08  IStore: getByTimeRange()
002-09  Implement in SQLiteStore + D1Store
002-01  ConsolidationPipeline
002-02  EpisodeReconstructor
002-03  mem_beliefs tool
002-04  mem_belief_get tool
002-12  mem_session_end triggers consolidation
002-14  mem_search expand_episode integration
```

### Sprint 4 — v0.3 completion (~1 week)

```
002-05  mem_consolidate tool
002-13  Session summary as backbone
002-15  Tests: belief formation
002-16  Tests: episode reconstruction
002-17  CLI: npm run consolidate
002-18  CLI: npm run beliefs
002-19  SETUP.md v0.3 section
002-20  README.md v0.3 tools
```

---

## Decision log

| Date | Decision | Rationale |
|---|---|---|
| 2025-05 | v0.2 before v0.3 | Saliency + working memory are foundational for episodic |
| 2025-05 | ClickHouse + TEI as recommended self-hosted | Eliminates Postgres+Qdrant complexity |
| 2025-05 | json2vec Phase 1 (flat) first | Ship something that works; Phase 2/3 needs training data |
| 2025-05 | ScyllaDB for write path only | ClickHouse already handles reads+vectors well |
| 2025-05 | Redis for working memory over DO | DO is CF-only; Redis works everywhere |
| 2025-05 | re-embed as default sync strategy | Always correct; shared-model is optimization |
| 2025-05 | saliency orthogonal to decay | Different systems model different things |
| 2025-05 | Archiving requires BOTH low decay AND low saliency | Critical memories must survive even if old |
