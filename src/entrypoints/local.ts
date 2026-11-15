#!/usr/bin/env node
// ─────────────────────────────────────────────
// Local entrypoint — MCP stdio + HTTP + CLI
// Same wire protocol as Ginapse original
// Run: npx ginapse-cf mcp
// ─────────────────────────────────────────────

import * as path from "path";
import * as os from "os";
import * as fs from "fs";
import { GinapseCore } from "../core/ginapse";
import { SQLiteStore } from "../adapters/local/SQLiteStore";
import { LanceDBStore } from "../adapters/local/LanceDBStore";
import { OllamaEmbedder } from "../adapters/local/OllamaEmbedder";
import { AsyncScheduler } from "../adapters/local/AsyncScheduler";
import { InMemoryWorkingMemory } from "../adapters/local/InMemoryWorkingMemory";
import { StdioMcpServer } from "./mcp-stdio";
import { detectProjectName } from "../core/utils";

const DB_PATH = path.join(os.homedir(), ".ginapse", "ginapse.db");
const SCHEMA = fs.readFileSync(
  path.join(new URL(".", import.meta.url).pathname, "../../migrations/001_init.sql"),
  "utf8",
);
const LANCE_DIR = path.join(os.homedir(), ".ginapse", "vectors");

fs.mkdirSync(path.dirname(DB_PATH), { recursive: true });
fs.mkdirSync(LANCE_DIR, { recursive: true });

// ─────────────────────────────────────────────
// Build local adapters — returns both core and
// raw adapters (needed for eval command)
// ─────────────────────────────────────────────

async function buildLocal() {
  const store = new SQLiteStore(DB_PATH, SCHEMA);
  const vectors = new LanceDBStore(LANCE_DIR);
  const stats = await store.stats();

  const jsonVecUrl = process.env.JSONVEC_URL;
  const phase = stats.total_observations < 500 ? 1
    : jsonVecUrl ? 2
      : 1;

  const embedder = new OllamaEmbedder({
    model: "nomic-embed-text",
    phase: phase as 1 | 2 | 3,
    jsonVecUrl,
  });

  console.error(`[ginapse] Phase ${phase} embedder: ${embedder.modelId()}`);

  const workingMemory = new InMemoryWorkingMemory();
  const core = new GinapseCore(store, vectors, embedder, new AsyncScheduler(), workingMemory);
  return { core, store, vectors, embedder };
}

// ─────────────────────────────────────────────
// CLI dispatch
// ─────────────────────────────────────────────

async function main() {
  const [, , cmd = "mcp", ...args] = process.argv;

  const { core, store, vectors, embedder } = await buildLocal();

  switch (cmd) {

    // ── MCP stdio server (primary use case) ──
    case "mcp":
      await StdioMcpServer.start(core);
      break;

    // ── HTTP server (for remote agents) ──────
    case "serve": {
      const port = parseInt(args[0] ?? "7437", 10);
      const { HttpServer } = await import("./http-server.js");
      await HttpServer.start(core, port);
      break;
    }

    // ── CLI shortcuts ─────────────────────────
    case "search": {
      const results = await core.mem_searchFlat({ query: args.join(" ") });
      if (results.length === 0) {
        console.log("No results.");
        break;
      }
      for (const r of results) {
        const age = Math.round((Date.now() - r.created_at) / 86_400_000);
        console.log(`[${r.type}] ${r.title}  (strength: ${r.strength.toFixed(2)}, ${age}d ago)`);
        console.log(`  ${r.excerpt}`);
        console.log(`  id: ${r.id}`);
        console.log();
      }
      break;
    }

    case "save": {
      const [title, ...rest] = args;
      if (!title) { console.error("Usage: ginapse-cf save <title> <content>"); process.exit(1); }
      const project = process.env.ENGRAM_PROJECT ?? await detectProject();
      const session_id = "cli";
      const result = await core.mem_save({
        title,
        type: "discovery",
        content: rest.join(" ") || title,
        project,
        session_id,
      });
      console.log(`${result.status}: ${result.id}`);
      break;
    }

    case "stats": {
      const project = args[0];
      const stats = await core.mem_stats(project);
      console.log(JSON.stringify(stats, null, 2));
      break;
    }

    case "decay": {
      const result = await core.runDecayJob();
      console.log(`Decay: updated=${result.updated} archived=${result.archived}`);
      break;
    }

    case "doctor": {
      const project = args[0] ?? await detectProject();
      const result = await core.mem_doctor(project);
      const icon = result.status === "healthy" ? "✓" : "⚠";
      console.log(`${icon} ${result.status}  (${result.stats.total_observations} observations)`);
      for (const issue of result.issues) console.log(`  ⚠ ${issue}`);
      console.log(`Avg strength: ${result.stats.avg_strength.toFixed(2)}`);
      console.log(`Embedder:     ${result.embedder}`);
      break;
    }

    case "timeline": {
      const [obsId] = args;
      if (!obsId) { console.error("Usage: ginapse-cf timeline <obs_id>"); process.exit(1); }
      const results = await core.mem_timeline(obsId);
      for (const r of results) {
        const marker = r.id === obsId ? "▶" : " ";
        console.log(`${marker} [${r.type}] ${r.title}`);
        console.log(`  ${r.excerpt}`);
      }
      break;
    }

    case "context": {
      const project = args[0] ?? await detectProject();
      const results = await core.mem_context(project, 10);
      for (const r of results) {
        console.log(`[${r.type}] ${r.title}`);
        console.log(`  ${r.excerpt}`);
      }
      break;
    }

    // ── Eval — measures retrieval quality ─────
    case "eval": {
      const { runEvalCLI } = await import("../eval/index");
      const {
        makeFTS5Strategy,
        makeSemanticStrategy,
        makeHybridV4Strategy,
      } = await import("../core/hybrid/index");

      const project = args[0];
      const strategies = {
        "fts5_only": makeFTS5Strategy(store),
        "semantic": makeSemanticStrategy(vectors, embedder),
        "hybrid_v4": makeHybridV4Strategy(store, vectors, embedder),
      };

      await runEvalCLI(store, strategies, embedder.modelId(), project);
      break;
    }

    // ── Sync shortcuts ────────────────────────
    case "sync": {
      const { default: syncMain } = await import("../sync/cli.ts" as any);
      await syncMain?.();
      break;
    }

    default:
      console.error("Usage: ginapse-cf <command>");
      console.error("Commands:");
      console.error("  mcp            Start MCP stdio server (default)");
      console.error("  serve [port]   Start HTTP API server");
      console.error("  search <query> Search memories");
      console.error("  save <title> <content>");
      console.error("  stats [project]");
      console.error("  decay          Run decay job");
      console.error("  doctor [project]");
      console.error("  timeline <obs_id>");
      console.error("  context [project]");
      console.error("  eval [project] Measure retrieval quality");
      console.error("  sync           Bidirectional cloud sync");
      process.exit(1);
  }
}

async function detectProject(): Promise<string> {
  return detectProjectName(process.cwd());
}

main().catch(err => { console.error(err); process.exit(1); });
