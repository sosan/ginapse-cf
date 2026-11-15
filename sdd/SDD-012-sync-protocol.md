# SDD-012 — Sync Protocol

**Scope:** All versions  
**Theme:** Bidirectional local↔cloud sync, conflict resolution, vector compatibility  
**Status:** 🔄 Basic sync implemented, vector sync strategy needs work

---

## Problem

Agents work across multiple machines and contexts:
- Developer's laptop (local SQLite)
- CI/CD environment (cloud D1)
- Team members on different machines

All need to share memories without conflicts, without losing data, and without
requiring a central coordinator always online.

---

## Design principles

```
1. Local is always source of truth
   → Cloud is a replica, not the primary
   → Local can work entirely offline

2. Conflict resolution is deterministic
   → Same inputs always produce same winner
   → No human intervention required for common cases

3. Vector sync is the hard problem
   → Text can be transferred freely
   → Vectors from different models are INCOMPATIBLE
   → Three strategies with explicit tradeoffs

4. Sync is idempotent
   → Importing the same chunk twice = same result
   → Safe to retry after failure

5. Pull before push
   → Standard git-like workflow
   → Reduces conflicts
```

---

## Architecture

```
Local node                         Cloud node
──────────────────────────────────────────────────────
SyncableStore                      SyncableStore
  │                                  │
  │ manifest()   ──────────────►     manifest()
  │                                  │
  │ exportChunk(since, strategy) ──► importChunk(chunk)
  │                                  │
  │ importChunk(chunk) ◄─────────── exportChunk(since, strategy)
  │                                  │
  └──────────────────────────────────┘
```

### SyncClient workflow

```typescript
// Pull first, then push (reduces conflicts)
async bidirectional(): Promise<{ pushed: SyncResult; pulled: SyncResult }> {
  const pulled = await this.pull();   // cloud → local first
  const pushed = await this.push();   // local → cloud second
  return { pushed, pulled };
}

async pull(): Promise<SyncResult> {
  const manifest  = await this.local.manifest();
  const response  = await fetch(`${this.serverUrl}/sync/pull?since=${manifest.last_sync_at}`);
  const chunk     = await response.json();
  return this.local.importChunk(chunk);
}

async push(): Promise<SyncResult> {
  const manifest = await this.local.manifest();
  const chunk    = await this.local.exportChunk(manifest.last_sync_at, this.strategy);
  const response = await fetch(`${this.serverUrl}/sync/push`, {
    method: "POST",
    body:   JSON.stringify(chunk),
  });
  return response.json();
}
```

---

## SyncChunk — the transfer unit

```typescript
interface SyncChunk {
  manifest:      SyncManifest;      // metadata about sender
  observations:  Observation[];     // text data (always included)
  relations:     Relation[];        // graph edges (always included)
  decay_state:   DecayStateEntry[]; // strength/access_count (always included)
  vectors:       VectorSyncEntry[]; // embeddings (strategy-dependent)
  strategy:      VectorSyncStrategy;
}

interface SyncManifest {
  node_id:      string;   // stable identifier for this node
  last_sync_at: number;   // timestamp of previous sync
  obs_count:    number;   // total observations on sender
  checksum:     string;   // SHA-256 of all obs_ids sorted (first 16 chars)
}
```

---

## Vector sync strategies

### The core problem

```
Machine A uses Ollama nomic-embed-text
  obs-123 content: "JWT uses RS256"
  drawer vector: [0.12, -0.34, 0.89, ...]  ← 768 dims from Ollama

Machine B uses TEI BAAI/bge-base-en-v1.5
  obs-123 content: "JWT uses RS256"
  drawer vector: [0.45, 0.21, -0.67, ...]  ← 768 dims from TEI

THESE ARE INCOMPATIBLE. They're in different vector spaces.
Importing A's vectors into B's index would make semantic search worse,
not better — it would poison B's index with incoherent vectors.
```

### Strategy 1: `re-embed` (default, always safe)

```
Sender:   export text only (observations + relations + decay_state)
           vectors = []  (empty)

Receiver: import text → embed each observation with ITS OWN embedder
           → vectors are in receiver's space
           → correct semantic search

Tradeoff: SLOWER (must call embedder for each imported obs)
           CORRECT (vectors always in right space)
           USE WHEN: different embedder models between nodes
```

```typescript
// In importChunk():
if (chunk.strategy === "re-embed") {
  for (const obs of chunk.observations) {
    const embeddings = await this.embedder.embed(obs);   // local embedder
    await this.vectors.insert(obs.id, embeddings);
  }
}
```

### Strategy 2: `shared-model`

```
Sender:   export text + vectors
           vectors = [{ obs_id, embeddings, embedder: "tei/BAAI/bge-base-en-v1.5" }]

Receiver: check embedder compatibility
           IF receiver.embedder.modelId() === sender embedder:
             import vectors directly (fast)
           ELSE:
             fall back to re-embed (safe)

Tradeoff: FAST (no re-embedding needed)
           FRAGILE (requires identical models on both nodes)
           USE WHEN: all nodes use same TEI model via shared JSONVEC_URL
```

```typescript
// In importChunk():
if (chunk.strategy === "shared-model") {
  for (const entry of chunk.vectors) {
    if (entry.embedder === this.embedder.modelId()) {
      // Same model → direct import
      await this.vectors.insert(entry.obs_id, entry.embeddings);
    } else {
      // Different model → re-embed from text
      const obs = chunk.observations.find(o => o.id === entry.obs_id);
      if (obs) {
        const embeddings = await this.embedder.embed(obs);
        await this.vectors.insert(obs.id, embeddings);
      }
    }
  }
}
```

### Strategy 3: `skip`

```
Sender:   export text only
Receiver: import text, skip all vector operations

Result:   semantic search doesn't find new observations until
           the next sync that includes re-embedding

Tradeoff: FASTEST (no embed calls at all)
           INCOMPLETE (semantic search degraded until next full sync)
           USE WHEN: large bulk import where speed matters more
                     than immediate semantic search quality
```

---

## Conflict resolution

### When does a conflict occur?

A conflict occurs when the same observation was modified on both nodes
between the last sync. Identified by: same `id`, different `content_hash`.

```
Node A:  obs-123 content_hash=abc123 updated_at=1000
Node B:  obs-123 content_hash=xyz789 updated_at=2000
→ CONFLICT: same ID, different content
```

### Resolution algorithm

```typescript
async resolveConflict(local: Observation, remote: Observation): Promise<ConflictResolution> {
  // Priority 1: higher revision_count wins (more evolved knowledge)
  if (remote.revision_count > local.revision_count) {
    return { winner: "remote", reason: `remote has higher revision (${remote.revision_count} vs ${local.revision_count})` };
  }
  if (local.revision_count > remote.revision_count) {
    return { winner: "local", reason: `local has higher revision (${local.revision_count} vs ${remote.revision_count})` };
  }

  // Priority 2: higher evidence_count wins (more observations merged)
  if (remote.evidence_count > local.evidence_count) {
    return { winner: "remote", reason: `remote has more evidence (${remote.evidence_count} vs ${local.evidence_count})` };
  }
  if (local.evidence_count > remote.evidence_count) {
    return { winner: "local", reason: `local has more evidence (${local.evidence_count} vs ${remote.evidence_count})` };
  }

  // Priority 3: last-write-wins (newer updated_at)
  if (remote.updated_at > local.updated_at) {
    return { winner: "remote", reason: `remote is newer (${new Date(remote.updated_at).toISOString()})` };
  }

  // Tie: local wins (conservative — don't overwrite local)
  return { winner: "local", reason: `local wins on tie (${new Date(local.updated_at).toISOString()})` };
}
```

### Conflict surfacing

Conflicts are not silently resolved and discarded. They're logged and returned:

```typescript
interface SyncResult {
  imported:  number;
  skipped:   number;
  conflicts: ConflictEntry[];  // surfaced for agent review
}

interface ConflictEntry {
  local_id:  string;
  remote_id: string;
  reason:    string;  // why winner was chosen
}
```

After sync, the agent can review conflicts with `mem_compare`:
```
"Synced 47 observations. 2 conflicts resolved:
  obs-abc123 vs obs-abc123: remote wins (higher revision)
  obs-xyz789 vs obs-xyz789: local wins (tie, conservative)"
```

---

## Decay state merge during sync

When the same observation exists on both nodes, decay state should be merged
by taking the union (highest values):

```typescript
// Decay merge: take max access_count (union of access events)
const mergedAccess   = Math.max(local.access_count, remote.access_count);
// Take max strength (most reinforced version)
const mergedStrength = Math.max(local.strength, remote.strength);
// Use most recent last_accessed
const mergedAccessed = Math.max(local.last_accessed, remote.last_accessed);

await store.updateDecay(local.id, mergedStrength, mergedAccess, mergedAccessed);
```

**Rationale:** Access events happen independently on each node. If node A
reinforced an observation 5 times and node B reinforced it 3 times, the merged
state should reflect 5+ reinforcements (not 3 or 5 arbitrarily).

---

## Checksum-based fast sync

Before transferring data, check if sync is needed:

```typescript
async isInSync(remoteManifest: SyncManifest): Promise<boolean> {
  const localManifest = await this.manifest();
  return localManifest.checksum === remoteManifest.checksum;
}

// Checksum: SHA-256 of sorted obs_ids (first 16 chars)
// Same obs_ids = same content structure = in sync
// Note: doesn't detect content changes, only structural changes
// Full content comparison would be too expensive
```

Sync status command:
```bash
npm run sync:status
# Output:
# Local:  1247 obs, checksum=a3f9c2b1, last_sync=2025-05-10T03:00:00Z
# Cloud:  1251 obs, checksum=d8e4a7f2, last_sync=2025-05-14T03:00:00Z
# Status: ⚠ out of sync (4 new cloud observations)
```

---

## Server-side sync endpoints (Cloud)

The cloud instance exposes sync endpoints via worker.ts:

```typescript
// GET /api/sync/manifest
// Returns: SyncManifest for the cloud node

// GET /sync/pull?since=TIMESTAMP
// Returns: SyncChunk of observations updated since timestamp
// Auth: Bearer token required

// POST /sync/push
// Body: SyncChunk
// Returns: SyncResult
// Auth: Bearer token required
```

### Adding to worker.ts

```typescript
// In handleRest():
if (method === "GET" && path === "sync/manifest") {
  const stats = await core.mem_stats();
  const manifest: SyncManifest = {
    node_id:      "cloudflare-worker",
    last_sync_at: 0,  // TODO: persist in D1
    obs_count:    stats.total_observations,
    checksum:     "",  // TODO: compute from obs_ids
  };
  return Response.json(manifest);
}

if (method === "GET" && path === "sync/pull") {
  const since = parseInt(url.searchParams.get("since") ?? "0");
  // TODO: implement exportChunk on core
  return Response.json({ error: "not yet implemented" }, { status: 501 });
}

if (method === "POST" && path === "sync/push") {
  const chunk = await req.json() as SyncChunk;
  // TODO: implement importChunk on core
  return Response.json({ error: "not yet implemented" }, { status: 501 });
}
```

---

## Private observations and sync

`privacy: "local"` observations must never be exported:

```typescript
// In exportChunk():
const observations = (await store.getAll())
  .filter(o => !isLocalOnly(o.privacy))  // exclude local/session/redacted
  .filter(o => o.updated_at > since);
```

`privacy: "session"` observations should be cleaned up after session ends:

```typescript
// In mem_session_end():
const sessionObs = await store.timeline(sessionId);
for (const obs of sessionObs.filter(o => o.privacy === "session")) {
  await store.delete(obs.id, true);  // hard delete session-only obs
}
```

---

## Sync CLI usage

```bash
# Configure
export ENGRAM_CLOUD_URL=https://ginapse.company.workers.dev
export ENGRAM_TOKEN=your-bearer-token

# Check status (read-only)
npm run sync:status
# Local:  1247 obs  checksum=a3f9c2b1  last_sync=never
# Cloud:  0 obs     checksum=empty
# Status: ⚠ not synced yet

# First sync (push local → cloud)
npm run sync:push
# Pushed: imported=1247 skipped=0 conflicts=0

# Bidirectional sync (typical daily workflow)
npm run sync
# Push: imported=5 skipped=1242 conflicts=0
# Pull: imported=3 skipped=1245 conflicts=0
# ✓ Sync complete, no conflicts.

# Force re-embed strategy (slower but always correct)
VECTOR_SYNC_STRATEGY=re-embed npm run sync

# Use shared-model strategy (fast, requires same embedder)
VECTOR_SYNC_STRATEGY=shared-model npm run sync
```

---

## Pending sync tasks

| # | Task | Priority | Status |
|---|---|---|---|
| SYN-001 | Cloud sync endpoints in worker.ts | HIGH | ⬜ |
| SYN-002 | SyncableStore persist last_sync_at in D1 | HIGH | ⬜ |
| SYN-003 | Checksum computation in SyncableStore | MEDIUM | ⬜ |
| SYN-004 | Private obs exclusion from export | HIGH | ⬜ |
| SYN-005 | Decay state merge during importChunk | MEDIUM | ⬜ |
| SYN-006 | Conflict surfacing to CLI output | MEDIUM | ⬜ |
| SYN-007 | `npm run sync:status` command | MEDIUM | ⬜ |
| SYN-008 | Relation sync (currently basic) | LOW | ⬜ |
| SYN-009 | v0.2 fields (saliency, pinned) in SyncChunk | MEDIUM | ⬜ |
| SYN-010 | Belief sync (v0.3) | LOW | ⬜ |
