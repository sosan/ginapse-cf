import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio";
import { createMcpServer } from "../mcp/server";
import { TOOL_REGISTRY } from "../mcp/tools";
import type { GinapseCore } from "../core/ginapse";

// ─────────────────────────────────────────────
// StdioMcpServer
// Runs the MCP server over stdin/stdout.
// Same wire protocol as Ginapse original (go binary).
// Agent adds to .mcp.json as a command:
//
//   {
//     "mcpServers": {
//       "ginapse": {
//         "command": "npx",
//         "args": ["ginapse-cf", "mcp"]
//       }
//     }
//   }
// ─────────────────────────────────────────────

export class StdioMcpServer {
  static async start(core: GinapseCore): Promise<void> {
    const server = createMcpServer(core);
    const transport = new StdioServerTransport();

    // Graceful shutdown on SIGINT/SIGTERM
    const shutdown = async (signal: string) => {
      console.error(`\n[ginapse/mcp] received ${signal}, shutting down...`);
      await server.close();
      process.exit(0);
    };

    process.on("SIGINT", () => shutdown("SIGINT"));
    process.on("SIGTERM", () => shutdown("SIGTERM"));

    // Log to stderr — stdout is reserved for MCP JSON-RPC
    console.error("[ginapse/mcp] stdio server ready");
    console.error(`[ginapse/mcp] tools: ${Object.keys(await listTools(server)).join(", ")}`);

    await server.connect(transport);
    // server.connect resolves when the transport closes
  }
}

// ─────────────────────────────────────────────
// Startup diagnostics — lists registered tools
// ─────────────────────────────────────────────

async function listTools(_server: ReturnType<typeof createMcpServer>): Promise<Record<string, boolean>> {
  return Object.fromEntries(Object.keys(TOOL_REGISTRY).map(k => [k, true]));
}
