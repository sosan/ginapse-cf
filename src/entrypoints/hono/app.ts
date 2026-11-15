// Hono app factory — creates the configured Hono instance for worker.ts and http-server.ts
// Auth middleware from auth-split-public-internal (archived 2026-06-30) is applied here.

import { Hono } from "hono";
import { cors } from "hono/cors";
import { etag } from "hono/etag";
import { createInternalApp } from "./internal";
import { createRestApp } from "./rest";
import { createMcpApp } from "./mcp";
import { getCore } from "./core";
import type { Env } from "../env";

export function createApp(env: Env, ctx: ExecutionContext): Hono {
  const app = new Hono();

  // Global middleware
  app.use("*", cors(), etag());

  // /internal/* — HMAC auth applied inside createInternalApp
  app.route("/internal", createInternalApp(env, ctx));

  // /api/* — bearer token auth applied inside createRestApp
  app.route("/api", createRestApp(env, ctx));

  // MCP — Durable Object routing (no auth; DO handles its own auth)
  app.route("/mcp", createMcpApp(env));

  // /health — no auth
  app.get("/health", (c) => c.json({ status: "ok", ts: Date.now() }));

  // Global safety net — any uncaught error returns the structured envelope
  app.onError((err, c) => {
    console.error("[hono/onError]", err);
    return c.json(
      {
        error: {
          code: "internal",
          message: "Internal server error",
          requestId: crypto.randomUUID(),
          ts: Date.now(),
        },
      },
      500,
    );
  });

  return app;
}
