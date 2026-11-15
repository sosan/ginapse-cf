// REST API sub-app — mounted at /api/* via app.route("/api", createRestApp(env, ctx))
// Auth middleware (tokenAuth) is applied at the sub-app level so it intercepts before handlers.

import { Hono } from "hono";
import { getCore } from "./core";
import type { ObsType } from "../../core/types";
import { tokenAuth } from "./auth";
import type { Env } from "../env";

function seg(path: string, i: number): string {
  return path.split("/")[i] ?? "";
}

export function createRestApp(env: Env, ctx: ExecutionContext): Hono {
  const app = new Hono();

  // Bearer token auth — intercepts all /api/* requests before handlers
  app.use("/*", tokenAuth(env.GINAPSE_TOKEN));

  // POST /api/save
  app.post("/save", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_save(await c.req.json()));
  });

  // POST /api/search
  app.post("/search", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_search(await c.req.json()));
  });

  // POST /api/update
  app.post("/update", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_update(await c.req.json()));
  });

  // GET /api/observations/:id
  app.get("/observations/:id", async (c) => {
    const core = getCore(env, ctx);
    const obs = await core.mem_get_observation(c.req.param("id"));
    if (!obs) return c.json({ error: "Not found" }, 404);
    return c.json(obs);
  });

  // DELETE /api/observations/:id
  app.delete("/observations/:id", async (c) => {
    const core = getCore(env, ctx);
    const hard = c.req.query("hard") === "true";
    await core.mem_delete(c.req.param("id"), hard);
    return c.json({ ok: true });
  });

  // GET /api/timeline/:sessionId
  app.get("/timeline/:id", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_timeline(c.req.param("id")));
  });

  // GET /api/context/:project
  app.get("/context/:project", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_context(c.req.param("project")));
  });

  // GET /api/related/:id
  app.get("/related/:id", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_related(c.req.param("id")));
  });

  // POST /api/sessions/start
  app.post("/sessions/start", async (c) => {
    const { project, agent } = await c.req.json<{ project: string; agent?: string }>();
    const core = getCore(env, ctx);
    return c.json(await core.mem_session_start(project, agent));
  });

  // POST /api/sessions/:id/end
  app.post("/sessions/:id/end", async (c) => {
    const core = getCore(env, ctx);
    await core.mem_session_end(c.req.param("id"));
    return c.json({ ok: true });
  });

  // POST /api/sessions/summary
  app.post("/sessions/summary", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_session_summary(await c.req.json()));
  });

  // POST /api/judge
  app.post("/judge", async (c) => {
    const core = getCore(env, ctx);
    await core.mem_judge(await c.req.json());
    return c.json({ ok: true });
  });

  // POST /api/compare
  app.post("/compare", async (c) => {
    const { id_a, id_b } = await c.req.json<{ id_a: string; id_b: string }>();
    const core = getCore(env, ctx);
    return c.json(await core.mem_compare(id_a, id_b));
  });

  // GET /api/stats
  app.get("/stats", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_stats(c.req.query("project") ?? undefined));
  });

  // GET /api/doctor/:project
  app.get("/doctor/:project", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_doctor(c.req.param("project")));
  });

  // GET /api/project?cwd=...
  app.get("/project", async (c) => {
    const core = getCore(env, ctx);
    return c.json(await core.mem_current_project(c.req.query("cwd") ?? "/"));
  });

  // POST /api/suggest-topic-key
  app.post("/suggest-topic-key", async (c) => {
    const body = await c.req.json<{ type: unknown; title: string }>();
    const core = getCore(env, ctx);
    const type = body.type as ObsType;
    return c.json({ topic_key: await core.mem_suggest_topic_key(type, body.title) });
  });

  // POST /api/merge-projects
  app.post("/merge-projects", async (c) => {
    const { variants, canonical } = await c.req.json<{ variants: string[]; canonical: string }>();
    const core = getCore(env, ctx);
    return c.json(await core.mem_merge_projects(variants, canonical));
  });

  // GET /api/sync/manifest — token auth inherited from sub-app middleware
  app.get("/sync/manifest", async (c) => {
    const core = getCore(env, ctx);
    const stats = await core.mem_stats();
    return c.json({ obs_count: stats.total_observations });
  });

  return app;
}
