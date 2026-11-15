#!/usr/bin/env node
// ─────────────────────────────────────────────
// Hybrid + TEI entrypoint
// ClickHouse (reads + vectors) + ScyllaDB (writes) + TEI (embeddings)
//
// Usage:
//   CLICKHOUSE_URL=http://localhost:8123 \
//   SCYLLA_CONTACT_POINTS=scylla1,scylla2 \
//   SCYLLA_DC=datacenter1 \
//   TEI_URL=http://localhost:8080 \
//   npm run hybrid-tei [port]
// ─────────────────────────────────────────────

import { GinapseCore } from "../core/ginapse";
import { ClickHouseStore } from "../adapters/self-hosted/ClickHouseStore";
import { ScyllaStore } from "../adapters/self-hosted/ScyllaStore";
import { HybridStore } from "../adapters/self-hosted/HybridStore";
import { TEIEmbedder, TEI_MODELS } from "../adapters/self-hosted/TEIEmbedder";
import { AsyncScheduler } from "../adapters/local/AsyncScheduler";
import { HttpServer } from "./http-server";

async function main() {
  const chUrl = process.env.CLICKHOUSE_URL ?? "http://localhost:8123";
  const chDb = process.env.CLICKHOUSE_DB ?? "ginapse";
  const chUser = process.env.CLICKHOUSE_USER ?? "ginapse";
  const chPassword = process.env.CLICKHOUSE_PASSWORD ?? "";

  const scyllaPoints = (process.env.SCYLLA_CONTACT_POINTS ?? "localhost").split(",");
  const scyllaDc = process.env.SCYLLA_DC ?? "datacenter1";
  const scyllaKs = process.env.SCYLLA_KEYSPACE ?? "ginapse";

  const teiUrl = process.env.TEI_URL ?? "http://localhost:8080";
  const teiModel = process.env.TEI_MODEL ?? TEI_MODELS.BGE_BASE;
  const teiDims = parseInt(process.env.TEI_DIMS ?? "768", 10);
  const port = parseInt(process.env.PORT ?? process.argv[2] ?? "7437", 10);

  // ── TEI health ───────────────────────────────
  const embedder = new TEIEmbedder({ baseUrl: teiUrl, model: teiModel, dims: teiDims });
  const health = await embedder.healthCheck();
  if (!health.ok) {
    console.error(`[ginapse/hybrid-tei] ✗ TEI not reachable at ${teiUrl}`);
    process.exit(1);
  }
  console.error(`[ginapse/hybrid-tei] TEI ready — ${health.model}`);

  // ── ScyllaDB ─────────────────────────────────
  const scylla = new ScyllaStore({
    contactPoints: scyllaPoints,
    localDataCenter: scyllaDc,
    keyspace: scyllaKs,
  });
  await scylla.connect();
  console.error(`[ginapse/hybrid-tei] ScyllaDB connected (${scyllaPoints.join(", ")})`);

  // ── HybridStore: CH reads + Scylla writes ────
  const ch = new ClickHouseStore(chUrl, chDb, chUser, chPassword);
  const hybrid = new HybridStore(ch, scylla);

  const core = new GinapseCore(hybrid, hybrid, embedder, new AsyncScheduler());

  console.error(`[ginapse/hybrid-tei] ClickHouse: ${chUrl}/${chDb}`);
  console.error(`[ginapse/hybrid-tei] TEI: ${teiUrl} (${teiModel}, ${teiDims} dims)`);

  await HttpServer.start(core, port);

  const shutdown = async () => {
    await scylla.disconnect();
    process.exit(0);
  };
  process.on("SIGINT", shutdown);
  process.on("SIGTERM", shutdown);
}

main().catch(err => { console.error(err); process.exit(1); });
