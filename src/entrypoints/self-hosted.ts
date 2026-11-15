#!/usr/bin/env node
// ─────────────────────────────────────────────
// Self-hosted entrypoint
// Postgres + Qdrant + Ollama/json2vec
//
// Usage:
//   DATABASE_URL=postgres://... QDRANT_URL=http://... \
//   npx ginapse-cf self-hosted [port]
// ─────────────────────────────────────────────

import { GinapseCore } from "../core/ginapse";
import { PostgresStore } from "../adapters/self-hosted/PostgresStore";
import { QdrantStore } from "../adapters/self-hosted/QdrantStore";
import { OllamaEmbedder } from "../adapters/local/OllamaEmbedder";
import { AsyncScheduler } from "../adapters/local/AsyncScheduler";
import { RedisWorkingMemory } from "../adapters/self-hosted/RedisWorkingMemory";
import { InMemoryWorkingMemory } from "../adapters/local/InMemoryWorkingMemory";
import { HttpServer } from "./http-server";

async function main() {
  const databaseUrl = process.env.DATABASE_URL;
  const qdrantUrl = process.env.QDRANT_URL ?? "http://localhost:6333";
  const ollamaUrl = process.env.OLLAMA_URL ?? "http://localhost:11434";
  const jsonVecUrl = process.env.JSONVEC_URL;
  const port = parseInt(process.env.PORT ?? process.argv[2] ?? "7437", 10);

  if (!databaseUrl) {
    console.error("[ginapse] DATABASE_URL is required");
    process.exit(1);
  }

  // pg client — dynamic import so it's optional in local mode
  const { Client } = await import("pg");
  const pgClient = new Client({ connectionString: databaseUrl });
  await pgClient.connect();
  console.error("[ginapse] Postgres connected");

  const store = new PostgresStore({
    query: (sql, params) => pgClient.query(sql, params).then(r => ({ rows: r.rows as any })),
  });

  const vectors = new QdrantStore(qdrantUrl);

  const stats = await store.stats();
  const phase = stats.total_observations < 500 ? 1
    : jsonVecUrl ? 2
      : 1;

  const embedder = new OllamaEmbedder({
    model: "nomic-embed-text",
    phase: phase as 1 | 2 | 3,
    baseUrl: ollamaUrl,
    jsonVecUrl,
  });

  const redisUrl = process.env.REDIS_URL;
  let workingMemory;
  if (redisUrl) {
    const rwm = new RedisWorkingMemory({ url: redisUrl });
    await (rwm as any).connect();
    workingMemory = rwm;
    console.error(`[ginapse] Redis working memory: ${redisUrl}`);
  } else {
    workingMemory = new InMemoryWorkingMemory();
    console.error("[ginapse] Working memory: in-memory (set REDIS_URL for persistence)");
  }

  const core = new GinapseCore(store, vectors, embedder, new AsyncScheduler(), workingMemory);

  console.error(`[ginapse] Phase ${phase} embedder: ${embedder.modelId()}`);

  await HttpServer.start(core, port);

  // Graceful shutdown
  process.on("SIGINT", async () => { await pgClient.end(); process.exit(0); });
  process.on("SIGTERM", async () => { await pgClient.end(); process.exit(0); });
}

main().catch(err => { console.error(err); process.exit(1); });
