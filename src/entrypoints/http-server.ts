import * as http from "http";
import { GinapseCore } from "../core/ginapse";
import { createMcpServer } from "../mcp/server";
import { SSEServerTransport } from "@modelcontextprotocol/sdk/server/sse";
import { tokenAuth, jsonError } from "./auth";

// ─────────────────────────────────────────────
// HttpServer — local and self-hosted entrypoint
//
// Exposes two surfaces on the same port:
//   REST: /api/*   — mirrors Ginapse original HTTP API (port 7437)
//   MCP:  /mcp     — SSE stream for remote agents
//         /mcp/message — POST endpoint for agent → server messages
//
// Usage:
//   npx ginapse-cf serve [port]
// ─────────────────────────────────────────────

export class HttpServer {
  static async start(
    core: GinapseCore,
    port = 7437,
    auth?: { token?: string; internalSecret?: string; publicHost?: string },
  ): Promise<void> {
    // Active SSE sessions: sessionId → transport
    const sessions = new Map<string, SSEServerTransport>();

    const server = http.createServer(async (req, res) => {
      const url = new URL(req.url ?? "/", `http://localhost:${port}`);
      const method = req.method ?? "GET";

      // ── CORS headers — agents may be on different origins ──────
      res.setHeader("Access-Control-Allow-Origin", "*");
      res.setHeader("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS");
      res.setHeader("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Session-Id, X-Mcp-Session-Id");

      if (method === "OPTIONS") {
        res.writeHead(204); res.end(); return;
      }

      try {
        // ── Health ────────────────────────────────────────────────
        if (url.pathname === "/health") {
          const stats = await core.mem_stats();
          return json(res, 200, { status: "ok", observations: stats.total_observations, ts: Date.now() });
        }

        // ── MCP SSE endpoint ──────────────────────────────────────
        if (method === "GET" && (url.pathname === "/mcp" || url.pathname === "/mcp/")) {
          const sessionId = req.headers["x-mcp-session-id"] as string
            ?? req.socket.remoteAddress
            ?? crypto.randomUUID();

          // Clean up stale session if exists
          if (sessions.has(sessionId)) {
            sessions.get(sessionId)!.close();
            sessions.delete(sessionId);
          }

          const mcpServer = createMcpServer(core);
          const transport = new SSEServerTransport("/mcp/message", res);

          sessions.set(sessionId, transport);

          req.on("close", () => {
            sessions.delete(sessionId);
            mcpServer.close().catch(() => { });
          });

          await mcpServer.connect(transport);
          // connect() blocks until transport closes
          return;
        }

        // ── MCP message POST ──────────────────────────────────────
        if (method === "POST" && url.pathname === "/mcp/message") {
          const sessionId = req.headers["x-session-id"] as string
            ?? req.headers["x-mcp-session-id"] as string;

          const transport = sessions.get(sessionId ?? "");
          if (!transport) {
            return json(res, 404, { error: "Session not found" });
          }

          const body = await readBody(req);
          await transport.handlePostMessage(req, res, JSON.parse(body));
          return;
        }

        // ── REST API — bearer token auth ─────────────────────────
        if (url.pathname.startsWith("/api/")) {
          const authError = await tokenAuth(auth?.token)(
            new Request(`http://localhost:${port}${req.url ?? "/"}`, {
              method,
              headers: req.headers as Record<string, string>,
            }),
          );
          if (authError) {
            res.writeHead(authError.status, { "Content-Type": "application/json" });
            res.end(await authError.text());
            return;
          }
          return handleRest(url, method, req, res, core);
        }

        json(res, 404, { error: "Not found" });

      } catch (err) {
        console.error("[http]", err);
        json(res, 500, { error: String(err) });
      }
    });

    await new Promise<void>((resolve, reject) => {
      server.listen(port, () => resolve());
      server.on("error", reject);
    });

    console.error(`[ginapse] HTTP server listening on http://localhost:${port}`);
    console.error(`[ginapse] MCP endpoint: http://localhost:${port}/mcp`);
    console.error(`[ginapse] REST API:     http://localhost:${port}/api/`);
  }
}

// ─────────────────────────────────────────────
// REST API — mirrors Ginapse original (port 7437)
// ─────────────────────────────────────────────

async function handleRest(
  url: URL,
  method: string,
  req: http.IncomingMessage,
  res: http.ServerResponse,
  core: GinapseCore,
): Promise<void> {
  const path = url.pathname.replace(/^\/api\//, "");

  const body = method !== "GET" ? JSON.parse(await readBody(req)) : {};

  // POST /api/save
  if (method === "POST" && path === "save")
    return json(res, 200, await core.mem_save(body));

  // POST /api/search
  if (method === "POST" && path === "search")
    return json(res, 200, await core.mem_search(body));

  // POST /api/update
  if (method === "POST" && path === "update")
    return json(res, 200, await core.mem_update(body));

  // GET /api/observations/:id
  if (method === "GET" && path.startsWith("observations/")) {
    const id = path.replace("observations/", "");
    const obs = await core.mem_get_observation(id);
    return obs ? json(res, 200, obs) : json(res, 404, { error: "Not found" });
  }

  // DELETE /api/observations/:id
  if (method === "DELETE" && path.startsWith("observations/")) {
    const id = path.replace("observations/", "");
    const hard = url.searchParams.get("hard") === "true";
    await core.mem_delete(id, hard);
    return json(res, 200, { ok: true });
  }

  // GET /api/timeline/:obsId
  if (method === "GET" && path.startsWith("timeline/"))
    return json(res, 200, await core.mem_timeline(path.replace("timeline/", "")));

  // GET /api/context/:project
  if (method === "GET" && path.startsWith("context/"))
    return json(res, 200, await core.mem_context(path.replace("context/", "")));

  // GET /api/related/:id
  if (method === "GET" && path.startsWith("related/"))
    return json(res, 200, await core.mem_related(path.replace("related/", "")));

  // POST /api/sessions/start
  if (method === "POST" && path === "sessions/start")
    return json(res, 200, await core.mem_session_start(body.project, body.agent));

  // POST /api/sessions/:id/end
  if (method === "POST" && path.match(/^sessions\/.+\/end$/)) {
    await core.mem_session_end(path.split("/")[1]);
    return json(res, 200, { ok: true });
  }

  // POST /api/sessions/summary
  if (method === "POST" && path === "sessions/summary")
    return json(res, 200, await core.mem_session_summary(body));

  // POST /api/judge
  if (method === "POST" && path === "judge") {
    await core.mem_judge(body);
    return json(res, 200, { ok: true });
  }

  // POST /api/compare
  if (method === "POST" && path === "compare")
    return json(res, 200, await core.mem_compare(body.id_a, body.id_b));

  // GET /api/stats
  if (method === "GET" && path === "stats")
    return json(res, 200, await core.mem_stats(url.searchParams.get("project") ?? undefined));

  // GET /api/doctor/:project
  if (method === "GET" && path.startsWith("doctor/"))
    return json(res, 200, await core.mem_doctor(path.replace("doctor/", "")));

  // GET /api/project?cwd=...
  if (method === "GET" && path === "project")
    return json(res, 200, await core.mem_current_project(url.searchParams.get("cwd") ?? process.cwd()));

  // POST /api/merge-projects
  if (method === "POST" && path === "merge-projects")
    return json(res, 200, await core.mem_merge_projects(body.variants, body.canonical));

  json(res, 404, { error: `Unknown endpoint: ${method} /api/${path}` });
}

// ─────────────────────────────────────────────
// Helpers
// ─────────────────────────────────────────────

function json(res: http.ServerResponse, status: number, data: unknown): void {
  const body = JSON.stringify(data, null, 2);
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(body);
}

function readBody(req: http.IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = [];
    req.on("data", chunk => chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk)));
    req.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")));
    req.on("error", reject);
  });
}
