// ─────────────────────────────────────────────
// Cloudflare Worker environment bindings
// Shared by worker.ts and mcp-do.ts to avoid circular imports.
//
// NOTE: `pnpm exec wrangler types` generates worker-configuration.d.ts with
// the platform bindings (DB, Vectorize, AI, MCP_SESSIONS). This file adds
// application secrets (GINAPSE_TOKEN, etc.) that live outside wrangler.toml
// and are set via `wrangler secret put`. Keep this file in sync with
// the bindings declared in wrangler.toml.
// ─────────────────────────────────────────────

import type { McpSession } from "./mcp-do";

export interface Env {
  // D1 — relational + FTS5
  DB: D1Database;

  // Vectorize — 4 palace-level indexes
  VEC_ROOT: VectorizeIndex;
  VEC_WING: VectorizeIndex;
  VEC_ROOM: VectorizeIndex;
  VEC_DRAWER: VectorizeIndex;

  // Workers AI — embeddings
  AI: Ai;

  // Durable Object namespace — one instance per connected agent
  MCP_SESSIONS: DurableObjectNamespace<McpSession>;

  // Optional: json2vec LitServe endpoint (Phase 2/3)
  JSONVEC_URL?: string;

  // Bearer token auth — set via: wrangler secret put GINAPSE_TOKEN
  GINAPSE_TOKEN?: string;

  // HMAC secret for /internal/* routes — set via: wrangler secret put GINAPSE_INTERNAL_HMAC
  GINAPSE_INTERNAL_HMAC?: string;

  // Previous HMAC secret — set during rotation for zero-downtime cutover.
  // When set, /internal/* signatures valid against EITHER this or the current
  // secret are accepted. Clear once all callers migrate to the new secret.
  // Set via: wrangler secret put GINAPSE_INTERNAL_HMAC_PREVIOUS
  GINAPSE_INTERNAL_HMAC_PREVIOUS?: string;

  // Public hostname for Host-header defense-in-depth — set in wrangler.toml [vars]
  WRANGLER_PUBLIC_HOST?: string;
}
