// ─────────────────────────────────────────────
// Deterministic fixture dataset.
//
// Builds a fresh SQLite DB in a temp dir with a known, fixed state:
// ~40 observations (all ObsTypes, privacy tiers, decay states, hygiene
// states), 4 sessions, 8 relations, 3 beliefs, 5 search-log rows and a
// live stub vector index. Everything has fixed ids and fixed epoch
// timestamps so both the TS reference and the Go binary can replay
// the exact same state and evolve it identically through the case list.
//
// Returns the LIVE instances (store + vectors + embedder) so the MCP
// fixture server can wire GinapseCore against exactly this state.
//
// NOTE (known TS gap, recorded for the migration): the local schema
// only applies migrations/001_init.sql, and SQLiteStore.save() does NOT
// persist v0.2+ columns (saliency, pinned, evidence_count, …). The seed
// mirrors exactly what a real local DB looks like after this codepath.
// ─────────────────────────────────────────────

import * as fs from "fs";
import * as path from "path";
import { createRequire } from "module";
import type { Observation, Session, Relation } from "../../src/core/types";
import type { IEmbedder, IVectorStore } from "../../src/core/interfaces";
import { SQLiteStore } from "../../src/adapters/local/SQLiteStore";
import { DeterministicEmbedder, StubVectorStore } from "./stubs";
import { hashObservation } from "../../src/core/utils";

const _require = createRequire(import.meta.url);

export const T0 = 1_700_000_000_000; // fixed epoch ms — Nov 14 2023
export const STEP_MS = 3 * 60 * 1000; // 3 min between observations

function ts(index: number): number {
  return T0 + index * STEP_MS;
}

interface RowSpec {
  id: string;
  project: string;
  session: string;
  type: string;
  title: string;
  content: string;
  verbatim?: string;
  topic_key?: string;
  privacy?: string;
  scope?: string;
  agent?: string;
  prompt_context?: string;
  strength?: number;
  access_count?: number;
  last_accessed_offset?: number;
  archived_at?: number;
  deleted_at?: number;
  superseded_by?: string;
  revision_count?: number;
}

const ROWS: RowSpec[] = [
  // ── Session sess-gin-001: auth work ─────────────────────────
  { id: "obs-gin-001", project: "ginapse-cf", session: "sess-gin-001", type: "architecture",
    title: "Auth uses RS256 JWT with 15 min TTL",
    content: "Checked: /login flow, refresh token handling, cookie flags.",
    topic_key: "architecture/auth-model", agent: "claude-code" },
  { id: "obs-gin-002", project: "ginapse-cf", session: "sess-gin-001", type: "decision",
    title: "Refresh tokens in httpOnly cookie",
    content: "Why: XSS surface reduction. Refresh token never exposed to JS.",
    verbatim: "res.cookie('refresh', token, { httpOnly: true, sameSite: 'strict' })",
    topic_key: "architecture/refresh-token", agent: "claude-code",
    prompt_context: "how should we store refresh tokens securely" },
  { id: "obs-gin-003", project: "ginapse-cf", session: "sess-gin-001", type: "pattern",
    title: "Middleware chain for route guards",
    content: "Middleware chain pattern: guard → session → rate limit → handler.",
    strength: 0.8, access_count: 2, last_accessed_offset: 200 },
  { id: "obs-gin-004", project: "ginapse-cf", session: "sess-gin-001", type: "config",
    title: "CORS allowlist for staging",
    content: "CORS allowlist: only *.example.net and localhost dev ports.",
    verbatim: "CORS_ALLOWED_ORIGINS=https://staging.example.net,http://localhost:5173" },
  { id: "obs-gin-005", project: "ginapse-cf", session: "sess-gin-001", type: "discovery",
    title: "Upstream lib leaks stack traces",
    content: "Upstream lib leaks stack traces in 500 responses when debug flag is on.",
    privacy: "local" },

  // ── Session sess-gin-002: bugfix + learning ─────────────────
  { id: "obs-gin-006", project: "ginapse-cf", session: "sess-gin-002", type: "bugfix",
    title: "Race condition in session refresh",
    content: "Race condition in session refresh under concurrent tab load.",
    verbatim: "if (!lock.tryAcquire(sessionid)) return; // was missing",
    strength: 0.65, access_count: 1, last_accessed_offset: 150 },
  { id: "obs-gin-007", project: "ginapse-cf", session: "sess-gin-002", type: "decision",
    title: "Move session storage to Redis",
    content: "Move session storage to Redis to support horizontal scale.",
    superseded_by: "belief-gin-1", revision_count: 2 },
  { id: "obs-gin-008", project: "ginapse-cf", session: "sess-gin-002", type: "learning",
    title: "Redis key expiry vs sliding sessions",
    content: "Redis key expiry interacts badly with sliding sessions; prefer explicit renew.",
    strength: 0.42, access_count: 0 },
  { id: "obs-gin-009", project: "ginapse-cf", session: "sess-gin-002", type: "architecture",
    title: "Rate limiting at edge",
    content: "Rate limiting at edge with sliding window; token bucket per IP.",
    strength: 0.2, access_count: 0 },
  { id: "obs-gin-010", project: "ginapse-cf", session: "sess-gin-002", type: "bugfix",
    title: "Retry loop on 429 exhausted budget",
    content: "Retry loop on 429 exhausted the request budget in tests.",
    strength: 0.15, access_count: 0 },
  { id: "obs-gin-011", project: "ginapse-cf", session: "sess-gin-002", type: "rationale",
    title: "Redis migration rationale",
    content: "Redis migration rationale: single-node SQLite cannot scale writes.",
    scope: "personal" },

  // ── Session sess-gin-003 (open session) ─────────────────────
  { id: "obs-gin-012", project: "ginapse-cf", session: "sess-gin-003", type: "discovery",
    title: "Dashboard crash after cache warmup",
    content: "Dashboard crash after cache warmup with empty payload." },
  { id: "obs-gin-013", project: "ginapse-cf", session: "sess-gin-003", type: "bugfix",
    title: "Null-safe metrics collector",
    content: "Null-safe metrics collector guards empty payload buckets." },
  { id: "obs-gin-014", project: "ginapse-cf", session: "sess-gin-003", type: "learning",
    title: "K8s upgrade checklist for stateful sets",
    content: "K8s upgrade checklist for stateful sets: drain, backup, staggered rollout." },
  { id: "obs-gin-015", project: "ginapse-cf", session: "sess-gin-003", type: "config",
    title: "Postgres connection pool sizing",
    content: "Postgres connection pool sizing: 20 per pod, max 200 cluster.",
    strength: 0.35 },
  { id: "obs-gin-016", project: "ginapse-cf", session: "sess-gin-003", type: "decision",
    title: "Deprecate JSON logging in favor of OTLP",
    content: "Deprecate JSON logging in favor of OTLP collectors next quarter." },
  { id: "obs-gin-017", project: "ginapse-cf", session: "sess-gin-003", type: "architecture",
    title: "Internal RPC keep-alive design",
    content: "Internal RPC keep-alive: heartbeat ping every 30s, reconnect with jitter.",
    agent: "cursor" },
  { id: "obs-gin-018", project: "ginapse-cf", session: "sess-gin-003", type: "discovery",
    title: "Semantic dedup threshold analysis",
    content: "Semantic dedup threshold: 0.86 cosine downgraded after eval run." },
  { id: "obs-gin-019", project: "ginapse-cf", session: "sess-gin-003", type: "pattern",
    title: "Retry with jitter helper",
    content: "Retry with jitter helper lives in src/utils/backoff.ts." },
  { id: "obs-gin-020", project: "ginapse-cf", session: "sess-gin-003", type: "discovery",
    title: "Private audit notes",
    content: "Internal audit discussion — restricted.",
    privacy: "redacted" },

  // ── Archived / deleted / hygiene rows ───────────────────────
  { id: "obs-gin-021", project: "ginapse-cf", session: "sess-gin-002", type: "decision",
    title: "Use SQLite for local storage",
    content: "Use SQLite for local storage — superseded by Redis decision.",
    topic_key: "architecture/local-store", superseded_by: "belief-gin-1",
    strength: 0.24 },
  { id: "obs-gin-022", project: "ginapse-cf", session: "sess-gin-001", type: "learning",
    title: "Old refresh token rotation",
    content: "Old refresh token rotation scheme, replaced by httpOnly cookie.",
    topic_key: "architecture/refresh-token", deleted_at: 1,
    revision_count: 3 },
  { id: "obs-gin-023", project: "ginapse-cf", session: "sess-gin-001", type: "bugfix",
    title: "Cookie expires drift on slow clocks",
    content: "Cookie expires drift on slow clocks caused forced re-login.",
    strength: 0.28 },
  { id: "obs-gin-024", project: "ginapse-cf", session: "sess-gin-002", type: "discovery",
    title: "Session lock contention metrics",
    content: "Session lock contention metrics show spikes at 9am wall time.",
    strength: 0.3 },
  { id: "obs-gin-025", project: "ginapse-cf", session: "sess-gin-002", type: "config",
    title: "Session cookie sameSite config",
    content: "Session cookie sameSite: strict; secure: true in prod.",
    privacy: "session" },

  // ── side-project-x ──────────────────────────────────────────
  { id: "obs-side-001", project: "side-project-x", session: "sess-side-001", type: "architecture",
    title: "Side project uses Postgres only",
    content: "Side project uses Postgres only, no CF Workers." },
  { id: "obs-side-002", project: "side-project-x", session: "sess-side-001", type: "decision",
    title: "Server-side rendering via Vite",
    content: "Server-side rendering via Vite SSR plugin." },
  { id: "obs-side-003", project: "side-project-x", session: "sess-side-001", type: "learning",
    title: "Edge caching warm-up strategy",
    content: "Edge caching warm-up strategy differs per region." },
  { id: "obs-side-004", project: "side-project-x", session: "sess-side-001", type: "bugfix",
    title: "SSR hydration mismatch fix",
    content: "SSR hydration mismatch fixed by server-rendered footer." },
  { id: "obs-side-005", project: "side-project-x", session: "sess-side-001", type: "pattern",
    title: "Graceful shutdown pattern",
    content: "Graceful shutdown pattern: SIGTERM drain then pool close." },

  // ── personal scope rows ─────────────────────────────────────
  { id: "obs-personal-001", project: "ginapse-cf", session: "sess-gin-001", type: "learning",
    title: "User prefers short PRs",
    content: "User prefers short PRs with single-topic commits.",
    scope: "personal" },
  { id: "obs-personal-002", project: "ginapse-cf", session: "sess-gin-001", type: "pattern",
    title: "Commit message convention",
    content: "Commit message convention: conventional commits with scope.",
    scope: "personal", strength: 0.9, access_count: 3, last_accessed_offset: 100 },
  { id: "obs-personal-003", project: "ginapse-cf", session: "sess-gin-002", type: "decision",
    title: "Local-first memory storage",
    content: "Local-first memory storage: memory stays on the machine by default.",
    scope: "personal" },
];

interface SessionSpec {
  id: string;
  project: string;
  agent?: string;
  started_at: number;
  ended_at?: number;
  goal?: string;
  summary?: string;
  discoveries?: string;
  accomplished?: string;
  next_steps?: string;
  files?: string;
}

const SESSIONS: SessionSpec[] = [
  { id: "sess-gin-001", project: "ginapse-cf", agent: "claude-code",
    started_at: ts(0), ended_at: ts(20),
    goal: "Design auth and refresh token flow",
    summary: "Auth loop designed; refresh stored httpOnly; CORS pinned.",
    discoveries: "Upstream lib leaks stack traces with debug flag on.",
    accomplished: "Auth middleware chain drafted; rate limit decision.",
    next_steps: "Rollout cookies to staging; verify TTL in prod.",
    files: "src/auth/middleware.ts, src/auth/cookies.ts" },
  { id: "sess-gin-002", project: "ginapse-cf", agent: "claude-code",
    started_at: ts(30), ended_at: ts(50),
    goal: "Fix session refresh race",
    discoveries: "Redis expiry interacts badly with sliding sessions.",
    accomplished: "Race fixed with tryAcquire lock.",
    files: "src/services/session.ts" },
  { id: "sess-gin-003", project: "ginapse-cf", agent: "cursor",
    started_at: ts(60) }, // intentionally open (no end) — keep-alive target
  { id: "sess-side-001", project: "side-project-x",
    started_at: ts(35), ended_at: ts(45),
    summary: "SSR pipeline wired; hydration fixed." },
];

const RELATIONS: Relation[] = [
  { source_id: "obs-gin-003", target_id: "obs-gin-001", type: "extends",
    strength: 0.8, evidence: "shared auth model flow", created_at: ts(20) },
  { source_id: "obs-gin-007", target_id: "obs-gin-001", type: "contradicts",
    strength: 0.7, evidence: "SQLite vs Redis storage decision",
    created_at: ts(40), provenance: "INFERRED", confidence: 0.70 },
  { source_id: "obs-gin-012", target_id: "obs-gin-005", type: "caused_by",
    strength: 0.6, evidence: "debug flag + slow clock",
    created_at: ts(60), provenance: "EXTRACTED", confidence: 0.90 },
  { source_id: "obs-gin-015", target_id: "obs-gin-002", type: "related",
    strength: 0.5, evidence: "cookie + redis expire interplay",
    created_at: ts(60) },
  { source_id: "obs-gin-010", target_id: "obs-gin-009", type: "related",
    strength: 0.12, evidence: "rate limit vs retry budget",
    created_at: ts(40), provenance: "AMBIGUOUS", confidence: 0.40 },
  { source_id: "obs-side-001", target_id: "obs-side-002", type: "related",
    strength: 0.55, evidence: "revision on server framework",
    created_at: ts(45) },
  { source_id: "obs-personal-002", target_id: "obs-personal-001", type: "related",
    strength: 0.6, evidence: "short PRs to scoped commits",
    created_at: ts(20) },
  { source_id: "obs-gin-014", target_id: "obs-gin-019", type: "related",
    strength: 0.4, evidence: "upgrade checklist references backoff docs",
    created_at: ts(60) },
];

const BELIEFS: Array<Record<string, unknown>> = [
  { id: "belief-gin-1", project: "ginapse-cf",
    statement: "Session storage moves to Redis under task lock",
    confidence: 0.9, evidence_ids: ["obs-gin-007"],
    contradicted_by: [], pinned: false,
    created_at: ts(50), updated_at: ts(50), deleted_at: null },
  { id: "belief-gin-2", project: "ginapse-cf",
    statement: "Refresh tokens never leave httpOnly cookies",
    confidence: 0.75, evidence_ids: ["obs-gin-002"], contradicted_by: [],
    pinned: true, created_at: ts(22), updated_at: ts(22), deleted_at: null },
  { id: "belief-side-1", project: "side-project-x",
    statement: "SSR through Vite plugin is the canonical path",
    confidence: 0.6, evidence_ids: ["obs-side-002"], contradicted_by: [],
    pinned: false, created_at: ts(45), updated_at: ts(45), deleted_at: null },
];

const SEARCH_LOG = [
  { id: "sl-1", query: "auth token", project: "ginapse-cf", result_types: ["architecture", "decision"], created_at: ts(15) },
  { id: "sl-2", query: "jwt ttl", project: "ginapse-cf", result_types: ["architecture"], created_at: ts(18) },
  { id: "sl-3", query: "crash retry", project: "ginapse-cf", result_types: ["bugfix", "learning"], created_at: ts(44) },
  { id: "sl-4", query: "cache", project: "side-project-x", result_types: ["discovery"], created_at: ts(46) },
  { id: "sl-5", query: "k8s upgrade", project: "side-project-x", result_types: ["learning"], created_at: ts(48) },
];

function buildObservation(row: RowSpec, index: number, hash: string): Observation {
  const createdAt = ts(index + 1);
  const lastAccessed = row.last_accessed_offset != null
    ? createdAt + row.last_accessed_offset * 60_000
    : createdAt;
  const topicParts = row.topic_key?.split("/") ?? [];
  return {
    id: row.id,
    title: row.title,
    type: row.type as Observation["type"],
    content: row.content,
    verbatim: row.verbatim ?? null,
    topic_key: row.topic_key ?? null,
    scope: (row.scope ?? "project") as "project" | "personal",
    project: row.project,
    room: topicParts[0] ?? null,
    session_id: row.session,
    agent: row.agent ?? null,
    prompt_context: row.prompt_context ?? null,
    privacy: (row.privacy ?? "public") as Observation["privacy"],
    content_hash: hash,
    strength: row.strength ?? 1.0,
    access_count: row.access_count ?? 0,
    last_accessed: lastAccessed,
    archived_at: row.archived_at ?? null,
    saliency: 0.5,
    pinned: false,
    relation_degree: RELATIONS.filter(r => r.source_id === row.id || r.target_id === row.id).length,
    contradiction_count: RELATIONS.filter(r => r.target_id === row.id && r.type === "contradicts").length,
    project_centrality: 0,
    evidence_count: 1,
    merged_from: null,
    duplicate_count: 0,
    revision_count: row.revision_count ?? 0,
    last_seen_at: null,
    deleted_at: row.deleted_at ?? null,
    created_at: createdAt,
    updated_at: createdAt,
    superseded_by: row.superseded_by ?? null,
  } satisfies Observation;
}

export interface SeededFixture {
  dbPath: string;
  store: SQLiteStore;
  vectors: StubVectorStore;
  embedder: DeterministicEmbedder;
  observationCount: number;
}

export async function seedDataset(dbPath: string): Promise<SeededFixture> {
  // 1. Fresh DB with ONLY 001_init.sql (matches local.ts prod wiring)
  const schema = fs.readFileSync(
    path.resolve(import.meta.dirname, "../../migrations/001_init.sql"), "utf8");
  const store = new SQLiteStore(dbPath, schema);

  const embedder = new DeterministicEmbedder();
  const vectors = new StubVectorStore();

  // 2. Sessions
  for (const s of SESSIONS) {
    await store.saveSession({
      id: s.id, project: s.project, agent: s.agent ?? null,
      summary: s.summary ?? null, goal: s.goal ?? null,
      discoveries: s.discoveries ?? null, accomplished: s.accomplished ?? null,
      next_steps: s.next_steps ?? null, files: s.files ?? null,
      started_at: s.started_at, ended_at: s.ended_at ?? null,
      beliefs_formed: [], episode_id: null,
    } as Session);
  }

  // 3. Observations — deterministic ids, timestamps, hashes
  const observations: Observation[] = [];
  for (const [index, row] of ROWS.entries()) {
    const hash = await hashObservation({
      title: row.title,
      type: row.type as never,
      content: row.content,
      scope: (row.scope ?? "project"),
    } as never);
    const obs = buildObservation(row, index, hash);
    observations.push(obs);
    await store.save(obs);
  }

  // 4. Relations + beliefs
  for (const rel of RELATIONS) {
    await store.saveRelation(rel);
  }
  for (const b of BELIEFS) {
    await store.saveBelief(b as never);
  }

  // 5. Freeze hygiene stamps that prod code would set via Date.now()
  const Database = _require("better-sqlite3");
  const raw = new Database(dbPath);
  raw.prepare("UPDATE observations SET deleted_at = ? WHERE id = ?")
    .run(ts(25), "obs-gin-022");
  raw.close();

  // 6. Live stub vector index for every non-deleted observation
  for (const obs of observations) {
    if (obs.deleted_at != null) continue;
    await vectors.insert(obs.id, await embedder.embed(obs));
  }

  // 7. search_log via raw insert (logSearch uses Date.now + random id)
  const raw2 = new Database(dbPath);
  for (const entry of SEARCH_LOG) {
    raw2.prepare(
      "INSERT INTO search_log (id, query, project, result_types, result_count, created_at) VALUES (?, ?, ?, ?, ?, ?)"
    ).run(entry.id, entry.query, entry.project, JSON.stringify(entry.result_types), entry.result_types.length, entry.created_at);
  }
  raw2.close();

  return { dbPath, store, vectors, embedder, observationCount: observations.length };
}

export const SEED_META = {
  version: 1,
  anchor_epoch_ms: T0,
  observation_count: ROWS.length,
  session_count: SESSIONS.length,
  relation_count: RELATIONS.length,
  belief_count: BELIEFS.length,
  search_log_count: SEARCH_LOG.length,
};
