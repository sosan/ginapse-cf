import { z } from "zod";

// ─────────────────────────────────────────────
// Shared Zod schemas for all 19 MCP tools
// Used by both stdio and HTTP/SSE transports
// ─────────────────────────────────────────────

export const ObsTypeSchema = z.enum([
  "bugfix", "architecture", "decision",
  "pattern", "config", "discovery", "learning",
]);

export const ScopeSchema = z.enum(["project", "personal"]);

export const PrivacySchema = z.enum(["public", "local", "session", "redacted"]);

export const ObservationDetailSchema = z.enum(["L0", "L1", "L2"]);

// ─────────────────────────────────────────────
// Tool schemas (input)
// ─────────────────────────────────────────────

export const MemSaveSchema = z.object({
  title:          z.string().min(1).max(200).describe("Short, searchable title for this memory"),
  type:           ObsTypeSchema.describe("Category of this observation"),
  content:        z.string().min(1).describe("What/Why/Where/Learned — agent-curated summary"),
  verbatim:       z.string().optional().describe("Original output, code snippet, or raw decision text (MemPalace verbatim layer)"),
  topic_key:      z.string().optional().describe("Stable key for evolving topics, e.g. 'architecture/auth-model'. Same key → upsert"),
  scope:          ScopeSchema.default("project").describe("'project' (default) or 'personal'"),
  project:        z.string().min(1).describe("Project name — use mem_current_project if unsure"),
  session_id:     z.string().min(1).describe("Current session ID from mem_session_start"),
  agent:          z.string().optional().describe("Agent identifier, e.g. 'claude-code'"),
  prompt_context: z.string().optional().describe("Current prompt context (stripped of <private> tags)"),
  privacy:        PrivacySchema.default("public").describe("Privacy level for this observation"),
  capture_prompt: z.boolean().default(true).describe("Set false for automated saves (SDD artifacts etc)"),
});

export const MemUpdateSchema = z.object({
  id:       z.string().min(1).describe("Observation ID to update"),
  title:    z.string().optional(),
  content:  z.string().optional(),
  verbatim: z.string().optional(),
  type:     ObsTypeSchema.optional(),
});

export const MemDeleteSchema = z.object({
  id:   z.string().min(1).describe("Observation ID to delete"),
  hard: z.boolean().default(false).describe("Hard delete removes permanently. Default: soft delete"),
});

export const MemSearchSchema = z.object({
  query:   z.string().min(1).describe("Search query — supports natural language and keywords"),
  project: z.string().optional().describe("Scope search to a specific project (wing). Recommended."),
  types:   z.array(ObsTypeSchema).optional().describe("Filter by observation type"),
  limit:   z.number().int().min(1).max(50).default(10),
  scope:   z.enum(["project", "personal", "all"]).default("all"),
  expand_episode: z.boolean().default(true).describe("v0.3: reconstruct coherent episode from results (default: true)"),
  detail: ObservationDetailSchema.default("L1").describe("v0.6 detail level: L0 full content, L1 excerpt, L2 title/type/topic only"),
  room:    z.string().optional().describe("v0.7: restrict results to one room (topic family), e.g. 'architecture' — directory-scoped search"),
});

export const MemGetSchema = z.object({
  id: z.string().min(1).describe("Observation ID"),
  detail: ObservationDetailSchema.default("L0").describe("v0.6 detail level; defaults to L0 for full observation loads"),
});

export const MemTimelineSchema = z.object({
  observation_id: z.string().min(1).describe("Anchor observation — returns chronological context from its session"),
});

export const MemContextSchema = z.object({
  project: z.string().min(1).describe("Project name"),
  limit:   z.number().int().min(1).max(50).default(20),
  detail: ObservationDetailSchema.default("L2").describe("v0.6 detail level; defaults to L2 for overview context"),
});

export const MemSessionStartSchema = z.object({
  project: z.string().min(1).describe("Project name — use mem_current_project first"),
  agent:   z.string().optional().describe("Agent identifier"),
});

export const MemSessionEndSchema = z.object({
  session_id: z.string().min(1),
  compress: z.boolean().default(false).describe("v0.6: asynchronously compress old session rounds and extract memories"),
  keepRounds: z.number().int().min(1).max(100).default(10).describe("v0.6: rounds to keep unarchived when compress=true"),
});

export const MemSessionSummarySchema = z.object({
  session_id:   z.string().min(1),
  project:      z.string().min(1),
  goal:         z.string().optional().describe("What was the session goal?"),
  discoveries:  z.string().optional().describe("Unexpected findings"),
  accomplished: z.string().optional().describe("What was completed"),
  next_steps:   z.string().optional().describe("Recommended next actions"),
  files:        z.string().optional().describe("Key files touched (comma-separated paths)"),
  summary:      z.string().optional().describe("Free-form summary"),
});

export const MemSuggestTopicKeySchema = z.object({
  type:  ObsTypeSchema.describe("Observation type — used for family prefix"),
  title: z.string().min(1).describe("Title of the observation — used for the slug"),
});

export const MemJudgeSchema = z.object({
  winner_id: z.string().min(1).describe("ID of the observation to keep"),
  loser_id:  z.string().min(1).describe("ID of the observation to soft-delete"),
  reason:    z.string().min(1).describe("Why winner supersedes loser"),
});

export const MemCompareSchema = z.object({
  id_a: z.string().min(1).describe("First observation ID"),
  id_b: z.string().min(1).describe("Second observation ID"),
});

export const MemRelatedSchema = z.object({
  id:        z.string().min(1).describe("Observation ID to traverse from"),
  max_depth: z.number().int().min(1).max(4).default(2).describe("BFS depth in the relation graph"),
  min_strength: z.number().min(0).max(1).default(0.2).describe("Minimum relation strength to follow"),
});

export const MemGraphExpandSchema = z.object({
  id:        z.string().min(1).describe("Observation ID to expand from"),
  depth:     z.number().int().min(1).max(4).default(2).describe("BFS depth in the relation graph"),
});

export const MemCapturePassiveSchema = z.object({
  title:      z.string().min(1),
  text:       z.string().min(1).describe("Agent-extracted learning from its own output — no LLM call"),
  verbatim:   z.string().optional().describe("Raw output that produced this learning"),
  type:       ObsTypeSchema.default("discovery"),
  project:    z.string().min(1),
  session_id: z.string().min(1),
});

export const MemCurrentProjectSchema = z.object({
  cwd: z.string().min(1).describe("Current working directory — never errors, returns best guess"),
});

export const MemStatsSchema = z.object({
  project: z.string().optional().describe("Scope stats to a project. Omit for global stats."),
});

export const MemDoctorSchema = z.object({
  project: z.string().min(1).describe("Project to diagnose"),
});

export const MemMergeProjectsSchema = z.object({
  variants:  z.array(z.string()).min(1).describe("Project name variants to merge"),
  canonical: z.string().min(1).describe("Canonical project name to merge into"),
});

export const MemSavePromptSchema = z.object({
  session_id:     z.string().min(1),
  project:        z.string().min(1),
  prompt_context: z.string().min(1).describe("Current prompt context to store for later mem_save calls"),
});

// v0.3 Episodic Memory tools
export const MemBeliefsSchema = z.object({
  project:        z.string().min(1).describe("Project to list beliefs for"),
  min_confidence: z.number().min(0).max(1).default(0.5).describe("Minimum confidence threshold"),
  limit:         z.number().int().min(1).max(50).default(20),
});

export const MemBeliefGetSchema = z.object({
  id: z.string().min(1).describe("Belief ID to retrieve with evidence observations"),
});

export const MemConsolidateSchema = z.object({
  project: z.string().min(1).describe("Project to consolidate"),
  since:   z.number().optional().describe("Unix ms — only process observations after this"),
});

export const MemExportSchema = z.object({
  project: z.string().min(1).describe("Project to export as .ginapsepack JSON"),
});

export const MemImportSchema = z.object({
  pack:          z.string().describe("Serialized .ginapsepack JSON (string contents)"),
  target_project: z.string().optional().describe("Override target project name during import"),
});

export const MemLinkSchema = z.object({
  source_id: z.string().min(1).describe("Source observation ID"),
  target_id: z.string().min(1).describe("Target observation ID"),
  type: z.enum(["causes", "fixes", "contradicts", "supports", "supersedes", "derived_from", "related_to"]).describe("Relation type"),
  strength: z.number().min(0).max(1).optional().describe("Confidence (0..1)"),
  evidence: z.string().optional().describe("Short string explaining the link"),
});

export const MemUnlinkSchema = z.object({
  source_id: z.string().min(1),
  target_id: z.string().min(1),
});

export const MemRelationsSchema = z.object({
  id: z.string().min(1).describe("Observation ID — list its relations"),
});

// v0.7 — ginapse:// URI scheme + OpenViking-inspired navigation
export const MemResolveURISchema = z.object({
  uri: z.string().min(1).describe("ginapse:// URI: ginapse://obs/<id>, ginapse://session/<id>, ginapse://project/<p>, ginapse://project/<p>/room/<room>, ginapse://stats, ginapse://health"),
});

export const MemRoomOverviewSchema = z.object({
  project: z.string().min(1).describe("Project name"),
  room:    z.string().optional().describe("Room (topic family) to summarize. Omit to list all rooms with L0 abstracts."),
  detail:  ObservationDetailSchema.default("L1").describe("Detail level for the room's observations"),
});

export const MemSearchPlannedSchema = z.object({
  query:   z.string().min(1).describe("Search query"),
  project: z.string().optional().describe("Project to search. Recommended — enables room scope resolution."),
  types:   z.array(ObsTypeSchema).optional().describe("Filter by observation type"),
  limit:   z.number().int().min(1).max(50).default(10),
  scope:   z.enum(["project", "personal", "all"]).default("all"),
  detail:  ObservationDetailSchema.default("L1").describe("v0.6 detail level"),
  room:    z.string().optional().describe("Explicit room scope. Omit to auto-resolve from the query."),
});

export const MemSessionExportSchema = z.object({
  session_id: z.string().min(1).describe("Session ID — exports the session as a Markdown document (ginapse://session/<id>)"),
});

// ─────────────────────────────────────────────
// Tool registry — name + schema + description
// Single source of truth for both transports
// ─────────────────────────────────────────────

export const TOOL_REGISTRY = {
  mem_save: {
    description: "Save a structured observation (bugfix, architecture decision, learning, etc). The agent decides what's worth remembering — not a firehose. Returns immediately; embedding is async.",
    schema: MemSaveSchema,
  },
  mem_update: {
    description: "Update an existing observation by ID. Increments revision_count. Re-embeds asynchronously if content changed.",
    schema: MemUpdateSchema,
  },
  mem_delete: {
    description: "Delete an observation. Soft-delete by default (recoverable). Hard delete removes permanently from store and vector index.",
    schema: MemDeleteSchema,
  },
  mem_search: {
    description: "Search memories with hybrid retrieval. v0.3: expand_episode=true (default) returns Episode — coherent narrative instead of flat results.",
    schema: MemSearchSchema,
  },
  mem_beliefs: {
    description: "v0.3: List active beliefs for a project, sorted by confidence. Beliefs are stable conclusions derived from observation clusters.",
    schema: MemBeliefsSchema,
  },
  mem_belief_get: {
    description: "v0.3: Get a belief with its evidence observations and contradiction list.",
    schema: MemBeliefGetSchema,
  },
  mem_consolidate: {
    description: "v0.3: Manually trigger consolidation for a project. Forms beliefs from similar observation groups. Normally runs automatically at session end.",
    schema: MemConsolidateSchema,
  },
  mem_export: {
    description: "v0.6: Export a project's observations, relations, beliefs, and sessions as a .ginapsepack JSON string.",
    schema: MemExportSchema,
  },
  mem_import: {
    description: "v0.6: Import a .ginapsepack JSON string. Returns counts of imported vs merged observations.",
    schema: MemImportSchema,
  },
  mem_link: {
    description: "v0.6: Explicitly create or update a relation between two observations.",
    schema: MemLinkSchema,
  },
  mem_unlink: {
    description: "v0.6: Remove all relations between two observations.",
    schema: MemUnlinkSchema,
  },
  mem_relations: {
    description: "v0.6: List relations for a given observation.",
    schema: MemRelationsSchema,
  },
  mem_get_observation: {
    description: "Get full untruncated content of a specific observation, including verbatim storage. Layer 3 of progressive disclosure.",
    schema: MemGetSchema,
  },
  mem_timeline: {
    description: "Get chronological context around an observation — all observations from the same session. Layer 2 of progressive disclosure.",
    schema: MemTimelineSchema,
  },
  mem_context: {
    description: "Get recent context from previous sessions for a project. Called automatically at session start.",
    schema: MemContextSchema,
  },
  mem_session_start: {
    description: "Register session start. Returns session_id + previous context injection. ALWAYS call this first.",
    schema: MemSessionStartSchema,
  },
  mem_session_end: {
    description: "Mark session completed. v0.3: schedules async consolidation for the session project.",
    schema: MemSessionEndSchema,
  },
  mem_session_summary: {
    description: "Save end-of-session summary (Goal/Discoveries/Accomplished/Next Steps/Files). Also saves as searchable observation.",
    schema: MemSessionSummarySchema,
  },
  mem_suggest_topic_key: {
    description: "Get a stable topic_key for an evolving topic before saving. Use the returned key in mem_save to enable upserts (same topic → updates existing memory).",
    schema: MemSuggestTopicKeySchema,
  },
  mem_judge: {
    description: "Record a verdict for a memory conflict. Soft-deletes the loser, persists 'supersedes' relation, cleans vector index.",
    schema: MemJudgeSchema,
  },
  mem_compare: {
    description: "Compare two observations with attributed similarity — shows which palace level (project/topic/content) explains the difference. Persists a 'related' relation.",
    schema: MemCompareSchema,
  },
  mem_related: {
    description: "Traverse the relation graph from an observation. Returns subgraph of connected observations filtered by decay strength.",
    schema: MemRelatedSchema,
  },
  mem_graph_expand: {
    description: "v0.4: Manual graph traversal from an observation. Returns subgraph of connected observations up to specified BFS depth.",
    schema: MemGraphExpandSchema,
  },
  mem_capture_passive: {
    description: "Extract and save learnings from agent output. No separate LLM call — the agent already processed the output.",
    schema: MemCapturePassiveSchema,
  },
  mem_current_project: {
    description: "Detect current project from cwd. Never errors — returns best guess. ALWAYS call at session start before mem_session_start.",
    schema: MemCurrentProjectSchema,
  },
  mem_stats: {
    description: "Memory system statistics — total observations, by type, by project, avg decay strength, embedder info.",
    schema: MemStatsSchema,
  },
  mem_doctor: {
    description: "Run read-only diagnostics — project detection health, store health, decay status, embedder phase.",
    schema: MemDoctorSchema,
  },
  mem_save_prompt: {
    description: "Save a user prompt for future context. Feed this before mem_save so the observation can capture the prompt that triggered the work.",
    schema: MemSavePromptSchema,
  },
  mem_merge_projects: {
    description: "Admin: merge project name variants into a canonical name. Useful when agents used different names for the same project.",
    schema: MemMergeProjectsSchema,
  },
  mem_resolve_uri: {
    description: "v0.7: Resolve a ginapse:// URI (obs/session/project/room/stats/health) to its entity. Stable addressing for everything the agent saved.",
    schema: MemResolveURISchema,
  },
  mem_room_overview: {
    description: "v0.7: Room-level L0 abstract / L1 overview for a project (OpenViking directory summaries). Omit room to list all rooms; pass room for its overview + observations with URIs.",
    schema: MemRoomOverviewSchema,
  },
  mem_search_planned: {
    description: "v0.7: Planned search (OpenViking 'search' vs 'find'): resolves the room from the query, searches room-scoped first, escalates to project-wide if too few hits. Returns the rounds it ran.",
    schema: MemSearchPlannedSchema,
  },
  mem_session_export: {
    description: "v0.7: Export a session as an inspectable Markdown document (OpenViking 'sessions become files'), addressed by ginapse://session/<id>.",
    schema: MemSessionExportSchema,
  },
} as const;

export type ToolName = keyof typeof TOOL_REGISTRY;
