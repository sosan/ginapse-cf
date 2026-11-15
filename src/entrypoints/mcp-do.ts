import { DurableObject } from "cloudflare:workers";
import { createMcpServer } from "../mcp/server";
import { GinapseCore } from "../core/ginapse";
import { D1Store } from "../adapters/cloudflare/D1Store";
import { VectorizeStore } from "../adapters/cloudflare/VectorizeStore";
import { WorkersAIEmbedder } from "../adapters/cloudflare/WorkersAIEmbedder";
import { WaitUntilScheduler } from "../adapters/cloudflare/WaitUntilScheduler";
import { DurableObjectWorkingMemory } from "../adapters/cloudflare/DurableObjectWorkingMemory";
import { WebStandardStreamableHTTPServerTransport } from "@modelcontextprotocol/sdk/server/webStandardStreamableHttp.js";

import type { Env } from "./env";

// ─────────────────────────────────────────────
// McpSession — Durable Object
//
// One DO instance per connected agent session. Provides:
//   - Stable per-session state across requests (IWorkingMemory via DO storage)
//   - Isolated MCP server per agent connection
//   - Automatic cleanup when session ends
//
// Transport: Streamable HTTP (web-standard), served by the SDK's
// WebStandardStreamableHTTPServerTransport. Runs natively on Cloudflare
// Workers with no Node http.ServerResponse shim. The Durable Object is
// the session-state container; the transport is stateless per request and
// the session id is managed by the transport itself.
//
// Routing in worker.ts / hono/mcp.ts:
//   app.all("/mcp", c => getMcpSessionStub(c.req.raw, env).fetch(c.req.raw))
// ─────────────────────────────────────────────

export class McpSession extends DurableObject<Env> {
  private core: GinapseCore | null = null;
  private server: ReturnType<typeof createMcpServer> | null = null;
  private transport: WebStandardStreamableHTTPServerTransport | null = null;

  // Build the core lazily on first request (DO env bindings available here).
  private buildCore(): GinapseCore {
    if (this.core) return this.core;
    this.core = new GinapseCore(
      new D1Store(this.env.DB),
      new VectorizeStore({
        root: this.env.VEC_ROOT,
        wing: this.env.VEC_WING,
        room: this.env.VEC_ROOM,
        drawer: this.env.VEC_DRAWER,
      }),
      new WorkersAIEmbedder(this.env.AI, this.env.JSONVEC_URL),
      // DOs don't have ctx.waitUntil — use fire-and-forget scheduler
      { schedule: (fn: () => Promise<void>) => { fn().catch(console.error); } },
      // Working memory scoped to this DO/session (uses DO storage)
      new DurableObjectWorkingMemory(this.ctx.storage),
    );
    return this.core;
  }

  // Connect the MCP server to a fresh web-standard Streamable HTTP transport.
  private async ensureServer(): Promise<WebStandardStreamableHTTPServerTransport> {
    if (this.transport) return this.transport;

    const core = this.buildCore();
    this.server = createMcpServer(core);
    this.transport = new WebStandardStreamableHTTPServerTransport({
      sessionIdGenerator: () => crypto.randomUUID(),
    });
    await this.server.connect(this.transport);
    return this.transport;
  }

  // Called by the Worker for every request to this DO.
  async fetch(request: Request): Promise<Response> {
    const method = request.method;
    if (method !== "GET" && method !== "POST" && method !== "DELETE") {
      return new Response("Method not allowed", { status: 405 });
    }

    const transport = await this.ensureServer();
    return transport.handleRequest(request);
  }
}

// ─────────────────────────────────────────────
// Worker-side routing helper
// Gets or creates a McpSession DO stub per agent
// ─────────────────────────────────────────────

export function getMcpSessionStub(
  request: Request,
  env: Env,
): DurableObjectStub<McpSession> {
  // Session ID from header (agent sets it) or generate from IP
  // Agent reconnects with same ID → same DO instance → same session state
  const sessionId = request.headers.get("X-Mcp-Session-Id")
    ?? request.headers.get("CF-Connecting-IP")
    ?? "default";

  const id = env.MCP_SESSIONS.idFromName(sessionId);
  return env.MCP_SESSIONS.get(id) as DurableObjectStub<McpSession>;
}
