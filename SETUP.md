# Setup Guide

Complete setup for all deployment modes.

---

## Local

SQLite + LanceDB + Ollama. Everything on your machine.

### 1. Install

```bash
git clone https://github.com/your-org/ginapse-cf && cd ginapse-cf
npm install
```

### 2. SQLite schema

Applied automatically at `~/.ginapse/ginapse.db` on first run. No manual step needed.

```bash
# Inspect
sqlite3 ~/.ginapse/ginapse.db ".tables"

# Reset (⚠ deletes all memories)
rm ~/.ginapse/ginapse.db && rm -rf ~/.ginapse/vectors
```

### 3. Ollama

```bash
# Install from ollama.com, then:
ollama pull nomic-embed-text   # 768 dims, ~274MB, CPU-friendly
ollama serve
```

Skip Ollama if you only need keyword search (FTS5 always works without embeddings).

### 4. Start

```bash
npm run mcp          # MCP stdio — for Claude Code, Cursor, etc.
npm run serve        # HTTP API on :7437
```

### 5. Connect agent

**Claude Code / Cursor** — `.mcp.json`:
```json
{
  "mcpServers": {
    "ginapse": {
      "command": "npx",
      "args": ["tsx", "/path/to/ginapse-cf/src/entrypoints/local.ts", "mcp"]
    }
  }
}
```

### 6. Verify

```bash
npm run save "Test" "Setup verification"
npm run search "test"
npm run doctor
```

---

## Cloudflare Workers

D1 + Vectorize + Workers AI. Zero ops.

```bash
wrangler d1 create ginapse
# Paste database_id into wrangler.toml

wrangler vectorize create ginapse-root   --dimensions=768 --metric=cosine
wrangler vectorize create ginapse-wing   --dimensions=768 --metric=cosine
wrangler vectorize create ginapse-room   --dimensions=768 --metric=cosine
wrangler vectorize create ginapse-drawer --dimensions=768 --metric=cosine

npm run migrate:prod
wrangler secret put ENGRAM_TOKEN
npm run deploy
```

Agent config:
```json
{
  "mcpServers": {
    "ginapse": {
      "url": "https://ginapse.YOUR_SUBDOMAIN.workers.dev/mcp",
      "headers": { "Authorization": "Bearer YOUR_TOKEN" }
    }
  }
}
```

---

## Self-hosted: ClickHouse + Ollama

One process for FTS, vectors, and analytics.

```bash
docker run -d --name ginapse-clickhouse \
  -p 8123:8123 \
  -e CLICKHOUSE_PASSWORD=changeme \
  -v ch-data:/var/lib/clickhouse \
  clickhouse/clickhouse-server:24-alpine

# Schema applied automatically — verify:
curl -u ginapse:changeme "http://localhost:8123/?query=SHOW+TABLES+FROM+ginapse"

ollama pull nomic-embed-text && ollama serve

CLICKHOUSE_URL=http://localhost:8123 \
CLICKHOUSE_DB=ginapse \
CLICKHOUSE_USER=ginapse \
CLICKHOUSE_PASSWORD=changeme \
OLLAMA_URL=http://localhost:11434 \
npm run clickhouse
```

---

## Self-hosted: ClickHouse + TEI

**Recommended over Ollama** for any self-hosted deployment.

TEI (HuggingFace Text Embeddings Inference) provides:
- Automatic request batching — concurrent agents share one forward pass
- ONNX int8 quantization — ~130MB vs ~500MB for equivalent Ollama model
- Multilingual models (100 languages) with same quality
- Prometheus metrics at `/metrics`

### Model selection

| Model | Dims | RAM | Use |
|---|---|---|---|
| `BAAI/bge-base-en-v1.5` *(default)* | 768 | ~130MB | English |
| `BAAI/bge-large-en-v1.5` | 1024 | ~330MB | English, best quality |
| `intfloat/multilingual-e5-large` | 1024 | ~560MB | 100 languages |
| `intfloat/multilingual-e5-small` | 384 | ~120MB | 100 languages, fast |
| `nomic-ai/nomic-embed-text-v1.5` | 768 | ~130MB | Long docs (8192 tokens) |

### Docker Compose (recommended)

```bash
docker compose -f docker/docker-compose.clickhouse-tei.yml up -d
```

For multilingual content, edit the compose file and change:
```yaml
command:
  - --model-id
  - intfloat/multilingual-e5-large   # ← change model
```
And set `TEI_DIMS=1024` in the ginapse service environment.

### Standalone

```bash
# Start TEI
docker run -d -p 8080:80 \
  -v tei-models:/data \
  ghcr.io/huggingface/text-embeddings-inference:cpu-1.5 \
  --model-id BAAI/bge-base-en-v1.5 \
  --max-batch-tokens 16384 \
  --auto-truncate

# Verify TEI
curl http://localhost:8080/health
curl http://localhost:8080/info

# Start ClickHouse
docker run -d -p 8123:8123 \
  -e CLICKHOUSE_PASSWORD=changeme \
  -v ch-data:/var/lib/clickhouse \
  clickhouse/clickhouse-server:24-alpine

# Start ginapse-cf
CLICKHOUSE_URL=http://localhost:8123 \
TEI_URL=http://localhost:8080 \
npm run clickhouse-tei
```

### TEI auto-embed mode

In auto-embed mode, the app calls TEI itself and writes the vectors into
`vectors_*`; `embedding_queue` is the retry outbox when TEI is down.
(CH SQL UDFs cannot call HTTP, so there is no in-engine TEI call.)

```bash
# 1. Apply the consolidated CH schema (idempotent; includes the
#    embedding_queue outbox — CH SQL UDFs cannot call HTTP, so embedding
#    is app-side and the queue retries when TEI is down)
docker exec ginapse-clickhouse clickhouse-client \
  -u ginapse --password changeme \
  --multiquery < migrations/other-engines/clickhouse.sql

# 2. Verify the outbox table exists
docker exec ginapse-clickhouse clickhouse-client \
  -u ginapse --password changeme \
  --query "SELECT name, engine FROM system.tables WHERE name='embedding_queue'"
# → embedding_queue  ReplacingMergeTree

# 3. Start with auto-embed enabled
TEI_AUTO_EMBED=true npm run clickhouse-tei
```

In this mode:
- `mem_save` writes text to ClickHouse plus a queue row when TEI is down
- The app calls TEI `/embed` and writes vectors into `vectors_*` itself
- `mem_search` calls TEI directly for the query vector

### Verify TEI metrics

```bash
curl http://localhost:8080/metrics | grep embed_
# embed_count_total
# embed_duration_seconds_p99
# batch_size_histogram
```

---

## Self-hosted: single DC — ClickHouse + ScyllaDB + TEI

**Use when:** 10–100 agents write simultaneously.

ScyllaDB handles high-frequency writes with atomic counters.
ClickHouse handles reads, FTS, vector search.
TEI handles embeddings with automatic batching.

### Start

```bash
docker compose -f docker/docker-compose.single-dc-tei.yml up -d
```

### Apply ScyllaDB schema

```bash
# Wait for ScyllaDB to be healthy (~60s)
docker compose -f docker/docker-compose.single-dc-tei.yml \
  exec scylla cqlsh -f /migrations/001_init_scylla.cql

# Verify
docker compose -f docker/docker-compose.single-dc-tei.yml \
  exec scylla cqlsh -e "DESCRIBE KEYSPACE ginapse"
```

### Optionally enable CH auto-embed

```bash
docker compose -f docker/docker-compose.single-dc-tei.yml \
  exec clickhouse clickhouse-client \
  -u ginapse --password changeme \
  --multiquery < migrations/other-engines/clickhouse.sql

# Then set TEI_AUTO_EMBED=true in .env and restart
```

### Verify ScyllaDB write path

```bash
# After a few mem_search operations:
docker exec ginapse-scylla cqlsh -e \
  "SELECT obs_id, access_count FROM ginapse.decay_counters LIMIT 5;"

docker exec ginapse-scylla cqlsh -e \
  "SELECT project, obs_type, access_count FROM ginapse.preference_counters;"
```

### Environment variables

Create `.env` next to the compose file:

```bash
CLICKHOUSE_PASSWORD=your-strong-password
TEI_MODEL=BAAI/bge-base-en-v1.5    # or multilingual-e5-large
TEI_DIMS=768                        # match model dims
TEI_AUTO_EMBED=false                # true = CH calls TEI via UDF
# ENGRAM_TOKEN=your-api-token
```

### Agent config

```json
{
  "mcpServers": {
    "ginapse": {
      "url": "http://YOUR_VPS:7437/mcp"
    }
  }
}
```

---

## Self-hosted: multi-region

**Use when:** 100+ agents, multiple datacenters, global teams.

Each region runs ClickHouse + TEI locally (low latency).
ScyllaDB replicates writes across regions automatically.

### EU region

```bash
docker compose -f docker/docker-compose.multi-region.yml up -d
```

### Add US region

Copy `docker-compose.multi-region.yml` to your US server, change:

```yaml
# scylla-us-1 command:
--seeds scylla-eu-1,scylla-us-1   # ← add EU seed
--dc us-east                       # ← US DC name

# ginapse-eu service → ginapse-us:
SCYLLA_CONTACT_POINTS: scylla-us-1,scylla-us-2
SCYLLA_DC: us-east
```

### Update ScyllaDB replication for multi-DC

```sql
ALTER KEYSPACE ginapse WITH replication = {
  'class': 'NetworkTopologyStrategy',
  'eu-west': 3,
  'us-east': 3
};
```

### TEI model consistency

Use the same model across all regions — vectors must be comparable:

```bash
# All regions must use the same model
TEI_MODEL=BAAI/bge-base-en-v1.5
TEI_DIMS=768
```

### VPS sizing per region

| Component | RAM | vCPUs | Storage |
|---|---|---|---|
| ScyllaDB node ×2 | 4GB each | 2 each | 20GB SSD |
| ClickHouse | 2GB | 2 | 20GB SSD |
| TEI | 1GB | 2 | 2GB |
| ginapse-cf | 512MB | 1 | — |
| **Total** | **~13GB** | **~9** | **~62GB** |

Hetzner CPX31 (~€12/mo) handles a ScyllaDB node comfortably.

---

## Sync (local ↔ cloud)

```bash
export ENGRAM_CLOUD_URL=https://ginapse.YOUR_SUBDOMAIN.workers.dev
export ENGRAM_TOKEN=your-token

npm run sync:status   # compare manifests
npm run sync:push     # local → cloud
npm run sync:pull     # cloud → local
npm run sync          # bidirectional
```

---

## Eval

Measures retrieval quality on your real data.

```bash
npm run eval           # all projects
npm run eval my-app    # scoped
```

Expected output:

```
[eval] Running 3 strategies on 87 questions...

Winner: hybrid_v4 (R@5=94.3%)

  fts5_only    R@5=71.2%  R@10=78.4%   12ms
  semantic     R@5=82.7%  R@10=89.1%   89ms
  hybrid_v4    R@5=94.3%  R@10=97.1%  103ms
```

Run eval after changing embedder (Ollama → TEI) to confirm improvement.

---

## Troubleshooting

**TEI not starting:**
```bash
# Model download takes time on first start — check logs
docker logs ginapse-tei

# Verify health
curl http://localhost:8080/health   # → {"status":"ok"}
curl http://localhost:8080/info     # → model info
```

**TEI UDF not working in ClickHouse:**
```bash
# Test directly
clickhouse-client -u ginapse --password changeme \
  --query "SELECT embed_text('hello world') AS v"

# Common issue: TEI URL unreachable from CH container
# Ensure CH and TEI are on the same Docker network
```

**ScyllaDB slow to start:**
ScyllaDB needs ~60s on first boot. The compose healthcheck
waits automatically — don't restart prematurely.

**`better-sqlite3` build error:**
```bash
npm rebuild better-sqlite3
# or
npm install --build-from-source better-sqlite3
```

**Multilingual model: wrong dims:**
If you switch to `multilingual-e5-large` (1024 dims), update:
1. `TEI_DIMS=1024` in environment
2. ClickHouse vector table schema (recreate with new dims)
3. Vectorize indexes if using CF Workers

**LanceDB on Apple Silicon:**
```bash
arch -arm64 npm install @lancedb/lancedb
```
