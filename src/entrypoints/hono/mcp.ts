// MCP routes — single Streamable HTTP endpoint at /mcp
// Delegates to Durable Objects via getMcpSessionStub (unchanged from worker.ts)

import { Hono } from "hono";
import { getMcpSessionStub } from "../mcp-do";
import type { Env } from "../env";

export function createMcpApp(env: Env): Hono {
  const app = new Hono();

  // Streamable HTTP: GET (SSE stream), POST (JSON-RPC), DELETE (session close).
  // All methods hit the same Durable Object instance for this session.
  app.all("/", async (c) => {
    const stub = getMcpSessionStub(c.req.raw, env);
    return stub.fetch(c.req.raw) as unknown as Response;
  });

  return app;
}