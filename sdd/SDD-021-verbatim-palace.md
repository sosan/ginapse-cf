# SDD-021 — Verbatim Storage & Palace Structure

**Scope:** All versions  
**Theme:** How MemPalace's verbatim layer and palace metaphor work in practice  
**Status:** ✅ Implemented — documentation and tuning pending

---

## Origin: MemPalace philosophy

MemPalace achieves 96.6% R@5 raw on LongMemEval using a key principle:

> Store verbatim text. Never summarize. Never paraphrase.

The insight: summarization loses information. When you retrieve a summary,
you can't tell what was in the original. When you retrieve verbatim text,
you have the full context.

ginapse-cf integrates this as a second storage layer alongside the agent-curated
summary (the Ginapse layer):

```
Ginapse layer:   agent-curated, compressed, structured
                "What: switched to RS256. Why: asymmetric safer."

MemPalace layer: verbatim, raw, unprocessed
                "// jwt.config.ts\nalgorithm: 'RS256',\nkeyLength: 4096"
```

---

## The two-layer model

### Layer 1 (Ginapse): content field

The agent's interpretation — structured for searchability.

**Format:** What/Why/Where/Learned
```
What:    Switched JWT signing from HS256 to RS256
Why:     RS256 (asymmetric) is safer for distributed systems
         — private key never leaves auth service
Where:   src/auth/jwt.config.ts, src/auth/middleware.ts
Learned: HMAC secrets shared across services = blast radius if one is compromised
```

**Properties:**
- Human-readable
- Keyword-searchable (FTS5)
- Semantically meaningful (drawer embedding)
- ~50-300 words
- Always present

### Layer 2 (MemPalace): verbatim field

The raw evidence — code, output, log lines, command sequences.

**Examples:**
```typescript
// Code change:
verbatim = `// Before:
const token = jwt.sign(payload, process.env.JWT_SECRET, { algorithm: 'HS256' });

// After:
const token = jwt.sign(payload, privateKey, { algorithm: 'RS256' });`

// Terminal output:
verbatim = `$ npm audit
found 2 high severity vulnerabilities
  jwt-simple: HMAC secret insufficient entropy
  Upgrade to RS256 recommended`

// API response:
verbatim = `{
  "error": "jwt malformed",
  "code": "ERR_JWT_INVALID",
  "received": "HS256",
  "expected": "RS256"
}`

// Architecture diagram (ASCII):
verbatim = `
  Client → [Auth Service] → JWT(RS256) → [API Service]
                ↓
         [Private Key]
         (never leaves auth service)
`
```

**Properties:**
- Raw, unprocessed
- May be long (code files, log dumps)
- Stripped of `<private>` tags before storage
- NOT embedded in prompt_context
- Accessible only via `mem_get_observation` (Layer 3 retrieval)
- Optional — null if agent doesn't provide it

---

## When agents should populate verbatim

### Always populate verbatim for:

```
✅ Code changes (diffs, key snippets)
✅ Error messages and stack traces (exact text matters)
✅ API responses that informed a decision
✅ Configuration files (exact values matter)
✅ Command sequences (exact commands matter)
✅ Test output that revealed a bug
✅ Schema definitions (SQL, GraphQL, Protobuf)
```

### Don't populate verbatim for:

```
❌ Conceptual decisions ("We decided to use hexagonal architecture")
   → No code yet — nothing verbatim to store

❌ Learning observations ("JWT asymmetric signing is safer")
   → The content IS the verbatim for this type

❌ Very long documents (> 10,000 chars)
   → Summarize the key parts in content, link to file in verbatim

❌ Sensitive credentials even with <private> tags
   → Use privacy="local" + content only for credential locations
```

### Verbatim length guidelines

```
Ideal: 50-500 characters (a few lines of code)
Good:  500-2000 characters (a function or config block)
OK:    2000-5000 characters (a full file)
Problematic: > 5000 characters → impacts search result loading time
```

For large verbatim:
```typescript
// Strategy: store the most relevant portion
verbatim = `// Relevant section of src/auth/jwt.config.ts (lines 45-72):
export const jwtConfig: JWTConfig = {
  algorithm: 'RS256',
  expiresIn: '1h',
  issuer: 'auth-service',
  audience: ['api-service', 'admin-service'],
};
// Full file: src/auth/jwt.config.ts`
// ↑ Reference the full file location
```

---

## The Palace metaphor

```
Palace (entire knowledge base)
├── Wing (project)           ← "my-app"
│   ├── Room (topic family)  ← "architecture"
│   │   ├── Drawer (observation)  ← "JWT uses RS256"
│   │   ├── Drawer (observation)  ← "Database uses PostgreSQL"
│   │   └── Drawer (observation)  ← "Cache layer uses Redis"
│   ├── Room "bug"
│   │   ├── Drawer "N+1 query fix"
│   │   └── Drawer "Memory leak in auth middleware"
│   └── Room "decision"
│       └── Drawer "Use TypeScript strict mode"
└── Wing (another project)
    └── ...
```

### Why this metaphor matters

The palace metaphor from memory science (method of loci) is not just aesthetic.
It encodes a retrieval strategy:

**In human memory:**
- Navigate to the palace
- Enter the wing (project context)
- Find the room (topic area)
- Open the drawer (specific memory)

**In ginapse-cf:**
- Query embeds at each palace level
- Wing query: "find everything from project X"
- Room query: "find all architecture decisions"
- Drawer query: "find JWT-related content"

The 4 vector indexes (VEC_WING, VEC_ROOM, VEC_DRAWER, VEC_ROOT) enable
exact this navigation — you can narrow search by palace level.

---

## How palace levels map to search

### Drawer level (default, most used)

```typescript
// "Find memories about JWT security"
const queryEmb = await embedder.embedQuery("JWT security", { level: "drawer" });
const hits = await vectors.query(queryEmb, "drawer", { topK: 10 });

// Drawer embedding encodes: content + verbatim
// Finds: observations whose CONTENT is about JWT security
// Does NOT find: observations from the "my-app" project unless
//   they happen to mention JWT in their content
```

### Wing level (project/identity scoped)

```typescript
// "Find everything from project my-app" (v0.4+ only)
const queryEmb = await embedder.embedQueryAtLevel("my-app", "wing");
const hits = await vectors.query(queryEmb, "wing", { topK: 50 });

// Wing embedding encodes: project + type + scope + agent
// Finds: observations from this project regardless of content
// Use case: "show me everything we have about this project"
```

### Room level (topic scoped)

```typescript
// "Find all architecture decisions" (v0.4+ only)
const queryEmb = await embedder.embedQueryAtLevel("architecture decisions", "room");
const hits = await vectors.query(queryEmb, "room", { topK: 20 });

// Room embedding encodes: room + topic_key + type + title
// Finds: observations in the architecture room
// Use case: topic browsing without specific content query
```

### Root level (global similarity)

```typescript
// "Find everything similar to this observation" (used in mem_compare)
const obsEmb = await embedder.embed(obs);
const similar = await vectors.query(obsEmb.root, "root", { topK: 5 });

// Root embedding encodes: all fields concatenated
// Finds: globally similar observations (may be from any project/topic)
// Use case: detecting duplicates, finding related work
```

---

## Verbatim in the retrieval pipeline

### Layer 1 (mem_search): verbatim is indexed but not returned

```typescript
// FTS5 indexes verbatim:
CREATE VIRTUAL TABLE observations_fts USING fts5(
  title,
  content,
  verbatim,   ← indexed for keyword search
  topic_key,
  type,
  room,
  ...
);

// Drawer embedding includes verbatim:
function buildDrawerText(obs: Observation): string {
  return [obs.content, obs.verbatim ?? ""].filter(Boolean).join("\n\n");
}

// But CompactResult doesn't include verbatim:
return {
  id, title, type, excerpt,  // excerpt from content only
  // NO verbatim here — tokens are expensive
};
```

### Layer 3 (mem_get_observation): verbatim is returned in full

```typescript
// Full Observation object includes verbatim:
const obs = await core.mem_get_observation(id);
// obs.verbatim = "// jwt.config.ts\nalgorithm: 'RS256'..."
```

**Progressive disclosure token budget:**
```
Layer 1 (mem_search):       ~100 tokens/result × 10 results = 1,000 tokens
Layer 3 (mem_get_obs):      ~500 tokens (content) + verbatim length
                             verbatim at 2000 chars ≈ 500 tokens
                             Total: ~1,000 tokens for one full retrieval
```

---

## Verbatim and the semantic dedup

When semantic dedup reinforces an existing observation (v0.2),
verbatim is merged using a richness heuristic:

```typescript
// In SemanticDeduplicator.reinforce():
private _richerVerbatim(existing: string | null, incoming: string | null): string | null {
  if (!existing && !incoming) return null;
  if (!existing) return incoming;
  if (!incoming) return existing;

  // Prefer the LONGER verbatim (more code/context is better)
  return incoming.length > existing.length ? incoming : existing;
}
```

**Rationale:** When the same insight is observed twice, the second observation
often has more complete code or a better example. Keep the longer one.

**Alternative strategy (not implemented):** Concatenate both verbatims if they
contain different code snippets. This would give the merged observation more
evidence but risks verbatim becoming very large.

---

## Scoped retrieval (v0.4 feature spec)

When `embedQueryAtLevel()` is implemented, we can support palace-scoped queries:

```typescript
// "Show me all architecture decisions in my-app project"
async mem_search_scoped(query: string, scope: PalaceScope): Promise<CompactResult[]> {
  if (scope.level === "wing" && scope.project) {
    // Embed the project name at wing level
    const wingEmb = await embedder.embedQueryAtLevel(scope.project, "wing");
    const wingHits = await vectors.query(wingEmb, "wing", { topK: 50 });

    // Then filter by content query using FTS
    const filtered = await Promise.all(
      wingHits.map(h => store.getById(h.id))
    );

    // FTS filter within the project
    return filtered
      .filter((obs): obs is Observation => obs !== null)
      .filter(obs => obs.content.toLowerCase().includes(query.toLowerCase()))
      .map(toCompactResult);
  }

  if (scope.level === "room" && scope.room) {
    // Get all observations in a room, then semantic sort
    const roomObs = await store.getObsByRoom(scope.room, scope.project ?? "");
    const queryEmb = await embedder.embedQuery(query, { level: "drawer" });

    // Score each by drawer similarity
    const scored = await Promise.all(
      roomObs.map(async obs => {
        const obsEmb = await embedder.embed(obs);
        const score = cosineSim(queryEmb, obsEmb.drawer);
        return { obs, score };
      })
    );

    return scored
      .sort((a, b) => b.score - a.score)
      .slice(0, 10)
      .map(({ obs }) => toCompactResult(obs));
  }

  // Fallback: standard hybrid v4
  return this.mem_search({ query });
}
```

---

## Verbatim in the sync protocol

Verbatim is part of the `Observation` object and synced normally with text data.
No special handling needed — it's just another field.

**Size consideration for sync:**
```
Average verbatim: ~500 chars = 500 bytes
10k observations: 5MB of verbatim
Sync chunk size: typically ~1MB (recent observations only)
No compression currently → consider gzip for large chunks
```

**Future optimization:**
```typescript
// In exportChunk(): optionally exclude verbatim for bandwidth savings
const observations = fullObs.map(o => ({
  ...o,
  verbatim: opts.includeVerbatim ? o.verbatim : null,
}));
```

---

## Pending verbatim and palace tasks

| # | Task | Priority | Done |
|---|---|---|---|
| PAL-01 | embedQueryAtLevel() on IEmbedder (v0.4) | 🟡 | ⬜ |
| PAL-02 | mem_search_scoped with palace level routing | 🟡 | ⬜ |
| PAL-03 | Verbatim compression for large observations | 🟢 | ⬜ |
| PAL-04 | Verbatim length warning in mem_doctor | 🟢 | ⬜ |
| PAL-05 | Chunk compression for sync (gzip) | 🟢 | ⬜ |
| PAL-06 | Verbatim-only FTS search option | 🟢 | ⬜ |
| PAL-07 | Room-level browsing CLI command | 🟡 | ⬜ |
| PAL-08 | Palace visualization in web UI (future) | 🟢 | ⬜ |
