# SDD-022 — Working Memory Patterns & Agent Workflow

**Scope:** v0.2+  
**Theme:** How agents use working memory, session scratchpad patterns, staged saves  
**Status:** ✅ Implemented — patterns guide complete

---

## What working memory is for

Working memory is the agent's **scratchpad for the current session** — 30-minute TTL.

```
Long-term store (IStore):          Working memory (IWorkingMemory):
  Permanent                          Session-scoped (30min TTL)
  Survives restarts                  Cleared on session end
  Searchable (hybrid v4)             Not searchable
  Saliency / decay applies           No decay
  mem_search finds it                mem_working_get retrieves it
  Agent-curated knowledge            Active session state
```

---

## The 4 working memory use cases

### Use case 1: Active context tracking

```typescript
// Store what you're currently working on
await mem_working_set(session_id, "active_task", {
  type:    "bugfix",
  title:   "Fix N+1 in UserList",
  file:    "src/users/UserList.tsx",
  pr:      "PR #423",
  started: Date.now(),
});

// Retrieve mid-session
const task = await mem_working_get(session_id, "active_task");

// When done → save to long-term
await mem_save({
  title:   task.title,
  type:    task.type,
  content: "What: added eager loading. Why: N+1 causing 300ms latency...",
  project: "my-app", session_id,
});
```

### Use case 2: Multi-step decision scratchpad

```typescript
// Track decision process without creating premature observations
await mem_working_set(session_id, "auth_decision", {
  phase:   "exploring",
  options: ["JWT RS256", "JWT HS256", "Session cookies"],
  eliminated: [],
});

// Eliminate options incrementally
const d = await mem_working_get(session_id, "auth_decision");
await mem_working_set(session_id, "auth_decision", {
  ...d,
  eliminated: ["HS256", "Sessions"],
  reasoning:  ["HS256: shared secret blast radius", "Sessions: stateful"],
});

// Final decision → long-term store
await mem_save({ title: "Auth: JWT RS256", type: "decision", ... });
```

### Use case 3: Staged saves buffer

```typescript
// Stage minor insights during session
await wm.stageSave(session_id, {
  title:   "Redis TTL ignores NaN values",
  type:    "learning",
  content: "What: Redis uses default TTL for NaN values.",
});

// mem_session_end() commits staged saves automatically
await mem_session_end(session_id);
```

### Use case 4: Cross-tool state sharing

```typescript
// Tool 1: compute something expensive
const findings = await analyse_codebase();
await mem_working_set(session_id, "analysis", findings);

// Tool 2: use without recomputing
const cached = await mem_working_get(session_id, "analysis");
await mem_save({ content: `Based on: ${cached.summary}...`, ... });
```

---

## Session lifecycle with working memory

```
mem_session_start(project, agent)
  → creates Session in IStore
  → initializes AgentContext in IWorkingMemory
  → returns previous_context

... work ...

mem_working_set / mem_working_get   ← scratchpad

mem_session_summary(...)             ← structured summary

mem_session_end(session_id)
  → IWorkingMemory.flush()           ← commits staged saves
  → marks Session.ended_at
```

---

## Working memory backends

| Backend | Persistence | Shared | CF Workers | RAM |
|---|---|---|---|---|
| InMemoryWorkingMemory | ❌ Process lifetime | ❌ Single process | ❌ | ~1KB/session |
| RedisWorkingMemory | ✅ Survives restart | ✅ Multi-instance | ❌ | In Redis |
| DurableObjectWorkingMemory | ✅ DO storage | ❌ Per-DO | ✅ | In DO storage |

---

## Anti-patterns

```typescript
// ❌ Using working memory for permanent knowledge
await mem_working_set(session_id, "jwt_algorithm", "RS256");
// → Lost when session ends! Use mem_save instead.

// ❌ Staging everything and never committing mid-session
for (const insight of insights) {
  await wm.stageSave(session_id, insight);  // risky if crash
}
// → Save significant insights immediately with mem_save

// ❌ Too many small keys (multiple Redis round-trips)
await mem_working_set(session_id, "file", "auth.ts");
await mem_working_set(session_id, "function", "validateToken");
// → Group related state in one key instead

// ✅ Correct:
await mem_working_set(session_id, "location", { file: "auth.ts", fn: "validateToken" });
```

---

## Pending tasks

| # | Task | Priority | Done |
|---|---|---|---|
| WM-01 | active_topic auto-injection in mem_save | 🟡 | ⬜ |
| WM-02 | mem_working_update_context tool | 🟡 | ⬜ |
| WM-03 | Working memory stats in mem_stats output | 🟢 | ⬜ |
| WM-04 | npm run working-memory-report CLI | 🟢 | ⬜ |
| WM-05 | DurableObjectWorkingMemory: wire in mcp-do.ts | 🔴 | ⬜ |
| WM-06 | RedisWorkingMemory: add to clickhouse-tei.ts | 🔴 | ⬜ |
| WM-07 | working_memory_log: persist flush audit trail | 🟡 | ⬜ |
| WM-08 | TTL configuration via env vars | 🟡 | ⬜ |
| WM-09 | Tests: staged saves committed on session_end | 🟠 | ⬜ |
| WM-10 | Docs: working memory patterns in SETUP.md | 🟡 | ⬜ |
