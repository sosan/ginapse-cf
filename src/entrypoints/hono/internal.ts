// Internal RPC sub-app — mounted at /internal/* via app.route("/internal", createInternalApp(env, ctx))
// Auth middleware (requireInternalBinding) is applied at the sub-app level so it intercepts before handlers.

import { Hono } from "hono";
import { getCore } from "./core";
import { jsonError, requireInternalBinding } from "./auth";
import type { Env } from "../env";

// Best-effort per-isolate rate limit for keep-alive. Keyed by session_id →
// unix ms of the last accepted call. Not globally exact (isolates are separate),
// but eliminates the realistic single-client spam case at zero added latency.
const KEEP_ALIVE_WINDOW_MS = 60_000;
const lastKeepAlive = new Map<string, number>();

export function createInternalApp(env: Env, ctx: ExecutionContext): Hono {
  const app = new Hono();

  // HMAC auth — intercepts all /internal/* requests before handlers
  app.use("/*", requireInternalBinding(
    env.GINAPSE_INTERNAL_HMAC,
    env.WRANGLER_PUBLIC_HOST,
    env.GINAPSE_INTERNAL_HMAC_PREVIOUS,
  ));

  // GET /internal/mem/context?project=&limit=
  app.get("/mem/context", async (c) => {
    const project = c.req.query("project");
    const limit = parseInt(c.req.query("limit") ?? "20", 10);
    if (!project) return jsonError("project_required", "project is required", 400);
    const core = getCore(env, ctx);
    const obs = await core.mem_context(project, limit);
    return c.json(obs.map(o => ({
      id: o.id, title: o.title, type: o.type,
      room: o.room, excerpt: o.excerpt, created_at: o.created_at,
    })));
  });

  // POST /internal/mem/session/start
  app.post("/mem/session/start", async (c) => {
    const body = await c.req.json<{ project: string; agent?: string }>();
    if (!body.project) return jsonError("project_required", "project is required", 400);
    const core = getCore(env, ctx);
    return c.json(await core.mem_session_start(body.project, body.agent));
  });

  // POST /internal/mem/session/end
  app.post("/mem/session/end", async (c) => {
    const body = await c.req.json<{ session_id: string }>();
    if (!body.session_id) return jsonError("session_required", "session_id is required", 400);
    const core = getCore(env, ctx);
    await core.mem_session_end(body.session_id);
    return c.json({ ok: true });
  });

  // POST /internal/mem/session/keep-alive
  app.post("/mem/session/keep-alive", async (c) => {
    let body: { session_id?: string };
    try {
      body = await c.req.json();
    } catch {
      return jsonError("invalid_body", "Malformed JSON body", 400);
    }
    if (!body.session_id || typeof body.session_id !== "string") {
      return jsonError("session_required", "session_id is required and must be a string", 400);
    }

    // Rate limit: max 1 accepted call per session_id per window (best-effort, per isolate).
    // A call within the window is rejected WITHOUT touching last_activity.
    const now = Date.now();
    const last = lastKeepAlive.get(body.session_id);
    if (last !== undefined && now - last < KEEP_ALIVE_WINDOW_MS) {
      return jsonError("rate_limited", "keep-alive rate limit exceeded", 429);
    }

    const core = getCore(env, ctx);
    const result = await core.mem_session_keep_alive(body.session_id);
    if (!result) return jsonError("session_not_found", "Session not found", 404);

    // Record only accepted calls
    lastKeepAlive.set(body.session_id, now);
    return c.json({ ok: true, expires_at: result.expires_at });
  });

  // GET /internal/mem/health
  app.get("/mem/health", (c) => c.json({ status: "ok", ts: Date.now() }));

  return app;
}
