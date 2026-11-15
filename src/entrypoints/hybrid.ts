#!/usr/bin/env node
// ─────────────────────────────────────────────
// Hybrid entrypoint — ClickHouse + ScyllaDB
//
// ClickHouse: reads, FTS, vector search, analytics
// ScyllaDB:   writes, decay counters, search log
//
// Usage:
//   CLICKHOUSE_URL=http://localhost:8123 \
//   SCYLLA_CONTACT_POINTS=scylla1,scylla2 \
//   SCYLLA_DC=datacenter1 \
//   OLLAMA_URL=http://localhost:11434 \
//   npx ginapse-cf hybrid [port]
// ─────────────────────────────────────────────

import { GinapseCore } from "../core/ginapse";
import { ClickHouseStore } from "../adapters/self-hosted/ClickHouseStore";
import { ScyllaStore } from "../adapters/self-hosted/ScyllaStore";
import { HybridStore } from "../adapters/self-hosted/HybridStore";
import { OllamaEmbedder } from "../adapters/local/OllamaEmbedder";
import { AsyncScheduler } from "../adapters/local/AsyncScheduler";
import { RedisWorkingMemory } from "../adapters/self-hosted/RedisWorkingMemory";
import { InMemoryWorkingMemory } from "../adapters/local/InMemoryWorkingMemory";
import { HttpServer } from "./http-server";

async function main() {
  // ── Config from environment ─────────────────
  const chUrl = process.env.CLICKHOUSE_URL ?? "http://localhost:8123";
  const chDb = process.env.CLICKHOUSE_DB ?? "ginapse";
  const chUser = process.env.CLICKHOUSE_USER ?? "ginapse";
  const chPassword = process.env.CLICKHOUSE_PASSWORD ?? "";

  const scyllaPoints = (process.env.SCYLLA_CONTACT_POINTS ?? "localhost").split(",");
  const scyllaDc = process.env.SCYLLA_DC ?? "datacenter1";
  const scyllaKs = process.env.SCYLLA_KEYSPACE ?? "ginapse";
  const scyllaUser = process.env.SCYLLA_USER;
  const scyllaPass = process.env.SCYLLA_PASSWORD;

  const ollamaUrl = process.env.OLLAMA_URL ?? "http://localhost:11434";
  const jsonVecUrl = process.env.JSONVEC_URL;
  const port = parseInt(process.env.PORT ?? process.argv[2] ?? "7437", 10);

  // ── Adapters ────────────────────────────────
  const ch = new ClickHouseStore(chUrl, chDb, chUser, chPassword);

  const scylla = new ScyllaStore({
    contactPoints: scyllaPoints,
    localDataCenter: scyllaDc,
    keyspace: scyllaKs,
    username: scyllaUser,
    password: scyllaPass,
  });

  console.error("[ginapse/hybrid] Connecting to ScyllaDB...");
  await scylla.connect();
  console.error(`[ginapse/hybrid] ScyllaDB connected (${scyllaPoints.join(", ")})`);

  // HybridStore routes reads → CH, writes → Scylla
  const hybrid = new HybridStore(ch, scylla);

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

  // hybrid implements both IStore and IVectorStore
  const redisUrl = process.env.REDIS_URL;
  let workingMemory;
  if (redisUrl) {
    const rwm = new RedisWorkingMemory({ url: redisUrl });
    await (rwm as any).connect();
    workingMemory = rwm;
  } else {
    workingMemory = new InMemoryWorkingMemory();
  }

  const core = new GinapseCore(hybrid, hybrid, embedder, new AsyncScheduler(), workingMemory);

  console.error(`[ginapse/hybrid] ClickHouse: ${chUrl}/${chDb}`);
  console.error(`[ginapse/hybrid] ScyllaDB:   ${scyllaPoints.join(", ")} / ${scyllaKs}`);
  console.error(`[ginapse/hybrid] Phase ${phase} embedder: ${embedder.modelId()}`);

  await HttpServer.start(core, port);

  // Graceful shutdown
  const shutdown = async () => {
    console.error("[ginapse/hybrid] Shutting down...");
    await scylla.disconnect();
    process.exit(0);
  };
  process.on("SIGINT", shutdown);
  process.on("SIGTERM", shutdown);
}

main().catch(err => { console.error(err); process.exit(1); });
