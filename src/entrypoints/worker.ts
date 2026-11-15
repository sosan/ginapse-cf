import { createApp } from "./hono/app";
import { getCore } from "./hono/core";
import { McpSession } from "./mcp-do";
import type { Env } from "./env";

// Re-export so wrangler can find them
export { McpSession };
export type { Env };

// ─────────────────────────────────────────────
// Worker entrypoint — Hono routes all HTTP requests
// cron/scheduled is unchanged (no routing needed)
// ─────────────────────────────────────────────

export default {
  async fetch(request: Request, env: Env, ctx: ExecutionContext): Promise<Response> {
    return createApp(env, ctx).fetch(request, env, ctx);
  },

  // Cron: decay job — 3am UTC daily (set in wrangler.toml)
  async scheduled(_event: ScheduledController, env: Env, _ctx: ExecutionContext): Promise<void> {
    const result = await getCore(env, _ctx).runDecayJob();
    console.log(`[decay] updated=${result.updated} archived=${result.archived}`);
  },
} satisfies ExportedHandler<Env>;