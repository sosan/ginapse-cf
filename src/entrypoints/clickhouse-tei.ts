#!/usr/bin/env node
// ─────────────────────────────────────────────
// ClickHouse + TEI entrypoint
//
// Two modes depending on TEI_AUTO_EMBED env var:
//
// Mode A — App embedding (TEI_AUTO_EMBED=false, default)
//   App calls TEIEmbedder → vectors sent to CH vectors_* tables
//   Standard IEmbedder pattern — same as Ollama but faster
//
// Mode B — CH auto-embedding (TEI_AUTO_EMBED=true)
//   App writes only text to observations table
//   ClickHouse MVs call TEI UDF and store vectors automatically
//   IEmbedder becomes a no-op — CH handles everything
//   Requires: migrations/other-engines/clickhouse.sql applied (embedding_queue outbox)
//
// Usage:
//   CLICKHOUSE_URL=http://localhost:8123 \
//   TEI_URL=http://localhost:8080 \
//   TEI_MODEL=BAAI/bge-base-en-v1.5 \
//   TEI_AUTO_EMBED=true \        # optional: let CH handle embedding
//   npm run clickhouse-tei [port]
// ─────────────────────────────────────────────

import { GinapseCore } from "../core/ginapse";
import { ClickHouseStore } from "../adapters/self-hosted/ClickHouseStore";
import { TEIEmbedder, TEI_MODELS } from "../adapters/self-hosted/TEIEmbedder";
import { AsyncScheduler } from "../adapters/local/AsyncScheduler";
import { RedisWorkingMemory } from "../adapters/self-hosted/RedisWorkingMemory";
import { InMemoryWorkingMemory } from "../adapters/local/InMemoryWorkingMemory";
import { HttpServer } from "./http-server";
import type { IEmbedder, EmbedQueryOpts } from "../core/interfaces";
import type { Observation, EmbeddingMap } from "../core/types";

async function main() {
  // ── Config ──────────────────────────────────
  const chUrl = process.env.CLICKHOUSE_URL ?? "http://localhost:8123";
  const chDb = process.env.CLICKHOUSE_DB ?? "ginapse";
  const chUser = process.env.CLICKHOUSE_USER ?? "ginapse";
  const chPassword = process.env.CLICKHOUSE_PASSWORD ?? "";

  const teiUrl = process.env.TEI_URL ?? "http://localhost:8080";
  const teiModel = process.env.TEI_MODEL ?? TEI_MODELS.BGE_BASE;
  const teiDims = parseInt(process.env.TEI_DIMS ?? "768", 10);
  const autoEmbed = process.env.TEI_AUTO_EMBED === "true";

  const port = parseInt(process.env.PORT ?? process.argv[2] ?? "7437", 10);

  // ── TEI health check ─────────────────────────
  const teiEmbedder = new TEIEmbedder({
    baseUrl: teiUrl,
    model: teiModel,
    dims: teiDims,
  });

  const health = await teiEmbedder.healthCheck();
  if (!health.ok) {
    console.error(`[ginapse/tei] ⚠ TEI not reachable at ${teiUrl}`);
    console.error(`[ginapse/tei] Start TEI: docker run -p 8080:80 \\`);
    console.error(`[ginapse/tei]   ghcr.io/huggingface/text-embeddings-inference:cpu-1.5 \\`);
    console.error(`[ginapse/tei]   --model-id ${teiModel}`);
    process.exit(1);
  }
  console.error(`[ginapse/tei] TEI ready — model: ${health.model} v${health.version}`);

  // ── ClickHouse ───────────────────────────────
  const ch = new ClickHouseStore(chUrl, chDb, chUser, chPassword);

  // ── Embedder selection ───────────────────────
  let embedder: IEmbedder;

  if (autoEmbed) {
    // Mode B: CH handles embedding via UDF + materialized views
    // App sends only text; no vector calls from Node
    console.error("[ginapse/tei] Mode: CH auto-embed (migrations/other-engines/clickhouse.sql must be applied)");
    embedder = new NoOpEmbedder(teiDims, teiEmbedder);
  } else {
    // Mode A: App calls TEI, sends vectors to CH
    console.error("[ginapse/tei] Mode: app embedding via TEI");
    embedder = teiEmbedder;
  }

  // Working memory: Redis if REDIS_URL set, else in-memory
  const redisUrl = process.env.REDIS_URL;
  let workingMemory;
  if (redisUrl) {
    const rwm = new RedisWorkingMemory({ url: redisUrl });
    await (rwm as any).connect();
    workingMemory = rwm;
    console.error(`[ginapse/tei] Redis working memory: ${redisUrl}`);
  } else {
    workingMemory = new InMemoryWorkingMemory();
    console.error("[ginapse/tei] Working memory: in-memory");
  }

  const core = new GinapseCore(ch, ch, embedder, new AsyncScheduler(), workingMemory);

  console.error(`[ginapse/tei] ClickHouse: ${chUrl}/${chDb}`);
  console.error(`[ginapse/tei] TEI:        ${teiUrl} (${teiModel})`);
  console.error(`[ginapse/tei] Dims:       ${teiDims}`);

  await HttpServer.start(core, port);

  process.on("SIGINT", () => process.exit(0));
  process.on("SIGTERM", () => process.exit(0));
}

// ─────────────────────────────────────────────
// NoOpEmbedder — used when CH auto-embed is active
//
// CH materialized views handle vector generation via TEI UDF.
// The app only needs embedQuery() for the hybrid v4 search signal —
// this makes one direct TEI call for the query vector.
// embed() is never called (CH MVs handle inserts).
// ─────────────────────────────────────────────

class NoOpEmbedder implements IEmbedder {
  constructor(
    private dims: number,
    private teiEmbedder: TEIEmbedder,
  ) { }

  // Called on mem_search — still needs a query vector for semantic signal
  async embedQuery(text: string, opts?: EmbedQueryOpts): Promise<number[]> {
    return this.teiEmbedder.embedQuery(text, opts);
  }

  // Never called in auto-embed mode — CH MVs handle this
  async embed(_obs: Observation): Promise<EmbeddingMap> {
    const zero = new Array(this.dims).fill(0);
    return { root: zero, wing: zero, room: zero, drawer: zero };
  }

  modelId(): string { return `noop/ch-auto-embed`; }
  dimensions(): number { return this.dims; }
}

main().catch(err => { console.error(err); process.exit(1); });
