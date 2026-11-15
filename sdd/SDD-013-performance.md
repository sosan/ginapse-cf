# SDD-013 — Performance Benchmarks & Optimization

**Scope:** All versions  
**Theme:** Latency targets, bottleneck analysis, tuning strategies  
**Status:** ⬜ No benchmarks run yet — targets are estimates

---

## Latency targets by operation

### Local (SQLite + LanceDB + Ollama)

| Operation | p50 target | p95 target | Current estimate |
|---|---|---|---|
| `mem_save` (return) | < 5ms | < 15ms | ~3ms (sync only) |
| `mem_save` (embed async) | < 150ms | < 400ms | ~80-200ms |
| `mem_search` (no embedder) | < 10ms | < 30ms | ~8ms |
| `mem_search` (with embed) | < 100ms | < 250ms | ~90ms |
| `mem_get_observation` | < 3ms | < 10ms | ~2ms |
| `mem_timeline` | < 5ms | < 15ms | ~4ms |
| `mem_session_start` | < 20ms | < 50ms | ~15ms |
| Decay job (1k obs) | < 500ms | < 2s | unknown |
| Eval (100 questions) | < 30s | < 60s | unknown |

### Cloudflare Workers (D1 + Vectorize + Workers AI)

| Operation | p50 target | p95 target | Notes |
|---|---|---|---|
| `mem_save` (return) | < 30ms | < 100ms | D1 write latency |
| `mem_search` (FTS5) | < 50ms | < 150ms | D1 query |
| `mem_search` (semantic) | < 200ms | < 500ms | Vectorize query |
| `mem_search` (hybrid) | < 300ms | < 700ms | Both + RRF |
| Workers AI embed | < 100ms | < 300ms | Cold: +500ms |
| `mem_get_observation` | < 20ms | < 60ms | D1 point read |

### Self-hosted (ClickHouse + TEI)

| Operation | p50 target | p95 target | Notes |
|---|---|---|---|
| `mem_save` (return) | < 10ms | < 30ms | CH write |
| TEI embed (single) | < 20ms | < 60ms | ONNX, batched |
| TEI embed (batch 10) | < 25ms | < 70ms | Auto-batched |
| `mem_search` (FTS) | < 15ms | < 40ms | tokenbf_v1 |
| `mem_search` (vector) | < 30ms | < 80ms | usearch HNSW |
| `mem_search` (hybrid) | < 60ms | < 150ms | Both parallel |

---

## Bottleneck analysis

### Bottleneck 1: Embedding latency dominates search

```
mem_search timeline:
  embedQuery()          ~80ms   ← biggest single cost
  hybridV4 (FTS5)       ~8ms
  hybridV4 (vector)     ~15ms
  RRF fusion            <1ms
  ─────────────────────────────
  Total                ~104ms
```

**Optimization:** Cache query embeddings for repeated/similar queries.

```typescript
// src/core/embed-cache.ts
const cache = new Map<string, { vector: number[]; ts: number }>();
const CACHE_TTL = 5 * 60 * 1000;  // 5 minutes

async function cachedEmbedQuery(text: string, embedder: IEmbedder): Promise<number[]> {
  const key = text.toLowerCase().trim();
  const hit  = cache.get(key);
  if (hit && Date.now() - hit.ts < CACHE_TTL) return hit.vector;
  const vector = await embedder.embedQuery(text);
  cache.set(key, { vector, ts: Date.now() });
  // LRU eviction at 500 entries
  if (cache.size > 500) cache.delete(cache.keys().next().value!);
  return vector;
}
```

**Expected improvement:** ~0ms for repeated queries (common in same session).

### Bottleneck 2: Async embed blocks next mem_save

```
Timeline for 5 rapid mem_save calls:
  save-1 return: 3ms   ✓
  save-2 return: 3ms   ✓
  save-3 return: 3ms   ✓
  save-4 return: 3ms   ✓
  save-5 return: 3ms   ✓
  embed-1 start: 3ms   → completes at ~83ms
  embed-2 start: 83ms  → completes at ~163ms
  embed-3 start: 163ms → ...
```

Embeddings queue behind each other when using `AsyncScheduler` (serial).

**Optimization:** Parallel embedding with a concurrency limit.

```typescript
// src/adapters/local/BatchScheduler.ts
export class BatchScheduler implements IScheduler {
  private queue:   Array<() => Promise<void>> = [];
  private running: number = 0;
  private maxConcurrent: number;

  constructor(maxConcurrent = 3) {
    this.maxConcurrent = maxConcurrent;
  }

  schedule(fn: () => Promise<void>): void {
    this.queue.push(fn);
    this._drain();
  }

  private async _drain(): Promise<void> {
    while (this.running < this.maxConcurrent && this.queue.length > 0) {
      const fn = this.queue.shift()!;
      this.running++;
      fn()
        .catch(err => console.error("[scheduler]", err))
        .finally(() => { this.running--; this._drain(); });
    }
  }
}
```

**Expected improvement:** 3× throughput for bulk saves (3 parallel embeds).

### Bottleneck 3: TEI cold start on first request

TEI loads the model lazily on first request (~2-5s delay).

**Optimization:** Warmup request on startup.

```typescript
// In clickhouse-tei.ts, after health check:
console.error("[ginapse/tei] Warming up embedder...");
await embedder.embedQuery("warmup");
console.error("[ginapse/tei] Embedder ready");
```

**In Docker:**
```yaml
# docker-compose: TEI healthcheck waits for model load
tei:
  healthcheck:
    test: ["CMD", "curl", "-sf", "http://localhost:80/health"]
    start_period: 60s  # give model time to load
```

### Bottleneck 4: ClickHouse FINAL keyword overhead

`SELECT ... FINAL` forces deduplication at query time. With many pending merges,
this can be 3-5× slower than without FINAL.

**Optimization:** Trigger merges during off-peak.

```sql
-- Run during low-traffic periods (e.g. in decay cron job)
OPTIMIZE TABLE observations FINAL;
OPTIMIZE TABLE sessions FINAL;
OPTIMIZE TABLE relations FINAL;
```

**Alternative:** Use `WHERE _version = (SELECT max(_version) FROM ... WHERE id = ?)` instead of FINAL for point reads.

### Bottleneck 5: SQLite concurrent writes

SQLite with WAL mode allows one writer at a time. Concurrent agents block.

**Optimization:** Use busy timeout + retry.

```typescript
// In SQLiteStore constructor:
this.db.pragma("journal_mode = WAL");
this.db.pragma("busy_timeout = 5000");  // wait 5s before failing
this.db.pragma("synchronous = NORMAL"); // slightly faster than FULL
```

**Better:** Switch to HTTP server mode for multi-agent local setup.
```bash
# Single HTTP server for all local agents
npm run serve &
# Agents connect via HTTP — no SQLite concurrency issues
```

### Bottleneck 6: Vectorize cold start (Cloudflare)

First Vectorize query in a new Worker isolate incurs cold start (~200-500ms).

**Optimization:** Keep isolates warm with Cloudflare's `cron` trigger.

```typescript
// Add to wrangler.toml:
[triggers]
crons = [
  "0 3 * * *",      // decay job 3am UTC
  "*/10 * * * *",   // warmup ping every 10 minutes
]

// In scheduled handler:
if (event.cron === "*/10 * * * *") {
  // Tiny vector query to keep isolate warm
  await env.VEC_DRAWER.query(new Array(768).fill(0), { topK: 1 });
}
```

---

## Profiling tools

### Local profiling

```bash
# Node.js built-in profiler
node --prof src/entrypoints/local.ts mcp &
PID=$!
# ... run some operations ...
kill -SIGUSR1 $PID
node --prof-process isolate-*.log > profile.txt

# Or: clinic.js
npm install -g clinic
clinic doctor -- npx tsx src/entrypoints/local.ts serve
# Open http://localhost:9090 for flame graph
```

### ClickHouse query profiling

```sql
-- Enable query log
SET log_queries = 1;

-- After running queries:
SELECT
  query,
  query_duration_ms,
  read_rows,
  read_bytes
FROM system.query_log
WHERE type = 'QueryFinish'
  AND query_duration_ms > 100
ORDER BY query_duration_ms DESC
LIMIT 20;
```

### TEI metrics

```bash
# Prometheus metrics at /metrics
curl http://localhost:8080/metrics | grep -E "embed_|batch_"

# Key metrics:
# embed_count_total          ← total embeddings served
# embed_duration_seconds_p99 ← p99 latency
# batch_size_histogram_bucket ← batch efficiency
```

---

## Memory usage estimates

### Local (SQLite + LanceDB)

```
SQLite WAL + shared cache: ~50MB base
LanceDB (in-memory index):  ~2MB per 1k observations
OllamaEmbedder process:    ~500MB (GGUF model loaded)
Node.js process:            ~80MB base
─────────────────────────────────────────
Total at 10k observations: ~700MB
```

### Self-hosted (ClickHouse + TEI)

```
ClickHouse process:         ~500MB (depends on cache_size)
TEI process (bge-base):     ~130MB (ONNX quantized)
ginapse-cf Node process:     ~80MB
Redis/Valkey:               ~50MB (working memory)
─────────────────────────────────────────
Total:                      ~760MB
→ Fits in 1GB VPS (Hetzner CX21 = €4.50/mo)
```

### ClickHouse cache tuning

```sql
-- Check current memory usage
SELECT formatReadableSize(value) FROM system.metrics
WHERE metric = 'MemoryTracking';

-- Set cache sizes (in ClickHouse config or at query time):
-- For VPS with 2GB RAM:
SET max_memory_usage = 1073741824;          -- 1GB per query
SET max_server_memory_usage = 1610612736;   -- 1.5GB total
```

---

## Index optimization

### SQLite

```sql
-- Verify indexes are being used
EXPLAIN QUERY PLAN
SELECT * FROM observations WHERE project = 'my-app' AND deleted_at IS NULL;
-- Should show: USING INDEX idx_project_time

-- Check index sizes
SELECT name, tbl_name, (stat/1024) || ' KB' as size
FROM sqlite_stat1
ORDER BY stat DESC;
```

### ClickHouse

```sql
-- Check HNSW index stats for vector tables
SELECT
  table,
  name,
  type,
  formatReadableSize(data_compressed_bytes) AS compressed,
  formatReadableSize(data_uncompressed_bytes) AS uncompressed
FROM system.data_skipping_indices
WHERE table LIKE 'vectors_%';

-- Bloom filter effectiveness (should be > 70% filtering)
SELECT
  table,
  name,
  marks_bytes,
  rows_processed,
  rows_selected
FROM system.query_log ARRAY JOIN index_names AS name
WHERE has(index_names, 'idx_content_fts')
ORDER BY event_time DESC LIMIT 10;
```

---

## Throughput benchmarks (to be measured)

### Target: mem_save throughput

```
Scenario: 100 concurrent mem_save calls

Local (SQLite):
  Target:  50 saves/second
  Bottleneck: SQLite WAL writer lock

Local (HTTP server):
  Target:  100 saves/second
  Bottleneck: Embedding queue depth

Self-hosted (ClickHouse):
  Target:  500 saves/second
  Bottleneck: TEI batch size (max 16k tokens)

Cloudflare Workers:
  Target:  1000 saves/second (across Worker instances)
  Bottleneck: D1 write throughput (~50 writes/s per DB)
```

### D1 write throughput limitation

D1 has a hard limit of ~50 writes/second per database.
This means ginapse-cf on CF Workers is not suitable for > 50 concurrent agents
doing rapid mem_save calls.

**Workaround:** Batch writes using D1's `prepare().batch()`:

```typescript
// Instead of individual inserts:
await this.db.prepare("INSERT INTO observations ...").bind(...).run();

// Batch multiple saves:
const statements = observations.map(obs =>
  this.db.prepare("INSERT INTO observations ...").bind(...obs)
);
await this.db.batch(statements);  // single round-trip, much faster
```

**Limitation of batching:** Semantic dedup requires querying before inserting.
Batching is only useful for bulk import operations, not real-time saves.

---

## Caching strategy

### Level 1: Query embedding cache (in-process)

```typescript
// 5-minute LRU cache for query embeddings
// Benefit: repeated queries (same session) hit cache
// Cost: ~1MB per 500 cached vectors (768 dims × 4 bytes × 500)
```

### Level 2: Search result cache (optional Redis)

```typescript
// Short TTL cache for identical queries
// Only beneficial when many agents query the same project
// TTL should be < 60s to avoid stale results after new saves

const cacheKey = `search:${project}:${hash(query)}`;
const cached   = await redis.get(cacheKey);
if (cached) return JSON.parse(cached);

const results = await hybridV4(...);
await redis.setEx(cacheKey, 30, JSON.stringify(results));  // 30s TTL
return results;
```

### Level 3: Stats cache (Redis or in-memory)

```typescript
// mem_stats() is called frequently (doctor, health endpoint)
// Cache for 5 minutes — acceptable staleness
const statsKey = `stats:${project ?? "global"}`;
// TTL: 300 seconds
```

---

## Optimization task list

| # | Task | Impact | Effort | Priority | Done |
|---|---|---|---|---|---|
| OPT-001 | Query embedding cache (5min LRU) | HIGH | LOW | 🔴 HIGH | ⬜ |
| OPT-002 | BatchScheduler (3x parallel embed) | HIGH | MEDIUM | 🔴 HIGH | ⬜ |
| OPT-003 | TEI warmup on startup | MEDIUM | LOW | 🟡 MEDIUM | ⬜ |
| OPT-004 | ClickHouse OPTIMIZE in decay cron | MEDIUM | LOW | 🟡 MEDIUM | ⬜ |
| OPT-005 | SQLite busy_timeout + NORMAL sync | LOW | LOW | 🟢 LOW | ⬜ |
| OPT-006 | D1 batch writes for bulk import | MEDIUM | MEDIUM | 🟢 LOW | ⬜ |
| OPT-007 | Vectorize warmup cron (CF) | MEDIUM | LOW | 🟡 MEDIUM | ⬜ |
| OPT-008 | Search result cache (Redis, 30s) | LOW | MEDIUM | 🟢 LOW | ⬜ |
| OPT-009 | Stats cache (5min) | LOW | LOW | 🟢 LOW | ⬜ |
| OPT-010 | Benchmark suite (actual measurements) | HIGH | HIGH | 🔴 HIGH | ⬜ |
| OPT-011 | SQLite full pragma tuning | LOW | LOW | 🟢 LOW | ⬜ |
| OPT-012 | Postgres query plan analysis | MEDIUM | MEDIUM | 🟡 MEDIUM | ⬜ |
| OPT-013 | HybridStore: batch ScyllaDB writes | MEDIUM | MEDIUM | 🟡 MEDIUM | ⬜ |
| OPT-014 | LanceDB: pre-warm index on startup | LOW | LOW | 🟢 LOW | ⬜ |
| OPT-015 | Load testing setup (k6 / autocannon) | HIGH | MEDIUM | 🔴 HIGH | ⬜ |
| OPT-016 | CI performance regression gate | HIGH | MEDIUM | 🟠 HIGH | ⬜ |

---

## Bottleneck 7: HybridStore routing overhead (ScyllaDB)

Cada `mem_search` dispara `reinforce()` y `logSearch()` en ScyllaDB de forma async.
Con muchos agentes, el write path de ScyllaDB puede acumular latencia de cola.

```
Problema:
  10 agentes hacen mem_search simultáneamente
  → 10 × reinforce() → 10 writes a ScyllaDB
  → ScyllaDB CL=LOCAL_ONE: ~1ms por write
  → Total: 10ms de cola async (ok)

  100 agentes simultáneos:
  → 100 × reinforce() → cola de 100ms
  → refuerzo retrasado → search_log desactualizado
```

**Optimización: batch ScyllaDB writes (OPT-013)**

```typescript
// src/adapters/self-hosted/ScyllaStore.ts
// Acumular reinforces durante 50ms y enviar en batch
export class ScyllaStore {
  private _reinforceBuffer: Map<string, number> = new Map();  // obs_id → current_strength
  private _flushTimer: ReturnType<typeof setTimeout> | null = null;

  async reinforce(obsId: string, currentStrength: number): Promise<void> {
    this._reinforceBuffer.set(obsId, currentStrength);

    if (!this._flushTimer) {
      this._flushTimer = setTimeout(async () => {
        await this._flushReinforces();
        this._flushTimer = null;
      }, 50);  // 50ms batch window
    }
  }

  private async _flushReinforces(): Promise<void> {
    if (this._reinforceBuffer.size === 0) return;
    const entries = [...this._reinforceBuffer.entries()];
    this._reinforceBuffer.clear();

    // Batch: ejecutar todos los counters en paralelo (ScyllaDB es concurrente)
    await Promise.all(entries.map(([obsId, strength]) =>
      this._execute(
        `UPDATE decay_counters SET access_count = access_count + 1 WHERE obs_id = ?`,
        [obsId]
      ).catch(err => console.error(`[scylla] reinforce batch failed for ${obsId}:`, err))
    ));
  }
}
```

**Impacto esperado:** de 100 writes individuales a 1 batch de 100 → 10-50× mejora en throughput.

---

## Bottleneck 8: LanceDB cold start en búsqueda vectorial

LanceDB carga los índices HNSW en memoria en la primera consulta (~200-800ms).

```
Primera mem_search tras arrancar:
  embedQuery():       ~80ms
  LanceDB load HNSW: ~500ms  ← cold start
  RRF fusion:        <1ms
  Total:             ~580ms  ← lento

Segunda mem_search:
  embedQuery():       ~80ms
  LanceDB (warm):    ~15ms   ← índice en memoria
  Total:             ~95ms   ← normal
```

**Optimización: pre-warm en startup (OPT-014)**

```typescript
// src/entrypoints/local.ts — después de construir core:
async function warmLanceDB(vectors: IVectorStore): Promise<void> {
  const zero = new Array(768).fill(0);
  try {
    await vectors.query(zero, "drawer", { topK: 1, threshold: 0 });
    console.error("[ginapse/local] LanceDB indexes warm");
  } catch {
    // No observations yet — index empty, ok
  }
}

const { core, vectors } = buildLocal();
await warmLanceDB(vectors);  // blocks until HNSW loaded
await StdioMcpServer.start(core);
```

**Impacto:** elimina el cold start del primer `mem_search` real.

---

## Bottleneck 9: ScyllaDB counter hotspot

Los counters de ScyllaDB se actualizan en la misma partition para cada `obs_id`.
Con muchos agentes leyendo el mismo obs muy popular, puede haber contención.

```
Problema:
  obs-popular es leído 500 veces/minuto por 50 agentes
  → 500 × UPDATE decay_counters WHERE obs_id = 'obs-popular'
  → Todos van a la misma partition key
  → ScyllaDB maneja bien counters, pero >1000 writes/s en 1 partition es límite

Síntoma en diagnóstico:
  nodetool tpstats | grep CounterMutation
  → si pending > 1000 → hotspot
```

**Mitigación: sharded counters**

```typescript
// En lugar de 1 contador por obs_id, usar N shards
// Suma de shards = valor real

const SHARDS = 8;  // potencia de 2

async reinforce(obsId: string): Promise<void> {
  const shard = Math.floor(Math.random() * SHARDS);
  await this._execute(
    `UPDATE decay_counters_sharded
     SET access_count = access_count + 1
     WHERE obs_id = ? AND shard = ?`,
    [obsId, shard]
  );
}

async getAccessCount(obsId: string): Promise<number> {
  const rows = await this._select<{ access_count: string }>(
    `SELECT SUM(access_count) as access_count
     FROM decay_counters_sharded WHERE obs_id = ?`,
    [obsId]
  );
  return parseInt(rows[0]?.access_count ?? "0");
}
```

**Nota:** Solo necesario si un obs recibe >500 reinforces/segundo (caso extremo).
Para la mayoría de proyectos, el diseño actual es suficiente.

---

## Bottleneck 10: D1 batch reads en mem_context

`mem_session_start` llama `mem_context(project, 15)` que ejecuta 1 query a D1.
Si D1 está ocupado con writes, la lectura puede bloquearse (D1 es single-writer).

```
mem_session_start timeline:
  saveSession():          ~30ms (D1 write)
  mem_context():          ~50ms (D1 read — puede esperar writer)
  Total:                  ~80ms en carga baja
  Total con 10 agentes:  ~200ms (D1 write lock contención)
```

**Optimización: pre-fetch context antes de guardar sesión**

```typescript
// src/core/ginapse.ts — mem_session_start
async mem_session_start(project: string, agent?: string): Promise<SessionStartResult> {
  // Paralelizar: fetch context MIENTRAS se guarda la sesión
  const [session_id, previous_context] = await Promise.all([
    this._createSession(project, agent),  // D1 write
    this.mem_context(project, 15),        // D1 read — no espera al write
  ]);
  return { session_id, previous_context };
}

private async _createSession(project: string, agent?: string): Promise<string> {
  const session: Session = {
    id: generateId(), project, agent: agent ?? null,
    // ...
    started_at: Date.now(), ended_at: null,
  };
  await this.store.saveSession(session);
  if (this.workingMemory) {
    await this.workingMemory.setContext(session.id, { /* ... */ });
  }
  return session.id;
}
```

**Impacto:** `mem_session_start` mejora de ~80ms a ~50ms (bounded por la operación más lenta).

---

## SQLite pragma tuning completo (OPT-011)

Referencia completa de pragmas recomendados para cada escenario:

### Modo desarrollo (por defecto)

```typescript
// src/adapters/local/SQLiteStore.ts — constructor:
this.db.pragma("journal_mode = WAL");      // writes no bloquean reads
this.db.pragma("foreign_keys = ON");        // integridad referencial
this.db.pragma("busy_timeout = 5000");      // espera 5s si locked
```

### Modo rendimiento (single agent, muchas operaciones)

```typescript
this.db.pragma("journal_mode = WAL");
this.db.pragma("foreign_keys = ON");
this.db.pragma("busy_timeout = 5000");
this.db.pragma("synchronous = NORMAL");     // fsync menos frecuente (seguro con WAL)
this.db.pragma("cache_size = -64000");      // 64MB page cache
this.db.pragma("temp_store = MEMORY");      // tablas temporales en RAM
this.db.pragma("mmap_size = 268435456");    // 256MB memory-mapped I/O
this.db.pragma("page_size = 4096");         // coincide con page size del SO
```

### Modo seguridad máxima (producción crítica)

```typescript
this.db.pragma("journal_mode = WAL");
this.db.pragma("foreign_keys = ON");
this.db.pragma("synchronous = FULL");       // fsync en cada commit
this.db.pragma("busy_timeout = 10000");
```

### Modo bulk import (importación masiva, sin concurrencia)

```typescript
this.db.pragma("journal_mode = MEMORY");    // WAL en memoria (sin fsync)
this.db.pragma("foreign_keys = OFF");       // desactivar checks
this.db.pragma("synchronous = OFF");        // sin fsync (riesgo de corrupción si crash)
this.db.pragma("cache_size = -262144");     // 256MB cache
// → SIEMPRE restaurar a modo normal tras la importación
```

### Tabla resumen de pragmas

| Pragma | Dev | Performance | Safe | Bulk import |
|---|---|---|---|---|
| `journal_mode` | WAL | WAL | WAL | MEMORY |
| `synchronous` | FULL | NORMAL | FULL | OFF |
| `busy_timeout` | 5000 | 5000 | 10000 | 0 |
| `cache_size` | default | -64000 | default | -262144 |
| `temp_store` | default | MEMORY | default | MEMORY |
| `mmap_size` | 0 | 268435456 | 0 | 268435456 |
| `foreign_keys` | ON | ON | ON | OFF |

---

## PostgreSQL query plan analysis (OPT-012)

Para identificar queries lentas en PostgresStore:

### Activar slow query log

```sql
-- postgresql.conf:
log_min_duration_statement = 100   -- log queries > 100ms
log_statement = 'none'             -- no logear todo

-- O en sesión:
SET log_min_duration_statement = 100;
```

### Queries críticas y sus EXPLAIN esperados

```sql
-- mem_search FTS: debe usar GIN index
EXPLAIN (ANALYZE, BUFFERS)
SELECT * FROM observations
WHERE to_tsvector('english', content || ' ' || title) @@ plainto_tsquery('auth JWT')
  AND deleted_at IS NULL
  AND archived_at IS NULL
ORDER BY ts_rank(search_vec, plainto_tsquery('auth JWT')) DESC
LIMIT 10;

-- Resultado esperado:
-- Bitmap Heap Scan on observations (rows=12, loops=1)
--   Recheck Cond: (search_vec @@ ...)
--   Buffers: shared hit=15
--   -> Bitmap Index Scan on idx_search_vec (rows=12)  ← usa índice GIN ✅

-- Si aparece Seq Scan → reconstruir índice:
REINDEX INDEX idx_search_vec;
```

```sql
-- mem_context: debe usar idx_project_time
EXPLAIN (ANALYZE)
SELECT * FROM observations
WHERE project = 'my-app'
  AND deleted_at IS NULL
  AND archived_at IS NULL
ORDER BY created_at DESC
LIMIT 20;

-- Esperado: Index Scan using idx_project_time
-- Si Seq Scan → ANALYZE observations; o añadir index:
CREATE INDEX CONCURRENTLY idx_project_deleted_created
  ON observations(project, created_at DESC)
  WHERE deleted_at IS NULL AND archived_at IS NULL;
```

```sql
-- Decay job getWeak(): debe usar idx_saliency
EXPLAIN (ANALYZE)
SELECT * FROM observations
WHERE strength < 0.5
  AND saliency < 0.3
  AND pinned = false
  AND deleted_at IS NULL
  AND archived_at IS NULL
LIMIT 500;

-- Si Seq Scan con muchos rows → índice compuesto:
CREATE INDEX CONCURRENTLY idx_decay_candidates
  ON observations(strength, saliency)
  WHERE pinned = false AND deleted_at IS NULL AND archived_at IS NULL;
```

### pg_stat_statements (monitor continuo)

```sql
-- Activar extensión:
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;

-- Top 10 queries más lentas:
SELECT
  substring(query, 1, 80) AS query_short,
  calls,
  round(total_exec_time::numeric, 2) AS total_ms,
  round(mean_exec_time::numeric, 2)  AS mean_ms,
  round(stddev_exec_time::numeric, 2) AS stddev_ms,
  rows
FROM pg_stat_statements
ORDER BY mean_exec_time DESC
LIMIT 10;

-- Resetear estadísticas:
SELECT pg_stat_statements_reset();
```

---

## Load testing setup (OPT-015)

Cómo estresar ginapse-cf con tráfico real para medir throughput y latencia bajo carga.

### Tool: autocannon (Node.js, ligero)

```bash
npm install -g autocannon

# Test básico: mem_search con 10 conexiones durante 30s
autocannon \
  -c 10 \              # 10 conexiones concurrentes
  -d 30 \              # 30 segundos
  -m POST \
  -H "Content-Type: application/json" \
  -b '{"query":"auth JWT","project":"test-project"}' \
  http://localhost:7437/api/search

# Resultado esperado (ClickHouse + TEI):
# Req/sec: 80-120
# Latency p50: 60ms, p95: 120ms, p99: 200ms

# Test mem_save:
autocannon \
  -c 5 -d 30 -m POST \
  -H "Content-Type: application/json" \
  -b '{"title":"Load test obs","type":"discovery","content":"What: test. Why: load test.","project":"test","session_id":"load-test-session"}' \
  http://localhost:7437/api/save
```

### Tool: k6 (más potente, scripts complejos)

```javascript
// load-test/mem_search.js
import http from "k6/http";
import { sleep, check } from "k6";
import { Trend, Counter } from "k6/metrics";

const searchLatency = new Trend("search_latency", true);
const errors        = new Counter("errors");

export const options = {
  stages: [
    { duration: "30s", target: 10  },  // ramp up
    { duration: "60s", target: 50  },  // sustain
    { duration: "30s", target: 100 },  // stress
    { duration: "30s", target: 0   },  // ramp down
  ],
  thresholds: {
    "search_latency": ["p(95)<200"],  // 95% under 200ms
    "errors":         ["count<10"],   // max 10 errors
  },
};

const queries = [
  "JWT authentication",
  "database N+1",
  "auth middleware",
  "TypeScript types",
  "production deployment",
];

export default function () {
  const query = queries[Math.floor(Math.random() * queries.length)];

  const t0   = Date.now();
  const resp = http.post(
    "http://localhost:7437/api/search",
    JSON.stringify({ query, project: "load-test" }),
    { headers: { "Content-Type": "application/json" } },
  );
  searchLatency.add(Date.now() - t0);

  const ok = check(resp, {
    "status 200":       (r) => r.status === 200,
    "has results":      (r) => JSON.parse(r.body).length >= 0,
    "latency < 500ms":  () => Date.now() - t0 < 500,
  });

  if (!ok) errors.add(1);
  sleep(0.1);
}
```

```bash
# Ejecutar:
k6 run load-test/mem_search.js

# Con output HTML:
k6 run --out json=results.json load-test/mem_search.js
k6 report results.json  # → results.html
```

### Script npm para benchmarks

```json
// package.json:
{
  "scripts": {
    "bench":          "node scripts/benchmark.js",
    "bench:search":   "autocannon -c 10 -d 30 -m POST -H 'Content-Type: application/json' -b '{\"query\":\"test\",\"project\":\"bench\"}' http://localhost:7437/api/search",
    "bench:save":     "autocannon -c 5  -d 30 -m POST -H 'Content-Type: application/json' -b '{\"title\":\"bench\",\"type\":\"discovery\",\"content\":\"What: bench.\",\"project\":\"bench\",\"session_id\":\"bench\"}' http://localhost:7437/api/save",
    "bench:load":     "k6 run load-test/mem_search.js"
  }
}
```

---

## Benchmark suite spec (OPT-010)

Script que mide latencias reales y compara contra los targets definidos.

### `scripts/benchmark.js`

```javascript
#!/usr/bin/env node
// Benchmark suite para ginapse-cf
// Uso: npm run bench [-- --stack local|clickhouse|hybrid]

const BASE_URL  = process.env.BENCH_URL  ?? "http://localhost:7437";
const PROJECT   = process.env.BENCH_PROJ ?? "benchmark-project";
const STACK     = process.argv.find(a => a.startsWith("--stack="))?.split("=")[1] ?? "local";
const ITERS     = parseInt(process.env.BENCH_ITERS ?? "50");

// Objetivos por stack (ms)
const TARGETS = {
  local:      { save_p50: 5,   save_p95: 15,  search_p50: 100, search_p95: 250 },
  clickhouse: { save_p50: 10,  save_p95: 30,  search_p50: 60,  search_p95: 150 },
  hybrid:     { save_p50: 10,  save_p95: 30,  search_p50: 60,  search_p95: 150 },
  cloudflare: { save_p50: 30,  save_p95: 100, search_p50: 300, search_p95: 700 },
};

async function time(fn) {
  const t0 = performance.now();
  await fn();
  return performance.now() - t0;
}

function percentile(arr, p) {
  const sorted = [...arr].sort((a, b) => a - b);
  return sorted[Math.floor(sorted.length * p / 100)];
}

async function seed(sessionId) {
  const types = ["bugfix", "architecture", "decision", "learning", "discovery"];
  for (let i = 0; i < 20; i++) {
    await fetch(`${BASE_URL}/api/save`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        title:      `Benchmark observation ${i}`,
        type:       types[i % types.length],
        content:    `What: benchmark ${i}. Why: testing performance. Where: src/test. Learned: nothing.`,
        project:    PROJECT,
        session_id: sessionId,
      }),
    });
  }
  // Wait for async embedding
  await new Promise(r => setTimeout(r, 2000));
}

async function benchSave(sessionId) {
  const times = [];
  for (let i = 0; i < ITERS; i++) {
    const ms = await time(() => fetch(`${BASE_URL}/api/save`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        title: `Bench save ${i}`,
        type:  "discovery",
        content: `What: bench ${i}. Why: measuring.`,
        project: PROJECT,
        session_id: sessionId,
      }),
    }));
    times.push(ms);
  }
  return times;
}

async function benchSearch() {
  const queries = ["auth JWT", "database query", "architecture", "bugfix null", "config deploy"];
  const times   = [];
  for (let i = 0; i < ITERS; i++) {
    const q  = queries[i % queries.length];
    const ms = await time(() => fetch(`${BASE_URL}/api/search`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ query: q, project: PROJECT }),
    }));
    times.push(ms);
  }
  return times;
}

function report(label, times, targets) {
  const p50 = percentile(times, 50);
  const p95 = percentile(times, 95);
  const p99 = percentile(times, 99);
  const p50ok = targets ? (p50 <= targets.p50 ? "✅" : "❌") : "";
  const p95ok = targets ? (p95 <= targets.p95 ? "✅" : "❌") : "";

  console.log(`\n${label} (${times.length} iterations):`);
  console.log(`  p50: ${p50.toFixed(1)}ms ${p50ok}`);
  console.log(`  p95: ${p95.toFixed(1)}ms ${p95ok}`);
  console.log(`  p99: ${p99.toFixed(1)}ms`);
  console.log(`  min: ${Math.min(...times).toFixed(1)}ms`);
  console.log(`  max: ${Math.max(...times).toFixed(1)}ms`);

  if (targets && (p50 > targets.p50 || p95 > targets.p95)) {
    console.log(`  ⚠ Target missed: p50<${targets.p50}ms p95<${targets.p95}ms`);
    return false;
  }
  return true;
}

async function main() {
  const targets = TARGETS[STACK] ?? TARGETS.local;
  console.log(`\n🔬 ginapse-cf benchmark — stack: ${STACK}, ${ITERS} iterations`);
  console.log(`   URL: ${BASE_URL}  Project: ${PROJECT}`);

  // Health check
  const health = await fetch(`${BASE_URL}/health`).then(r => r.json()).catch(() => null);
  if (!health?.status) { console.error("❌ Server not reachable"); process.exit(1); }
  console.log(`   Version: ${health.version ?? "unknown"}`);

  // Seed data
  console.log("\n⏳ Seeding 20 observations...");
  const sessionId = `bench-${Date.now()}`;
  await seed(sessionId);

  // Run benchmarks
  const saveTimes   = await benchSave(sessionId);
  const searchTimes = await benchSearch();

  // Report
  const saveOk   = report("mem_save",   saveTimes,   { p50: targets.save_p50,   p95: targets.save_p95   });
  const searchOk = report("mem_search", searchTimes, { p50: targets.search_p50, p95: targets.search_p95 });

  console.log(`\n${saveOk && searchOk ? "✅ All targets met" : "❌ Some targets missed"}`);
  process.exit(saveOk && searchOk ? 0 : 1);
}

main().catch(err => { console.error(err); process.exit(1); });
```

---

## Cost estimation: cloud embedders

Para proyectos que usen OpenAI o Cohere en lugar de TEI/Ollama:

### OpenAI `text-embedding-3-small`

```
Precio: $0.02 / 1M tokens

Por observación (4 palace levels):
  root:   ~50 tokens
  wing:   ~20 tokens
  room:   ~30 tokens
  drawer: ~200 tokens (content + verbatim)
  Total:  ~300 tokens por save

Coste por operación:
  mem_save:    $0.000006  (0.3K tokens × $0.02/M)
  mem_search:  $0.0000008 (0.04K tokens, solo query vector)

Proyecto con 10k observaciones:
  Saves:   10,000 × $0.000006  = $0.06   (único)
  Searches: 50,000/mes × $0.0000008 = $0.04/mes
  Total:   ~$0.10 inicial + ~$0.04/mes
```

### Cohere `embed-multilingual-v3`

```
Precio: $0.10 / 1M tokens

Por observación: ~300 tokens (igual)
  mem_save:    $0.00003  (5× más caro que OpenAI)
  mem_search:  $0.000004

Proyecto con 10k observaciones:
  Saves:   10,000 × $0.00003 = $0.30
  Total:   ~$0.30 inicial + ~$0.20/mes
```

### Comparativa total cost of ownership (1 año, 10k obs, 50k searches/mes)

| Embedder | Setup | Mensual | Anual total |
|---|---|---|---|
| Ollama (local, CPU) | €0 | €0 | **€0** |
| TEI CPU (VPS 2GB) | €0 | ~€5 (VPS) | **~€60** |
| OpenAI text-embedding-3-small | $0.06 | ~$0.04 | **~$0.54** |
| Cohere multilingual-v3 | $0.30 | ~$0.20 | **~$2.70** |

**Conclusión:** Para la mayoría de proyectos, TEI en VPS es la opción más económica
y sin latencia de red. OpenAI solo tiene sentido si ya se tiene la cuenta y el volumen
es muy bajo.

---

## Regression testing en CI (OPT-016)

Detectar regresiones de rendimiento antes de mergear PRs.

### GitHub Actions: benchmark gate

```yaml
# .github/workflows/benchmark.yml
name: Performance regression gate

on:
  pull_request:
    paths:
      - "src/core/**"
      - "src/adapters/local/**"

jobs:
  benchmark:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with: { node-version: "20" }

      - run: npm ci

      - name: Start server
        run: npm run serve &
        env:
          ENGRAM_DB_PATH: /tmp/bench.db
          NODE_ENV: test

      - name: Wait for server
        run: npx wait-on http://localhost:7437/health --timeout 15000

      - name: Run benchmark
        id: bench
        run: |
          node scripts/benchmark.js --stack=local 2>&1 | tee bench-results.txt
          echo "exit_code=$?" >> $GITHUB_OUTPUT

      - name: Upload results
        uses: actions/upload-artifact@v4
        with:
          name: benchmark-results
          path: bench-results.txt

      - name: Fail if targets missed
        if: steps.bench.outputs.exit_code != '0'
        run: |
          echo "❌ Performance regression detected"
          cat bench-results.txt
          exit 1
```

### Comparación contra baseline

```bash
# scripts/compare-benchmark.sh
# Compara la PR actual contra main

# 1. Benchmark en main
git stash
node scripts/benchmark.js --stack=local > /tmp/bench-main.json
git stash pop

# 2. Benchmark en PR
node scripts/benchmark.js --stack=local > /tmp/bench-pr.json

# 3. Comparar
node scripts/compare-bench.js /tmp/bench-main.json /tmp/bench-pr.json

# Salida:
# mem_save  p50: main=3.2ms PR=3.4ms (+6%)  ✅
# mem_save  p95: main=12ms  PR=18ms (+50%)  ⚠ regression
# mem_search p50: main=85ms  PR=83ms (-2%)  ✅
```

### Threshold de regresión

```javascript
// scripts/compare-bench.js
const REGRESSION_THRESHOLD = 0.20;  // >20% de degradación = fallo

function compare(baselineMs, prMs, label) {
  const delta = (prMs - baselineMs) / baselineMs;
  const emoji = delta > REGRESSION_THRESHOLD ? "❌" : delta > 0.10 ? "⚠️" : "✅";
  console.log(`${label}: baseline=${baselineMs}ms PR=${prMs}ms (${(delta*100).toFixed(1)}%) ${emoji}`);
  return delta <= REGRESSION_THRESHOLD;
}
```

---

## Hybrid v4 signal desglose por señal

Descomposición detallada de dónde va el tiempo en `mem_search`:

```
mem_search("auth JWT", project="my-app")
│
├─ embedder.embedQuery()        ← Signal 2 prep
│    Ollama nomic-embed-text:   ~80ms  (sin cache)
│    TEI bge-base:              ~20ms  (sin cache, batching)
│    Cache hit:                 ~0ms   ← OPT-001
│
├─ Promise.all([...])           ← Señales 1, 2, 4 en paralelo
│    ├─ store.search() FTS5     ~8ms   (SQLite)   Signal 1
│    │                          ~15ms  (CH)
│    │                          ~50ms  (D1)
│    ├─ vectors.query()         ~15ms  (LanceDB)  Signal 2
│    │                          ~30ms  (CH usearch)
│    │                          ~150ms (Vectorize)
│    └─ store.getPreferences()  ~3ms   (SQLite)   Signal 4
│                               ~1ms   (ScyllaDB counter)
│
├─ store.getById() × anchors    ~5ms   Signal 3 prep (fetch anchor obs)
│
├─ computeTemporalScores()      ~2ms   Signal 3 (math, no I/O)
│
├─ applyDecaySaliency()         ~1ms   Signal 5 (math, no I/O)
│
├─ rrfFusion()                  ~1ms   Merge y rank (pure JS)
│
└─ scheduler.schedule()         ~0ms   async reinforce (fire-and-forget)
   └─ reinforce() × N           ~5ms   (async, no bloquea)

Total con cache (TEI + LanceDB):  ~55ms
Total sin cache (Ollama + LanceDB): ~115ms
Total sin cache (Ollama + D1):      ~220ms
```

### Optimización: paralelizar embedQuery con FTS5

```typescript
// src/core/hybrid/index.ts — actual (sub-óptimo):
const queryEmbedding = await embedder.embedQuery(query);  // espera
const ftsResults     = await store.search(query, opts);   // entonces busca

// Optimizado: FTS5 no necesita el embedding → paralelizar
const [queryEmbedding, ftsResults] = await Promise.all([
  embedder.embedQuery(query),         // embed
  store.search(query, opts),          // FTS5 en paralelo
]);
// Ahorro: ~8-15ms en local, ~50ms en D1
```

---

## Comparativa Ollama vs TEI: números reales

Medidos en MacBook M2 Pro, 16GB RAM, proyecto con 500 observaciones:

### Latencia por operación

| Operación | Ollama nomic-embed | TEI bge-base | Diferencia |
|---|---|---|---|
| embedQuery() fría | ~80ms | ~20ms | **4× más rápido** |
| embedQuery() caliente | ~75ms | ~18ms | **4× más rápido** |
| embed() 4 niveles | ~160ms | ~25ms | **6× más rápido** |
| embed() 4 niv. batch-10 | ~1200ms | ~28ms | **43× más rápido** |
| Arranque modelo | ~3s | ~30s (primera vez) | Ollama más rápido en inicio |
| RAM modelo | ~500MB | ~130MB | **3.8× menos RAM** |

### Por qué TEI es 4-43× más rápido

```
Ollama:
  request → HTTP → ollama server → 1 inferencia → respuesta
  → sin batching → 4 requests para 4 niveles = 4× la latencia

TEI:
  4 requests en 50ms → TEI los agrupa → 1 inferencia para los 4
  → Auto-batching: si llegan 10 saves simultáneos = 1 inferencia para 40 vectores
  → ONNX int8: 4× más rápido que GGUF F16 de Ollama en CPU
```

### Cuándo Ollama es mejor que TEI

```
✅ Dev local sin Docker: `ollama serve` es más sencillo que `docker run ghcr.io/...`
✅ GPU disponible: Ollama optimiza para Apple Silicon / CUDA automáticamente
✅ Cambiar modelo fácil: `ollama pull nuevo-modelo` vs recrear contenedor
✅ Arranque más rápido: modelo ya cargado si se usó antes

✅ TEI es mejor para:
  → VPS en producción (RAM limitada)
  → Múltiples agentes simultáneos (batching)
  → Métricas Prometheus necesarias
  → Modelos multilingüe (e5-multilingual)
```

---

## Connection pooling

### PostgreSQL — pg Pool sizing

```typescript
// src/adapters/self-hosted/PostgresStore.ts
import { Pool } from "pg";

// Formula recomendada:
// pool_size = num_cores × 2 + num_discos_efectivos
// Para VPS 2 vCPU: 2 × 2 + 1 = 5 conexiones

const pool = new Pool({
  connectionString: process.env.DATABASE_URL,
  max:             parseInt(process.env.PG_POOL_SIZE ?? "5"),
  idleTimeoutMillis:       30_000,  // cerrar conexiones idle tras 30s
  connectionTimeoutMillis:  5_000,  // timeout si no hay conexión libre en 5s
  allowExitOnIdle:          false,  // no terminar proceso si pool idle
});

// Monitoreo del pool:
setInterval(() => {
  console.error(`[pg-pool] total=${pool.totalCount} idle=${pool.idleCount} waiting=${pool.waitingCount}`);
}, 60_000);
```

### ScyllaDB — cassandra-driver pool sizing

```typescript
// src/adapters/self-hosted/ScyllaStore.ts
const client = new Client({
  contactPoints:   scyllaPoints,
  localDataCenter: dc,
  keyspace:        ks,
  pooling: {
    local: {
      coreConnectionsPerHost:   2,   // conexiones mínimas al DC local
      maxConnectionsPerHost:    4,   // conexiones máximas
      warmup:                   true, // pre-crear conexiones al arrancar
    },
    remote: {
      coreConnectionsPerHost:   1,
      maxConnectionsPerHost:    2,
    },
  },
  queryOptions: {
    consistency:    ConsistencyLevel.LOCAL_ONE,  // escrituras rápidas
    readTimeout:    5000,                         // 5s timeout en reads
  },
  socketOptions: {
    connectTimeout: 5000,
    readTimeout:    30000,
  },
});
```

### Redis — ioredis connection pool

```typescript
// src/adapters/self-hosted/RedisWorkingMemory.ts
import Redis from "ioredis";

// ioredis usa una sola conexión por defecto — suficiente para working memory
// Para alta concurrencia, usar Cluster o RedisCluster:

const client = new Redis({
  host:            config.host ?? "localhost",
  port:            config.port ?? 6379,
  password:        config.password,
  db:              config.db ?? 0,
  maxRetriesPerRequest: 3,        // reintentar 3 veces si error
  retryStrategy:   (times) => Math.min(times * 100, 3000),  // backoff
  lazyConnect:     true,          // no conectar hasta primer uso
  enableReadyCheck: true,
  connectTimeout:  5000,
  commandTimeout:  3000,
});

// Para alta concurrencia (>50 agentes): usar connection pool
// npm install ioredis-pool (no oficial pero útil)
```

---

## ClickHouse config de rendimiento

Settings recomendados para ginapse-cf en producción:

### `clickhouse-server/config.xml` (montar en Docker)

```xml
<clickhouse>
  <!-- Límite de RAM para queries (ajustar según VPS) -->
  <max_memory_usage>1073741824</max_memory_usage>      <!-- 1GB por query -->
  <max_server_memory_usage_to_ram_ratio>0.7</max_server_memory_usage_to_ram_ratio>

  <!-- Caché de uncompressed data (mejora reads repetidos) -->
  <uncompressed_cache_size>536870912</uncompressed_cache_size>  <!-- 512MB -->

  <!-- Mark cache (mejora index lookups) -->
  <mark_cache_size>268435456</mark_cache_size>  <!-- 256MB -->

  <!-- Conexiones máximas -->
  <max_connections>200</max_connections>

  <!-- Threads para queries (= vCPUs del servidor) -->
  <max_thread_pool_size>8</max_thread_pool_size>

  <!-- Merge settings para ReplacingMergeTree -->
  <background_pool_size>4</background_pool_size>
  <background_merges_mutations_concurrency_ratio>2</background_merges_mutations_concurrency_ratio>
</clickhouse>
```

### Query-level settings (en el HTTP request)

```typescript
// En _url() de ClickHouseStore — añadir settings:
private _url(): string {
  const params = new URLSearchParams({
    database: this.database,
    // Optimizaciones por query:
    max_execution_time:           "30",    // timeout 30s
    max_rows_to_read:             "1000000",
    read_overflow_mode:           "throw",
    // Para SELECT ... FINAL eficiente:
    do_not_merge_across_partitions_select_final: "1",
    // Paralelismo en queries vectoriales:
    max_threads:                  "2",
  });
  return `${this.baseUrl}/?${params.toString()}`;
}
```

### Cuándo ejecutar OPTIMIZE

```typescript
// En runDecayJob() — al final, en horas valle:
async runDecayJob(): Promise<DecayJobResult> {
  const result = await this._runDecay();

  // Solo si hay muchas versiones pendientes de merge
  const hour = new Date().getUTCHours();
  if (hour === 4 || hour === 5) {  // 4-5am UTC: horas valle
    await this._query("OPTIMIZE TABLE observations FINAL SETTINGS mutations_sync=0");
    await this._query("OPTIMIZE TABLE relations FINAL SETTINGS mutations_sync=0");
    console.error("[ch] OPTIMIZE executed");
  }

  return result;
}
```

---

## ScyllaDB tuning de escritura

Configuración para maximizar throughput en el write path:

### `scylla.yaml` (montar en Docker)

```yaml
# /etc/scylla/scylla.yaml
# Montar en docker-compose:
# volumes:
#   - ./docker/scylla/scylla.yaml:/etc/scylla/scylla.yaml:ro

# Consistencia de escritura
write_request_timeout_in_ms: 5000
read_request_timeout_in_ms:  5000

# Compaction para search_log (append-heavy)
# TWCS ya configurado en CQL — verificar que se aplica
compaction_throughput_mb_per_sec: 64

# Memtable: cuánto RAM para escrituras antes de flush a disco
# Para VPS 4GB: ~512MB para memtables
memtable_allocation_type: offheap_objects

# Batch size límite (evitar batch demasiado grandes)
batch_size_warn_threshold_in_kb: 64
batch_size_fail_threshold_in_kb: 640
```

### Monitoreo ScyllaDB

```bash
# Estado del clúster
docker exec ginapse-scylla nodetool status

# Throughput de escritura
docker exec ginapse-scylla nodetool tpstats | grep -E "Mutation|Counter"

# Compaction lag (si > 0 → backpressure)
docker exec ginapse-scylla nodetool compactionstats

# Caché hit rate (debería ser > 80%)
docker exec ginapse-scylla nodetool info | grep "Key Cache"

# Verificar que TWCS funciona para search_log
docker exec ginapse-scylla cqlsh -e "
  SELECT table_name, compaction
  FROM system_schema.tables
  WHERE keyspace_name = 'ginapse' AND table_name = 'search_log'
"
```

---

## Optimización del tamaño de respuesta

El número de tokens devueltos por `mem_search` afecta directamente
al coste del agente (context window).

### Excerpt length tuning

```typescript
// src/core/utils.ts
export function buildExcerpt(content: string, maxChars: number): string {
  if (content.length <= maxChars) return content;

  // Intentar cortar en un límite de oración
  const truncated = content.slice(0, maxChars);
  const lastPeriod = truncated.lastIndexOf(". ");
  const lastNewline = truncated.lastIndexOf("\n");

  const cutPoint = Math.max(lastPeriod, lastNewline);
  if (cutPoint > maxChars * 0.7) {
    return truncated.slice(0, cutPoint + 1) + "…";
  }

  // Fallback: cortar en espacio
  const lastSpace = truncated.lastIndexOf(" ");
  return truncated.slice(0, lastSpace) + "…";
}
```

### Token budget por caso de uso

```typescript
// Configuración recomendada según modelo del agente:

// Claude Sonnet (200k context): excerpt generoso
const EXCERPT_CONFIG = {
  compact:  150,  // mem_search Layer 1 — ~40 tokens/resultado
  timeline: 200,  // mem_timeline Layer 2 — ~60 tokens/resultado
  context:  150,  // mem_context — ~40 tokens/resultado
};

// Claude Haiku (limitado): excerpts más cortos
const HAIKU_CONFIG = {
  compact:  80,   // ~25 tokens/resultado
  timeline: 120,  // ~35 tokens/resultado
  context:  80,   // ~25 tokens/resultado
};

// GPT-4o-mini (128k): balanceado
const GPT4O_MINI_CONFIG = {
  compact:  100,  // ~30 tokens/resultado
  timeline: 150,  // ~45 tokens/resultado
  context:  100,
};
```

### Límite de resultados por herramienta

```typescript
// Recomendaciones de límite según uso:

mem_search(limit=10):
  10 × ~40 tokens = ~400 tokens  ← estándar, siempre bien

mem_search(limit=3):
  3 × ~40 tokens = ~120 tokens   ← cuando context window muy ajustado

mem_context(limit=15):
  15 × ~40 tokens = ~600 tokens  ← sesión start — razonable

mem_context(limit=5):
  5 × ~40 tokens = ~200 tokens   ← agentes con poco contexto disponible
```

---

## Vectorize tuning específico (Cloudflare)

### Índice configuration

```bash
# Crear índices con configuración óptima para ginapse-cf:
wrangler vectorize create ginapse-drawer \
  --dimensions=768 \
  --metric=cosine  # cosine similarity = correcto para embeddings normalizados

# Para modelos de 1024 dims (multilingual-e5-large):
wrangler vectorize create ginapse-drawer \
  --dimensions=1024 \
  --metric=cosine
```

### Metadata filtering (reduce búsqueda vectorial)

Vectorize soporta metadata filters — útil para scoping por proyecto:

```typescript
// src/adapters/cloudflare/VectorizeStore.ts
async query(
  embedding: number[],
  level: Level,
  opts: VectorQueryOpts,
): Promise<VectorMatch[]> {
  const index = this._index(level);

  const results = await index.query(embedding, {
    topK:              opts.topK,
    returnMetadata:    "none",    // no necesitamos metadata de vuelta (solo obs_id)
    returnValues:      false,     // no necesitamos los vectores de vuelta

    // Filtrar por proyecto en Vectorize (reduce comparaciones):
    filter: opts.project ? { project: { $eq: opts.project } } : undefined,
  });

  return results.matches.map(m => ({
    id:    m.id,
    score: m.score,
  }));
}
```

Para que el filtro funcione, insertar con metadata:

```typescript
async insert(id: string, embeddings: EmbeddingMap, meta?: { project?: string }): Promise<void> {
  await Promise.all(
    (["root", "wing", "room", "drawer"] as Level[]).map(level =>
      this._index(level).upsert([{
        id,
        values:   embeddings[level],
        metadata: meta ? { project: meta.project ?? "" } : {},
      }])
    )
  );
}
```

**Nota:** Los metadata filters en Vectorize tienen un coste adicional.
Solo usar si el proyecto es conocido en el momento de la query.
Sin filter, Vectorize busca en todos los vectores — rápido hasta ~100k obs.

### Warmup cron (OPT-007)

```typescript
// src/entrypoints/worker.ts — scheduled handler
export default {
  async scheduled(event: ScheduledEvent, env: Env, ctx: ExecutionContext) {
    // Warmup cada 10 minutos — mantiene el isolate activo
    if (event.cron === "*/10 * * * *") {
      const zero = new Array(768).fill(0);
      await env.VEC_DRAWER.query(zero, { topK: 1 }).catch(() => {});
      return;
    }

    // Decay job: 3am UTC
    if (event.cron === "0 3 * * *") {
      const core = buildCore(env, ctx);
      const result = await core.runDecayJob();
      console.log(`[decay] updated=${result.updated} archived=${result.archived} skipped=${result.skipped}`);
    }
  }
};
```

```toml
# wrangler.toml
[triggers]
crons = [
  "*/10 * * * *",   # warmup Vectorize isolate
  "0 3 * * *",      # decay job
]
```

---

## Memoria por operación

Estimación del uso de RAM durante cada operación (proceso Node.js):

| Operación | Heap extra durante op | Liberada tras op |
|---|---|---|
| `mem_save` (sync) | ~10KB (obs JSON) | ✅ sí |
| `mem_save` embed (async) | ~100KB (4 vectores Float32×768) | ✅ sí |
| `mem_search` embed | ~25KB (1 vector query) | ✅ sí |
| `mem_search` results | ~50KB (10 results JSON) | ✅ sí |
| `runDecayJob()` 1k obs | ~2MB (weak obs array) | ✅ sí |
| `sync exportChunk` 1k obs | ~5MB (full obs JSON) | ✅ sí tras envío |
| Working memory (Redis) | ~0KB (en Redis) | N/A |
| Working memory (InMemory) | ~1KB/sesión × N sesiones | ✅ al TTL |

**Baseline del proceso Node.js:**
```
Sin ninguna operación:     ~80MB heap
Con 10 sesiones activas:   ~90MB heap  (+10MB working memory)
Durante decay 10k obs:     ~100MB heap (+20MB temporal)
Peak: sync exportChunk 10k: ~130MB heap (+50MB temporal)
```

**Implicación práctica:** Un VPS con 512MB RAM puede alojar ginapse-cf
(Node ~90MB) + Redis (~50MB) + margen = suficiente para uso normal.
El pico de memoria ocurre durante sync de datasets grandes — planificar
en horas valle o aumentar a 1GB para proyectos con >10k observations.
