#!/usr/bin/env node
// ─────────────────────────────────────────────
// ClickHouse self-hosted entrypoint
// Replaces Postgres + Qdrant with a single system
//
// Usage:
//   CLICKHOUSE_URL=http://localhost:8123 \
//   CLICKHOUSE_DB=ginapse \
//   CLICKHOUSE_USER=default \
//   CLICKHOUSE_PASSWORD=secret \
//   npx ginapse-cf clickhouse [port]
// ─────────────────────────────────────────────

import { GinapseCore } from "../core/ginapse";
import { ClickHouseStore } from "../adapters/self-hosted/ClickHouseStore";
import { OllamaEmbedder } from "../adapters/local/OllamaEmbedder";
import { AsyncScheduler } from "../adapters/local/AsyncScheduler";
import { RedisWorkingMemory } from "../adapters/self-hosted/RedisWorkingMemory";
import { InMemoryWorkingMemory } from "../adapters/local/InMemoryWorkingMemory";
import { HttpServer } from "./http-server";

async function main() {
  const chUrl = process.env.CLICKHOUSE_URL ?? "http://localhost:8123";
  const chDb = process.env.CLICKHOUSE_DB ?? "default";
  const chUser = process.env.CLICKHOUSE_USER ?? "default";
  const chPassword = process.env.CLICKHOUSE_PASSWORD ?? "";
  const ollamaUrl = process.env.OLLAMA_URL ?? "http://localhost:11434";
  const jsonVecUrl = process.env.JSONVEC_URL;
  const port = parseInt(process.env.PORT ?? process.argv[2] ?? "7437", 10);

  // ClickHouseStore implements both IStore and IVectorStore
  const ch = new ClickHouseStore(chUrl, chDb, chUser, chPassword);

  const stats = await ch.stats();
  const phase = stats.total_observations < 500 ? 1
    : jsonVecUrl ? 2
      : 1;

  const embedder = new OllamaEmbedder({
    model: "nomic-embed-text",
    phase: phase as 1 | 2 | 3,
    baseUrl: ollamaUrl,
    jsonVecUrl,
  });

  // Pass ch as BOTH store and vectors — same instance, different interfaces
  const redisUrl = process.env.REDIS_URL;
  let workingMemory;
  if (redisUrl) {
    const rwm = new RedisWorkingMemory({ url: redisUrl });
    await (rwm as any).connect();
    workingMemory = rwm;
  } else {
    workingMemory = new InMemoryWorkingMemory();
  }

  const core = new GinapseCore(ch, ch, embedder, new AsyncScheduler(), workingMemory);

  console.error(`[ginapse/clickhouse] ${chUrl}/${chDb}`);
  console.error(`[ginapse/clickhouse] Phase ${phase} embedder: ${embedder.modelId()}`);

  await HttpServer.start(core, port);

  process.on("SIGINT", () => process.exit(0));
  process.on("SIGTERM", () => process.exit(0));
}

main().catch(err => { console.error(err); process.exit(1); });
