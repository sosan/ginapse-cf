# SDD-008 — MCP API Reference

**Version:** 0.2.0-dev  
**Tools:** 23 (20 original + 3 v0.2)  
**Transport:** MCP stdio (local) or HTTP/SSE (cloud/self-hosted)

---

## Connection

### Local (stdio)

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

### Cloud / Self-hosted (HTTP/SSE)

```json
{
  "mcpServers": {
    "ginapse": {
      "url": "https://your-ginapse-instance.example.com/mcp",
      "headers": {
        "Authorization": "Bearer YOUR_TOKEN",
        "X-Mcp-Session-Id": "my-machine-identifier"
      }
    }
  }
}
```

The `X-Mcp-Session-Id` header routes the agent to the same Durable Object
across reconnects. Recommended: use a stable machine+agent identifier.

---

## Recommended session workflow

```
mem_current_project(cwd)          → detect project name
mem_session_start(project, agent) → init session + get previous context
... work ...
mem_search(query)                 → find relevant memories (layer 1)
mem_timeline(obs_id)              → session context (layer 2, if needed)
mem_get_observation(id)           → full content (layer 3, if needed)
mem_working_set(session_id, ...)  → scratchpad for active work
mem_save(...)                     → save significant work
mem_pin(id, true)                 → pin critical memories
mem_session_summary(...)          → end-of-session structured summary
mem_session_end(session_id)       → flush working memory, close session
```

---

## Tools reference

---

### `mem_current_project`

Detect the current project from working directory. Never errors — returns best guess.
**Always call first** before `mem_session_start`.

**Input:**
```typescript
{
  cwd: string  // current working directory (process.cwd())
}
```

**Output:**
```typescript
{
  project:    string;           // detected project name
  confidence: "high" | "low";  // high if found in config file, low if guessed from dirname
}
```

**Detection algorithm (5 cases):**
1. `.ginapse/project` file content
2. `package.json` → `name` field
3. `go.mod` → module basename
4. `Cargo.toml` → `name` field
5. Directory basename

---

### `mem_session_start`

Register a session start. Returns `session_id` and previous context injection.
**Always call before any mem_save.**

**Input:**
```typescript
{
  project: string;        // project name (from mem_current_project)
  agent?:  string;        // agent identifier, e.g. "claude-code"
}
```

**Output:**
```typescript
{
  session_id:       string;          // use in all subsequent calls
  previous_context: CompactResult[]; // last 15 memories from previous sessions
}
```

**v0.2:** Also initializes working memory context for the session.

---

### `mem_session_end`

Mark session complete. Flushes working memory staged saves to long-term store.

**Input:**
```typescript
{
  session_id: string;
}
```

**Output:** `{ ok: true }`

**v0.2:** Before closing, commits any staged saves in working memory.

---

### `mem_session_summary`

Save structured end-of-session summary. Becomes the primary episodic unit (v0.3+).
Call just before `mem_session_end`.

**Input:**
```typescript
{
  session_id:    string;
  project:       string;
  goal?:         string;   // What was the session goal?
  discoveries?:  string;   // Unexpected findings
  accomplished?: string;   // What was completed
  next_steps?:   string;   // Recommended next actions
  files?:        string;   // Key files touched (comma-separated paths)
  summary?:      string;   // Free-form summary
}
```

**Output:** `SaveResult`

---

### `mem_save`

Save a structured observation. **The agent decides what's worth remembering.**
Not a firehose — only call for significant work.

Returns immediately. Embedding is async (fire-and-forget).

**Input:**
```typescript
{
  title:          string;                       // Short, searchable title
  type:           ObsType;                      // See ObsType below
  content:        string;                       // What/Why/Where/Learned format
  verbatim?:      string;                       // Original code/output/decision text
  topic_key?:     string;                       // "architecture/auth-model" — enables upserts
  scope?:         "project" | "personal";       // default: "project"
  project:        string;                       // From mem_current_project
  session_id:     string;                       // From mem_session_start
  agent?:         string;                       // Agent identifier
  prompt_context?: string;                      // Current prompt (stripped of <private>)
  privacy?:       "public"|"local"|"session"|"redacted"; // default: "public"
  capture_prompt?: boolean;                     // default: true
  skip_dedup?:    boolean;                      // v0.2: bypass semantic dedup
}
```

**ObsType values:**
- `architecture` — architectural decisions, system design
- `decision` — team/project decisions
- `bugfix` — bug fixes and root causes
- `pattern` — recurring patterns worth remembering
- `config` — configuration, credentials (use `<private>` for secrets)
- `discovery` — unexpected findings
- `learning` — things learned

**Output (v0.2):**
```typescript
{
  id:       string;
  status:   "saved" | "updated" | "duplicate" | "reinforced";
  dedup?:   {                    // present when status=reinforced
    action:      "reinforce";
    existing_id: string;
    similarity:  number;         // cosine score that triggered it
    threshold:   number;         // the type-specific threshold
  };
  saliency?: number;             // computed saliency score
}
```

**Semantic deduplication (v0.2):** Before saving, checks if a semantically
similar observation already exists. If `cosine > threshold[type]`, reinforces
the existing memory instead of creating a new one.

**Thresholds by type:**
```
config:       0.95   bugfix:    0.92   architecture: 0.88
decision:     0.85   pattern:   0.83   learning:     0.80
discovery:    0.78
```

**Privacy tags:** Use `<private>...</private>`, `<secret>...</secret>`, or
`<token>...</token>` in any field. Stripped at 2 layers — before storage AND
before embedding.

**Topic key upserts:** If `topic_key` matches an existing observation,
`mem_save` becomes an upsert. Use `mem_suggest_topic_key` first to get
a stable key. Same topic + new content → `revision_count++`.

---

### `mem_update`

Update an existing observation. Increments `revision_count`. Re-embeds async if content changed.

**Input:**
```typescript
{
  id:        string;
  title?:    string;
  content?:  string;
  verbatim?: string;
  type?:     ObsType;
}
```

**Output:** `SaveResult`

---

### `mem_delete`

Delete an observation. Default: soft delete (recoverable). Hard delete removes permanently.

**Input:**
```typescript
{
  id:    string;
  hard?: boolean;  // default: false (soft delete)
}
```

**Output:** `{ ok: true }`

---

### `mem_search`

**Layer 1 of progressive disclosure.** Compact results (~100 tokens each).
Drill down with `mem_timeline` or `mem_get_observation`.

Uses hybrid v4: FTS5 + semantic + temporal + preference + decay×saliency.

**Input:**
```typescript
{
  query:           string;
  project?:        string;        // scope to project (recommended)
  types?:          ObsType[];     // filter by type
  limit?:          number;        // default: 10, max: 50
  scope?:          "project" | "personal" | "all";  // default: "all"
  expand_episode?: boolean;       // v0.3: expand to episode (default: true)
}
```

**Output (v0.2):**
```typescript
Array<{
  id:         string;
  title:      string;
  type:       ObsType;
  topic_key:  string | null;
  room:       string | null;
  project:    string;
  excerpt:    string;       // truncated to 150 chars
  score:      number;       // hybrid v4 relevance score
  strength:   number;       // Ebbinghaus decay value
  saliency:   number;       // v0.2: importance score
  pinned:     boolean;      // v0.2: never-archive flag
  created_at: number;
}>
```

**Side effect:** Retrieved memories are reinforced asynchronously (spaced repetition).
`access_count++`, `strength += 0.05`, `last_accessed = now`.

---

### `mem_timeline`

**Layer 2 of progressive disclosure.** Returns all observations from the same session
as the given observation, in chronological order.

**Input:**
```typescript
{
  observation_id: string;  // anchor — returns its full session context
}
```

**Output:** `CompactResult[]` (same shape as mem_search, but full session)

---

### `mem_get_observation`

**Layer 3 of progressive disclosure.** Full untruncated content + verbatim.

**Input:**
```typescript
{
  id: string;
}
```

**Output:** Full `Observation` object including all fields.

---

### `mem_context`

Get recent context from previous sessions. Injected automatically by
`mem_session_start`. Call manually to refresh context mid-session.

**Input:**
```typescript
{
  project: string;
  limit?:  number;  // default: 20, max: 50
}
```

**Output:** `CompactResult[]` sorted by `created_at DESC`

---

### `mem_related`

Traverse the relation graph from an observation. Returns subgraph of connected
observations filtered by relation strength.

**Input:**
```typescript
{
  id:           string;
  max_depth?:   number;  // default: 2, max: 4
  min_strength?: number; // default: 0.2 — minimum relation strength to follow
}
```

**Output:**
```typescript
Array<{
  obs:       Observation;
  relations: Array<{
    source_id:  string;
    target_id:  string;
    type:       RelationType;  // supersedes|contradicts|extends|related|caused_by
    strength:   number;
    evidence:   string;
  }>;
}>
```

---

### `mem_suggest_topic_key`

Get a stable, consistent topic key before saving. Use with `mem_save` to enable upserts.
Saves with the same `topic_key` in the same project+scope update the existing memory.

**Input:**
```typescript
{
  type:  ObsType;
  title: string;
}
```

**Output:**
```typescript
{
  topic_key: string;  // e.g. "architecture/auth-jwt-decision"
}
```

**Key format:** `{family}/{slug}`

Family mapping: `bugfix → bug`, `architecture → architecture`, `decision → decision`,
`pattern → pattern`, `config → config`, `discovery → discovery`, `learning → learning`

---

### `mem_judge`

Resolve a conflict between two observations. Soft-deletes the loser, creates a
`supersedes` relation, cleans vector index.

**Input:**
```typescript
{
  winner_id: string;  // observation to keep
  loser_id:  string;  // observation to soft-delete
  reason:    string;  // why winner supersedes loser
}
```

**Output:** `{ ok: true }`

**Side effect (v0.2):** Winner's `relation_degree` increases → saliency refreshed.

---

### `mem_compare`

Compare two observations with attributed similarity. Shows which palace level
(project/topic/content) explains the difference most.

**Input:**
```typescript
{
  id_a: string;
  id_b: string;
}
```

**Output:**
```typescript
{
  similarity: {
    global:  number;  // root-level cosine similarity
    wing:    number;  // project/identity scope
    room:    number;  // topic family scope
    content: number;  // drawer/semantic scope
  };
  diverges_in: "global" | "wing" | "room" | "content";
}
```

Also persists a `related` relation between the two observations.

---

### `mem_pin` *(v0.2 NEW)*

Pin a memory so it is never archived by the decay job, regardless of how old
or rarely accessed it is. Use for critical decisions, architectural invariants,
credential rotation records.

**Input:**
```typescript
{
  id:      string;
  pinned:  boolean;         // true to pin, false to unpin
  reason?: string;          // why this memory should never be forgotten
}
```

**Output:** `SaveResult`

**Effect (v0.2):**
- `pinned = true` → `saliency = 1.0` → immune to archiving
- `pinned = false` → saliency recomputed from signals
- Reason stored as a `related` relation with evidence

---

### `mem_working_set` *(v0.2 NEW)*

Store a value in working memory (session scratchpad). Short-lived — default 30 minute TTL.
Does NOT pollute long-term observation store.

Use for: active file path, current PR number, temporary state, work-in-progress notes.

**Input:**
```typescript
{
  session_id: string;
  key:        string;       // arbitrary key
  value:      unknown;      // any JSON-serializable value
  ttl_ms?:    number;       // TTL in ms, default: 1_800_000 (30 min)
}
```

**Output:** `{ ok: true }`

---

### `mem_working_get` *(v0.2 NEW)*

Retrieve a value from working memory scratchpad.

**Input:**
```typescript
{
  session_id: string;
  key:        string;
}
```

**Output:**
```typescript
{
  value: unknown | null;  // null if not found or expired
}
```

---

### `mem_working_flush` *(v0.2 NEW)*

Flush working memory at session end. Returns all staged saves and agent context.
Called automatically by `mem_session_end` — only call manually if needed.

**Input:**
```typescript
{
  session_id: string;
}
```

**Output:**
```typescript
{
  context:      AgentContext | null;
  staged_saves: Partial<MemSaveInput>[];
  flushed:      number;  // count of staged saves committed
}
```

---

### `mem_capture_passive`

Extract and save learnings from agent output. No separate LLM call —
the agent already processed the output.

**Input:**
```typescript
{
  title:      string;
  text:       string;        // agent-extracted learning
  verbatim?:  string;        // raw output that produced this learning
  type?:      ObsType;       // default: "discovery"
  project:    string;
  session_id: string;
}
```

**Output:** `SaveResult`

---

### `mem_save_prompt`

Store current prompt context for future `mem_save` calls.
Feed this before `mem_save` when `capture_prompt: true` (default).

**Input:**
```typescript
{
  session_id:     string;
  project:        string;
  prompt_context: string;
}
```

**Output:** `{ ok: true }`

---

### `mem_stats`

Memory system statistics including v0.2 cognitive signals.

**Input:**
```typescript
{
  project?: string;  // scope to project, omit for global
}
```

**Output (v0.2):**
```typescript
{
  total_observations: number;
  by_type:            Record<ObsType, number>;
  by_project:         Record<string, number>;
  archived:           number;
  deleted:            number;
  avg_strength:       number;
  avg_saliency:       number;       // v0.2
  pinned_count:       number;       // v0.2
  reinforced_count:   number;       // v0.2 — merged via semantic dedup
  total_sessions:     number;
  total_relations:    number;
  embedder:           string;
  embedder_dims:      number;
}
```

---

### `mem_doctor`

Read-only operational diagnostics. Never modifies data.

**Input:**
```typescript
{
  project: string;
}
```

**Output (v0.2):**
```typescript
{
  status:             "healthy" | "warnings";
  issues:             string[];   // actionable warning messages
  stats:              StoreStats;
  embedder:           string;
  has_recent_session: boolean;
}
```

**v0.2 checks:**
- `avg_strength < 0.3` → "Many memories are weak"
- `total_relations === 0 && total_observations > 10` → "Graph layer inactive"
- `pinned_count === 0 && total_observations > 100` → "No critical memories pinned"

---

### `mem_merge_projects`

Admin: merge project name variants into a canonical name.
Useful when agents used inconsistent names for the same project.

**Input:**
```typescript
{
  variants:  string[];  // project names to merge (including canonical)
  canonical: string;    // target project name
}
```

**Output:**
```typescript
{
  merged:    number;   // observations updated
  canonical: string;
}
```

---

## Error responses

All tools return `isError: true` with an error message on failure:

```typescript
// Validation error (Zod):
{ content: [{ type: "text", text: "Error: Invalid input: title: Required, type: Required" }], isError: true }

// Not found:
{ content: [{ type: "text", text: "Error: Observation obs-abc123 not found" }], isError: true }

// Storage error:
{ content: [{ type: "text", text: "Error: D1 query failed: ..." }], isError: true }
```

---

## Resources (MCP)

Ginapse exposes 2 MCP resources (readable via `resources/read`):

| URI | Description | MIME |
|---|---|---|
| `ginapse://stats` | Current memory statistics | `application/json` |
| `ginapse://health` | System health (embedder, store, obs count) | `application/json` |

---

## Type reference

### ObsType
`"bugfix" | "architecture" | "decision" | "pattern" | "config" | "discovery" | "learning"`

### RelationType
`"supersedes" | "contradicts" | "extends" | "related" | "caused_by"`

### PrivacyLevel
`"public" | "local" | "session" | "redacted"`

### SaveResult
```typescript
{
  id:       string;
  status:   "saved" | "updated" | "duplicate" | "reinforced" | "archived";
  dedup?:   DedupeResult;   // v0.2: present when status=reinforced
  saliency?: number;        // v0.2: computed saliency
}
```

### CompactResult
```typescript
{
  id:         string;
  title:      string;
  type:       ObsType;
  topic_key:  string | null;
  room:       string | null;
  project:    string;
  excerpt:    string;       // max 150 chars
  score:      number;       // hybrid v4 relevance
  strength:   number;       // Ebbinghaus strength
  saliency:   number;       // v0.2 importance
  pinned:     boolean;      // v0.2 never-archive
  created_at: number;       // Unix ms
}
```
