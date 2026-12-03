// ─────────────────────────────────────────────
// Parity case list — one entry per (tool, args) pair.
//
// The case ORDER is part of the contract: some cases mutate state that
// later cases read (upserts, deletes, consolidation, merge). Both the
// TS export and any future Go run must execute this list in the same
// order against a freshly-seeded dataset, waiting `quietMs` after each
// call to let fire-and-forget scheduled work complete.
//
// Notes:
// - ids reference the seeded fixture (tests/parity/seed.ts)
// - uuids emitted by the TS core are normalized by the runner, so the
//   cases never hard-code generated ids except via seeding
// - tools registered in TOOL_REGEX but NOT wired in src/mcp/server.ts
//   dispatch (mem_export/mem_import/mem_link/mem_unlink/mem_relations/
//   mem_graph_expand) are intentionally ABSENT: the TS reference errors
//   "Unhandled tool"; capturing that error is a known-gap decision
//   documented in README (Fase 1 Go implements them reachable-or-not at
//   parity level ~"Unhandled tool").
// ─────────────────────────────────────────────

export interface ParityCase {
  name: string;
  tool: string;
  args: Record<string, unknown>;
  /** extra quiet ms after this call (defaults to QUIET_MS) */
  quietMs?: number;
}

const QUIET_MS = 30;

export const CASES: ParityCase[] = [
  // ── Project detection ─────────────────────────────────────────
  { name: "current_project_basename", tool: "mem_current_project",
    args: { cwd: "/tmp/fase0-demo-app" }, quietMs: QUIET_MS },

  // ── Session lifecycle ─────────────────────────────────────────
  { name: "session_start", tool: "mem_session_start",
    args: { project: "ginapse-cf", agent: "parity-driver" }, quietMs: QUIET_MS },

  // ── Write paths ───────────────────────────────────────────────
  { name: "save_full", tool: "mem_save", args: {
      title: "HNSW vector index swap", type: "architecture",
      content: "Decision: replace LanceDB with pure-Go HNSW persisted in SQLite.",
      verbatim: "idx := hnsw.New(64, cosine)",
      topic_key: "architecture/vector-index", scope: "project",
      project: "ginapse-cf", session_id: "sess-gin-003", agent: "parity-driver",
      prompt_context: "decide vector store for go rewrite", privacy: "public",
      capture_prompt: true }, quietMs: QUIET_MS },
  { name: "save_duplicate_rolling_window", tool: "mem_save", args: {
      title: "HNSW vector index swap", type: "architecture",
      content: "Decision: replace LanceDB with pure-Go HNSW persisted in SQLite.",
      project: "ginapse-cf", session_id: "sess-gin-003" }, quietMs: QUIET_MS },
  { name: "save_topic_key_upsert", tool: "mem_save", args: {
      title: "Refresh tokens honoured via httpOnly cookie", type: "decision",
      content: "Updated: refresh token rotation now single-use with reuse detection.",
      topic_key: "architecture/refresh-token", project: "ginapse-cf",
      session_id: "sess-gin-003" }, quietMs: QUIET_MS },
  { name: "save_validation_error", tool: "mem_save", args: {}, quietMs: QUIET_MS },
  { name: "save_prompt_context", tool: "mem_save_prompt", args: {
      session_id: "sess-gin-003", project: "ginapse-cf",
      prompt_context: "fase0 context: parity harness case list" }, quietMs: QUIET_MS },
  { name: "capture_passive", tool: "mem_capture_passive", args: {
      title: "Driver learned: fixture ordering", type: "learning",
      text: "Fixture ordering matters: search cases follow write cases.",
      project: "ginapse-cf", session_id: "sess-gin-003" }, quietMs: QUIET_MS },
  { name: "update_observation", tool: "mem_update", args: {
      id: "obs-gin-018",
      title: "Semantic dedup threshold revised",
      content: "Semantic dedup threshold: 0.84 cosine after re-tuning." }, quietMs: QUIET_MS },

  // ── Search paths ──────────────────────────────────────────────
  { name: "search_project", tool: "mem_search", args: {
      query: "auth token", project: "ginapse-cf",
      limit: 10, scope: "all", expand_episode: true, detail: "L1" }, quietMs: QUIET_MS },
  { name: "search_global_L2", tool: "mem_search", args: {
      query: "redis session", limit: 10, scope: "all",
      expand_episode: true, detail: "L2" }, quietMs: QUIET_MS },
  { name: "search_types_filter", tool: "mem_search", args: {
      query: "race crash", types: ["bugfix"], project: "ginapse-cf",
      limit: 5, scope: "all", expand_episode: true, detail: "L1" }, quietMs: QUIET_MS },
  { name: "search_wildcard_L0", tool: "mem_search", args: {
      query: "*", project: "ginapse-cf", limit: 10, scope: "all",
      expand_episode: false, detail: "L0" }, quietMs: QUIET_MS },

  // ── Progressive disclosure reads ──────────────────────────────
  { name: "get_observation_L0", tool: "mem_get_observation",
    args: { id: "obs-gin-002", detail: "L0" }, quietMs: QUIET_MS },
  { name: "get_observation_after_update", tool: "mem_get_observation",
    args: { id: "obs-gin-018", detail: "L0" }, quietMs: QUIET_MS },
  { name: "timeline", tool: "mem_timeline",
    args: { observation_id: "obs-gin-006" }, quietMs: QUIET_MS },
  { name: "context", tool: "mem_context",
    args: { project: "ginapse-cf", limit: 5, detail: "L2" }, quietMs: QUIET_MS },

  // ── Graph + compare ───────────────────────────────────────────
  { name: "compare", tool: "mem_compare",
    args: { id_a: "obs-gin-001", id_b: "obs-gin-007" }, quietMs: QUIET_MS },
  { name: "related", tool: "mem_related", args: {
      id: "obs-gin-001", max_depth: 2, min_strength: 0.2 }, quietMs: QUIET_MS },

  // ── Conflict + beliefs ────────────────────────────────────────
  { name: "judge", tool: "mem_judge", args: {
      winner_id: "obs-gin-013", loser_id: "obs-gin-012",
      reason: "collector fix supersedes crash discovery" }, quietMs: QUIET_MS },
  { name: "beliefs_list", tool: "mem_beliefs", args: {
      project: "ginapse-cf", min_confidence: 0.5, limit: 20 }, quietMs: QUIET_MS },
  { name: "belief_get", tool: "mem_belief_get",
    args: { id: "belief-gin-1" }, quietMs: QUIET_MS },

  // ── Session close + consolidation ─────────────────────────────
  { name: "session_summary", tool: "mem_session_summary", args: {
      session_id: "sess-gin-003", project: "ginapse-cf",
      goal: "run parity harness", discoveries: "fixture determinism holds",
      accomplished: "write+read cases exercised",
      next_steps: "implement Go phase 1",
      files: "tests/parity/run-parity.ts", summary: "fase0 parity run" }, quietMs: 120 },
  { name: "consolidate", tool: "mem_consolidate",
    args: { project: "ginapse-cf" }, quietMs: 120 },
  { name: "beliefs_after_consolidation", tool: "mem_beliefs", args: {
      project: "ginapse-cf", min_confidence: 0.5, limit: 20 }, quietMs: QUIET_MS },
  { name: "session_end", tool: "mem_session_end", args: {
      session_id: "sess-gin-003", compress: false, keepRounds: 10 }, quietMs: 120 },

  // ── Observability ─────────────────────────────────────────────
  { name: "stats_global", tool: "mem_stats", args: {}, quietMs: QUIET_MS },
  { name: "stats_project", tool: "mem_stats",
    args: { project: "ginapse-cf" }, quietMs: QUIET_MS },
  { name: "doctor", tool: "mem_doctor",
    args: { project: "ginapse-cf" }, quietMs: QUIET_MS },

  // ── Admin: merge projects (state-mutating, last block) ────────
  { name: "merge_projects", tool: "mem_merge_projects", args: {
      variants: ["side-project-x"], canonical: "side-project-x-main" }, quietMs: QUIET_MS },
  { name: "context_after_merge", tool: "mem_context", args: {
      project: "side-project-x-main", limit: 5, detail: "L2" }, quietMs: QUIET_MS },
  { name: "stats_after_merge", tool: "mem_stats", args: {}, quietMs: QUIET_MS },

  // ── v0.7 — ginapse:// URIs + OpenViking-inspired navigation ────
  { name: "resolve_uri_obs", tool: "mem_resolve_uri",
    args: { uri: "ginapse://obs/obs-gin-001" }, quietMs: QUIET_MS },
  { name: "resolve_uri_obs_missing", tool: "mem_resolve_uri",
    args: { uri: "ginapse://obs/obs-gin-999" }, quietMs: QUIET_MS },
  { name: "resolve_uri_session", tool: "mem_resolve_uri",
    args: { uri: "ginapse://session/sess-gin-001" }, quietMs: QUIET_MS },
  { name: "resolve_uri_project", tool: "mem_resolve_uri",
    args: { uri: "ginapse://project/ginapse-cf" }, quietMs: QUIET_MS },
  { name: "resolve_uri_room", tool: "mem_resolve_uri",
    args: { uri: "ginapse://project/ginapse-cf/room/architecture" }, quietMs: QUIET_MS },
  { name: "resolve_uri_invalid", tool: "mem_resolve_uri",
    args: { uri: "http://nope" }, quietMs: QUIET_MS },
  { name: "room_overview_list", tool: "mem_room_overview",
    args: { project: "ginapse-cf", detail: "L1" }, quietMs: QUIET_MS },
  { name: "room_overview_room", tool: "mem_room_overview",
    args: { project: "ginapse-cf", room: "architecture", detail: "L1" }, quietMs: QUIET_MS },
  { name: "search_planned", tool: "mem_search_planned", args: {
      query: "architecture auth token", project: "ginapse-cf",
      limit: 5, scope: "all", detail: "L1" }, quietMs: QUIET_MS },
  { name: "session_export", tool: "mem_session_export",
    args: { session_id: "sess-gin-001" }, quietMs: QUIET_MS },
];
