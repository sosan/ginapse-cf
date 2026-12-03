import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import {
  CallToolRequestSchema,
  ListToolsRequestSchema,
  ListResourcesRequestSchema,
  ReadResourceRequestSchema,
  type Tool,
  type TextContent,
  type CallToolResult,
} from "@modelcontextprotocol/sdk/types.js";
import { z, ZodError } from "zod";
import { GinapseCore } from "../core/ginapse";
import { TOOL_REGISTRY, type ToolName } from "./tools";

// ─────────────────────────────────────────────
// MCP Server factory
// Creates and wires a fully configured MCP Server
// Transport is injected separately (stdio or SSE)
// ─────────────────────────────────────────────

export function createMcpServer(core: GinapseCore): Server {
  const server = new Server(
    { name: "ginapse", version: "0.1.0" },
    { capabilities: { tools: {}, resources: {} } },
  );

  // ── Tool listing ─────────────────────────────────────────────────

  server.setRequestHandler(ListToolsRequestSchema, async () => {
    const tools: Tool[] = Object.entries(TOOL_REGISTRY).map(([name, def]) => ({
      name,
      description: def.description,
      inputSchema: zodToJsonSchema(def.schema) as Tool["inputSchema"],
    }));
    return { tools };
  });

  // ── Tool dispatch ────────────────────────────────────────────────

  server.setRequestHandler(CallToolRequestSchema, async (request) => {
    const { name, arguments: args } = request.params;

    if (!(name in TOOL_REGISTRY)) {
      return errorResult(`Unknown tool: ${name}`);
    }

    const toolDef = TOOL_REGISTRY[name as ToolName];

    // Validate input with Zod
    let parsed: unknown;
    try {
      parsed = toolDef.schema.parse(args ?? {});
    } catch (err) {
      if (err instanceof ZodError) {
        // zod 4: ZodError.issues (array of { path, message, code, ... })
        const issues = (err as ZodError).issues ?? (err as any).errors ?? [];
        return errorResult(`Invalid input: ${issues.map((e: any) => `${(e.path ?? []).join(".")}: ${e.message}`).join(", ")}`);
      }
      return errorResult(String(err));
    }

    // Dispatch to GinapseCore
    try {
      const result = await dispatch(core, name as ToolName, parsed);
      return successResult(result);
    } catch (err) {
      console.error(`[mcp] ${name} failed:`, err);
      return errorResult(String(err));
    }
  });

  // ── Resources — expose memory stats and recent context ───────────

  server.setRequestHandler(ListResourcesRequestSchema, async () => ({
    resources: [
      {
        uri: "ginapse://stats",
        name: "Memory Statistics",
        description: "Current memory system statistics",
        mimeType: "application/json",
      },
      {
        uri: "ginapse://health",
        name: "System Health",
        description: "Operational health of the memory system",
        mimeType: "application/json",
      },
    ],
  }));

  server.setRequestHandler(ReadResourceRequestSchema, async (request) => {
    const { uri } = request.params;

    if (uri === "ginapse://stats") {
      const stats = await core.mem_stats();
      return {
        contents: [{
          uri,
          mimeType: "application/json",
          text: JSON.stringify(stats, null, 2),
        }],
      };
    }

    if (uri === "ginapse://health") {
      // Minimal health check — doesn't require a project
      const stats = await core.mem_stats();
      return {
        contents: [{
          uri,
          mimeType: "application/json",
          text: JSON.stringify({
            status: "ok",
            observations: stats.total_observations,
            embedder: stats.embedder,
            ts: Date.now(),
          }, null, 2),
        }],
      };
    }

    throw new Error(`Unknown resource: ${uri}`);
  });

  return server;
}

// ─────────────────────────────────────────────
// Tool dispatch — maps tool name → core method
// ─────────────────────────────────────────────

async function dispatch(core: GinapseCore, name: ToolName, args: unknown): Promise<unknown> {
  const a = args as Record<string, unknown>;

  switch (name) {
    // ── Write ────────────────────────────────
    case "mem_save":
      return core.mem_save(a as any);

    case "mem_update":
      return core.mem_update(a as any);

    case "mem_delete":
      return core.mem_delete(a.id as string, a.hard as boolean);

    // ── Read — progressive disclosure ────────
    case "mem_search":
      return core.mem_search(a as any);

    case "mem_get_observation":
      return core.mem_get_observation(a.id as string);

    case "mem_timeline":
      return core.mem_timeline(a.observation_id as string);

    case "mem_context":
      return core.mem_context(a.project as string, a.limit as number | undefined);

    // ── Session lifecycle ────────────────────
    case "mem_session_start":
      return core.mem_session_start(a.project as string, a.agent as string | undefined);

    case "mem_session_end":
      await core.mem_session_end(a.session_id as string);
      return { ok: true };

    case "mem_session_summary":
      return core.mem_session_summary(a as any);

    // ── Topic & hygiene ──────────────────────
    case "mem_suggest_topic_key":
      return {
        topic_key: await core.mem_suggest_topic_key(a.type as any, a.title as string),
      };

    // ── Conflict resolution ──────────────────
    case "mem_judge":
      await core.mem_judge(a as any);
      return { ok: true };

    case "mem_compare":
      return core.mem_compare(a.id_a as string, a.id_b as string);

    // ── Graph traversal ──────────────────────
    case "mem_related":
      return core.mem_related(a.id as string, {
        maxDepth: a.max_depth as number,
        minStrength: a.min_strength as number,
      });

    // ── Passive capture ──────────────────────
    case "mem_capture_passive":
      return core.mem_capture_passive(a as any);

    // ── Project detection ────────────────────
    case "mem_current_project":
      return core.mem_current_project(a.cwd as string);

    // ── Observability ────────────────────────
    case "mem_stats":
      return core.mem_stats(a.project as string | undefined);

    case "mem_doctor":
      return core.mem_doctor(a.project as string);

    // ── Admin ────────────────────────────────
    case "mem_save_prompt":
      // Stores prompt context for the current session — used by subsequent mem_save calls
      // Core stores it via a dedicated session update
      await (core as any).mem_save_prompt?.(a as any)
        ?? core.mem_save({
          title: "Prompt context",
          type: "discovery",
          content: a.prompt_context as string,
          project: a.project as string,
          session_id: a.session_id as string,
          capture_prompt: false,
        });
      return { ok: true };

    case "mem_merge_projects":
      return core.mem_merge_projects(a.variants as string[], a.canonical as string);

    // ── v0.7 — ginapse:// URIs + OpenViking-inspired navigation ──
    case "mem_resolve_uri":
      return core.mem_resolve_uri(a.uri as string);

    case "mem_room_overview":
      return core.mem_room_overview({
        project: a.project as string,
        room: a.room as string | undefined,
        detail: a.detail as "L0" | "L1" | "L2" | undefined,
      });

    case "mem_search_planned":
      return core.mem_search_planned(a as any);

    case "mem_session_export":
      return core.mem_session_export(a.session_id as string);

    // ── v0.3 — Episodic Memory ─────────────────
    case "mem_beliefs":
      return core.mem_beliefs(a.project as string, a.min_confidence as number | undefined);

    case "mem_belief_get":
      return core.mem_belief_get(a.id as string);

    case "mem_consolidate":
      return core.mem_consolidate(a.project as string, a.since as number | undefined);

    default:
      throw new Error(`Unhandled tool: ${name}`);
  }
}

// ─────────────────────────────────────────────
// Response helpers
// ─────────────────────────────────────────────

function successResult(data: unknown): CallToolResult {
  const text = typeof data === "string"
    ? data
    : JSON.stringify(data, null, 2);

  return {
    content: [{ type: "text", text } satisfies TextContent],
    isError: false,
  };
}

function errorResult(message: string): CallToolResult {
  return {
    content: [{ type: "text", text: `Error: ${message}` } satisfies TextContent],
    isError: true,
  };
}

// ─────────────────────────────────────────────
// Zod → JSON Schema (minimal, covers our use cases)
// Avoids the zod-to-json-schema package dep
// ─────────────────────────────────────────────

function zodToJsonSchema(schema: z.ZodTypeAny): object {
  return zodTypeToJsonSchema(schema);
}

function zodTypeToJsonSchema(schema: z.ZodTypeAny): Record<string, unknown> {
  if (schema instanceof z.ZodObject) {
    const properties: Record<string, unknown> = {};
    const required: string[] = [];

    for (const [key, value] of Object.entries(schema.shape as Record<string, z.ZodTypeAny>)) {
      properties[key] = zodTypeToJsonSchema(value);
      if (!(value instanceof z.ZodOptional) && !(value instanceof z.ZodDefault)) {
        required.push(key);
      }
    }

    return {
      type: "object",
      properties,
      ...(required.length ? { required } : {}),
    };
  }

  if (schema instanceof z.ZodOptional || schema instanceof z.ZodDefault) {
    return zodTypeToJsonSchema((schema as any)._def.innerType ?? (schema as any)._def.schema);
  }

  if (schema instanceof z.ZodString) {
    const result: Record<string, unknown> = { type: "string" };
    const desc = (schema as any)._def.description;
    if (desc) result.description = desc;
    return result;
  }

  if (schema instanceof z.ZodNumber) {
    return { type: "number" };
  }

  if (schema instanceof z.ZodBoolean) {
    return { type: "boolean" };
  }

  if (schema instanceof z.ZodEnum) {
    return { type: "string", enum: (schema as any)._def.values };
  }

  if (schema instanceof z.ZodArray) {
    return {
      type: "array",
      items: zodTypeToJsonSchema((schema as any)._def.type),
    };
  }

  if (schema instanceof z.ZodUnion) {
    return { oneOf: (schema as any)._def.options.map(zodTypeToJsonSchema) };
  }

  // Fallback
  return { type: "string" };
}
