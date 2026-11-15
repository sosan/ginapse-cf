# SDD-005 — Infrastructure & Operations

**Scope:** All versions  
**Theme:** Deployment, monitoring, scaling, disaster recovery  
**Status:** 🔄 Partially implemented

---

## Current infrastructure state

### What's deployed

```
✅ Local:          SQLite + LanceDB + Ollama (fully working)
✅ CF Workers:     D1 + Vectorize + Workers AI + Durable Objects
✅ CH + TEI:       ClickHouseStore + TEIEmbedder (docker-compose ready)
✅ Hybrid single:  ClickHouse + ScyllaDB + TEI (docker-compose ready)
⚠️ Hybrid multi:  Multi-region compose exists, not fully tested
⚠️ Self-hosted:   Postgres + Qdrant compose not complete
```

### What's missing operationally

```
❌ Health endpoint doesn't expose enough signals
❌ No structured logging (console.error only)
❌ No metrics export (Prometheus) from ginapse-cf itself
❌ No backup/restore tooling
❌ No rate limiting on HTTP API
❌ No request tracing (no correlation IDs)
❌ Decay cron not tested in production CF
❌ Vectorize index rehydration after data loss not documented
```

---

## INFRA-001 — Structured logging

**Priority:** HIGH  
**Affects:** All entrypoints

### Problem

All logging is `console.error(...)`. In production this is useless for debugging.

### Spec

```typescript
// src/core/logger.ts
interface LogEntry {
  level:       "debug" | "info" | "warn" | "error";
  msg:         string;
  ts:          number;
  session_id?: string;
  obs_id?:     string;
  project?:    string;
  duration_ms?: number;
  error?:      string;
  [key: string]:  unknown;
}

interface ILogger {
  debug(msg: string, ctx?: Record<string, unknown>): void;
  info(msg: string,  ctx?: Record<string, unknown>): void;
  warn(msg: string,  ctx?: Record<string, unknown>): void;
  error(msg: string, ctx?: Record<string, unknown>): void;
  child(ctx: Record<string, unknown>): ILogger;
}

// Default implementation — structured JSON to stdout
class JsonLogger implements ILogger {
  constructor(private context: Record<string, unknown> = {}) {}

  info(msg: string, ctx?: Record<string, unknown>): void {
    process.stdout.write(JSON.stringify({
      level: "info", msg, ts: Date.now(),
      ...this.context, ...ctx,
    }) + "\n");
  }
  // etc.
}

// CF Workers implementation — uses console.log (Workers captures it)
class WorkersLogger implements ILogger { ... }
```

### Where to inject

```typescript
// GinapseCore receives optional logger
class GinapseCore {
  constructor(
    private store:          IStore,
    private vectors:        IVectorStore,
    private embedder:       IEmbedder,
    private scheduler:      IScheduler,
    private workingMemory?: IWorkingMemory,
    private logger?:        ILogger,        // NEW
  ) {}

  async mem_save(input: MemSaveInput) {
    const log = this.logger?.child({ tool: "mem_save", project: input.project });
    const t0  = Date.now();
    // ...
    log?.info("saved", { id: result.id, status: result.status, duration_ms: Date.now() - t0 });
  }
}
```

---

## INFRA-002 — Health endpoint enrichment

**Priority:** HIGH  
**File:** `src/entrypoints/http-server.ts`, `src/entrypoints/worker.ts`

### Current `/health` response

```json
{ "status": "ok", "ts": 1716123456789 }
```

### Target response

```json
{
  "status": "ok",
  "version": "0.2.0",
  "ts": 1716123456789,
  "uptime_ms": 3600000,
  "store": {
    "type": "clickhouse",
    "reachable": true,
    "latency_ms": 2
  },
  "vectors": {
    "type": "clickhouse",
    "reachable": true
  },
  "embedder": {
    "type": "tei",
    "model": "BAAI/bge-base-en-v1.5",
    "reachable": true,
    "latency_ms": 8
  },
  "working_memory": {
    "type": "redis",
    "reachable": true,
    "active_sessions": 3
  },
  "stats": {
    "total_observations": 1247,
    "pinned_count": 12,
    "avg_saliency": 0.61,
    "avg_strength": 0.74
  }
}
```

### Implementation

```typescript
// Add to IStore, IVectorStore, IEmbedder:
interface IStore {
  ping(): Promise<{ ok: boolean; latency_ms: number }>;
}

// Health handler
async function handleHealth(core: GinapseCore): Promise<Response> {
  const [storePing, vectorPing, embedPing, stats] = await Promise.allSettled([
    core.store.ping(),
    core.vectors.ping?.() ?? { ok: true, latency_ms: 0 },
    core.embedder.ping?.() ?? { ok: true, latency_ms: 0 },
    core.mem_stats(),
  ]);
  // ...
}
```

---

## INFRA-003 — Rate limiting on HTTP API

**Priority:** MEDIUM  
**File:** `src/entrypoints/http-server.ts`

### Spec

Simple sliding window rate limiter per IP:

```typescript
// src/core/rate-limiter.ts
interface IRateLimiter {
  check(key: string): { allowed: boolean; remaining: number; reset_at: number };
  consume(key: string): void;
}

// Config (from env):
// RATE_LIMIT_RPM=60          # requests per minute per IP (default: 60)
// RATE_LIMIT_BURST=10        # burst allowance

// Middleware in http-server.ts:
const ip      = req.socket.remoteAddress ?? "unknown";
const result  = rateLimiter.check(ip);
if (!result.allowed) {
  res.writeHead(429, {
    "Retry-After": String(Math.ceil((result.reset_at - Date.now()) / 1000)),
    "X-RateLimit-Remaining": "0",
  });
  return res.end('{"error":"rate limit exceeded"}');
}
rateLimiter.consume(ip);
```

---

## INFRA-004 — Backup and restore

**Priority:** HIGH  
**Files to create:** `src/cli/backup.ts`, `src/cli/restore.ts`

### Local backup

```bash
npm run backup                        # export all to ~/.ginapse/backup-YYYY-MM-DD.json
npm run backup -- --output my-backup.json
npm run restore my-backup.json        # import from backup
```

### Backup format

```typescript
interface BackupFile {
  version:      string;
  created_at:   number;
  node_id:      string;
  observations: Observation[];
  sessions:     Session[];
  relations:    Relation[];
  beliefs:      Belief[];    // v0.3+
  stats:        StoreStats;
}
```

### Cloud backup (CF)

```bash
# Export D1 → local file (via REST API)
ENGRAM_CLOUD_URL=https://... ENGRAM_TOKEN=... \
  npx ginapse-cf backup --cloud --output cloud-backup.json

# Restore local → D1
ENGRAM_CLOUD_URL=https://... ENGRAM_TOKEN=... \
  npx ginapse-cf restore cloud-backup.json --cloud
```

### Vectorize rehydration

Vectors can be regenerated from text — they don't need backup:
```bash
# After restoring observations, re-embed everything
npx ginapse-cf rehydrate-vectors [--project my-project]
# Reads all observations, re-embeds, inserts into vector store
```

---

## INFRA-005 — Prometheus metrics from ginapse-cf

**Priority:** MEDIUM  
**File to create:** `src/core/metrics.ts`

### What to expose at `/metrics`

```
# Observations
ginapse_observations_total{project,type} counter
ginapse_observations_active{project} gauge
ginapse_observations_pinned{project} gauge
ginapse_observations_archived{project} gauge
ginapse_avg_saliency{project} gauge
ginapse_avg_strength{project} gauge

# Retrieval
ginapse_search_duration_seconds histogram
ginapse_search_results_returned histogram
ginapse_dedup_reinforced_total counter
ginapse_dedup_created_total counter

# Decay
ginapse_decay_job_duration_seconds gauge
ginapse_decay_archived_total counter
ginapse_decay_skipped_total counter

# Working memory
ginapse_working_memory_sessions_active gauge
ginapse_working_memory_staged_saves gauge

# Embedder
ginapse_embed_duration_seconds histogram
ginapse_embed_errors_total counter

# Store
ginapse_store_save_duration_seconds histogram
ginapse_store_query_duration_seconds histogram
```

---

## INFRA-006 — Correlation IDs and request tracing

**Priority:** LOW  
**File:** `src/entrypoints/http-server.ts`

```typescript
// Add X-Request-ID header support
const requestId = req.headers["x-request-id"] as string ?? crypto.randomUUID();
res.setHeader("X-Request-Id", requestId);

// Thread through logger context
const log = logger.child({ request_id: requestId, path: url.pathname });
```

---

## INFRA-007 — Decay cron verification (Cloudflare)

**Priority:** HIGH  
**File:** `wrangler.toml`

The decay cron is configured but untested in production:

```toml
[triggers]
crons = ["0 3 * * *"]
```

### Verification checklist

- [ ] Deploy to CF and verify `scheduled` handler is called
- [ ] Check CF Dashboard → Workers → Cron Triggers
- [ ] Add `console.log` to scheduled handler with structured output
- [ ] Verify D1 `archived_at` updates after cron run
- [ ] Verify Vectorize entries deleted for archived obs

### Manual trigger (for testing)

```bash
# Trigger cron manually via CF API
wrangler dev --test-scheduled   # triggers scheduled event locally
```

---

## INFRA-008 — Vectorize index size monitoring

**Priority:** MEDIUM

Vectorize has limits:
- Free tier: 5M vector dimensions total (5M / 768 = ~6,500 observations)
- Paid tier: higher limits
- Each observation: 4 vectors × 768 dims = 3,072 dimensions

```bash
# Monitor via CF API
wrangler vectorize info ginapse-drawer
# Output: vector count, total dims, % of limit used
```

Add to health endpoint:
```json
{
  "vectorize": {
    "drawer": { "count": 1247, "dims_used": 957_696, "limit": 5_000_000 }
  }
}
```

---

## Docker compose: production hardening

**Files:** All `docker/docker-compose.*.yml`

### Missing from current composes

```yaml
# Add to all services:
logging:
  driver: "json-file"
  options:
    max-size: "100m"
    max-file: "3"

# Add resource limits:
deploy:
  resources:
    limits:
      cpus: "2"
      memory: 2G
    reservations:
      memory: 512M

# ClickHouse: add user/password properly
environment:
  CLICKHOUSE_USER:          ginapse
  CLICKHOUSE_PASSWORD:      ${CLICKHOUSE_PASSWORD}
  CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT: 1

# ScyllaDB: add authentication for production
command: >
  --authenticator PasswordAuthenticator
  --authorizer CassandraAuthorizer
```

### Network isolation

```yaml
networks:
  internal:       # DB + ginapse-cf only
    internal: true
  external:       # ginapse-cf + public
    driver: bridge

services:
  clickhouse:
    networks: [internal]
  scylla:
    networks: [internal]
  ginapse:
    networks: [internal, external]
    ports:
      - "7437:7437"  # only ginapse exposed
```

---

## Operations runbook

### When ScyllaDB lag exceeds 1 hour

```bash
# Check replication lag
docker exec ginapse-scylla nodetool status

# Check pending hints
docker exec ginapse-scylla nodetool tpstats | grep Hints

# If needed: manual repair
docker exec ginapse-scylla nodetool repair ginapse
```

### When ClickHouse query is slow

```sql
-- Check current queries
SELECT query, elapsed, read_rows FROM system.processes ORDER BY elapsed DESC;

-- Check if ReplacingMergeTree has pending merges
SELECT table, rows, bytes FROM system.parts WHERE table = 'observations' AND active;

-- Force merge (off-peak only)
OPTIMIZE TABLE observations FINAL;
```

### When Vectorize returns stale results

```bash
# Check index status
wrangler vectorize info ginapse-drawer

# If corrupted: rebuild from observations
npx ginapse-cf rehydrate-vectors --project all
```

### When working memory (Redis) is full

```bash
# Check memory usage
docker exec ginapse-redis valkey-cli info memory | grep used_memory_human

# Clear stale sessions (older than 2h)
docker exec ginapse-redis valkey-cli --scan --pattern "ginapse:wm:*" \
  | xargs docker exec ginapse-redis valkey-cli del

# Or restart Redis (working memory is non-persistent)
docker restart ginapse-redis
```

---

## Security checklist

| Item | Status | Notes |
|---|---|---|
| ENGRAM_TOKEN required in prod | ⚠️ | Not enforced by default |
| ClickHouse uses non-default password | ⚠️ | Compose uses changeme |
| ScyllaDB auth enabled | ❌ | developer-mode in compose |
| Redis has no auth | ❌ | Internal network only |
| `<private>` tags stripped at 2 layers | ✅ | Works |
| HTTP API has rate limiting | ❌ | INFRA-003 pending |
| Prometheus metrics auth | ❌ | Exposed without auth |
| D1/Vectorize API keys in wrangler | ✅ | Via wrangler secrets |
| HTTPS enforced | ✅ | CF Workers auto-HTTPS |

---

## Pending infra tasks summary

| # | Task | Priority | Status |
|---|---|---|---|
| INFRA-001 | Structured logging | HIGH | ⬜ |
| INFRA-002 | Rich health endpoint | HIGH | ⬜ |
| INFRA-003 | Rate limiting | MEDIUM | ⬜ |
| INFRA-004 | Backup / restore CLI | HIGH | ⬜ |
| INFRA-005 | Prometheus metrics | MEDIUM | ⬜ |
| INFRA-006 | Correlation IDs | LOW | ⬜ |
| INFRA-007 | CF cron verification | HIGH | ⬜ |
| INFRA-008 | Vectorize monitoring | MEDIUM | ⬜ |
| INFRA-009 | Docker compose hardening | MEDIUM | ⬜ |
| INFRA-010 | Security checklist resolution | HIGH | ⬜ |
