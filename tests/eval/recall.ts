// recall.ts — LoCoMo-style recall eval over the parity seed dataset.
//
// Fixed QA pairs (query → expected observation id) run through the flat
// hybrid search (mem_searchFlat, deterministic in fixture mode). Metrics:
// accuracy@k and MRR. Exits non-zero when accuracy@5 drops below the
// regression threshold. The Go mirror lives in go/internal/eval/recall_test.go
// — keep the QA list in sync.
//
// Run: pnpm eval:recall   (or scripts/eval_recall.sh for both targets)

import * as fs from "fs";
import * as os from "os";
import * as path from "path";
import { createRequire } from "module";
import { seedDataset } from "../parity/seed";
import { StableScheduler } from "../parity/stubs";
import { InMemoryStore, InMemoryVectorStore } from "../helpers";
import { GinapseCore } from "../../src/core/ginapse";
import type { ObsType } from "../../src/core/types";

// ── QA pairs — query → expected obs id (seed: tests/parity/seed.ts) ──
// Keep in sync with go/internal/eval/recall_test.go.
export const QA_PAIRS: Array<{ query: string; expected: string }> = [
  { query: "JWT signing algorithm and TTL", expected: "obs-gin-001" },
  { query: "refresh token httpOnly cookie storage", expected: "obs-gin-002" },
  { query: "route guard middleware chain order", expected: "obs-gin-003" },
  { query: "CORS allowlist origins staging", expected: "obs-gin-004" },
  { query: "upstream library leaks stack traces", expected: "obs-gin-005" },
  { query: "race condition session refresh fix", expected: "obs-gin-006" },
  { query: "move session storage to Redis decision", expected: "obs-gin-007" },
  { query: "Redis key expiry sliding sessions", expected: "obs-gin-008" },
  { query: "rate limiting at the edge", expected: "obs-gin-009" },
  { query: "429 retry loop exhausted budget", expected: "obs-gin-010" },
  { query: "dashboard crash after cache warmup", expected: "obs-gin-012" },
  { query: "null-safe metrics collector fix", expected: "obs-gin-013" },
  { query: "K8s upgrade checklist stateful sets", expected: "obs-gin-014" },
  { query: "Postgres connection pool sizing", expected: "obs-gin-015" },
  { query: "deprecate JSON logging OTLP", expected: "obs-gin-016" },
  { query: "internal RPC keep-alive design", expected: "obs-gin-017" },
  { query: "semantic dedup threshold analysis", expected: "obs-gin-018" },
  { query: "retry with jitter helper", expected: "obs-gin-019" },
  { query: "cookie expiry drift slow clocks", expected: "obs-gin-023" },
  { query: "session cookie sameSite config", expected: "obs-gin-025" },
];

const PROJECT = "ginapse-cf";
const K = 10;
// Regression gate (not an absolute quality bar — the fixture embedder is a
// deterministic hash, so absolute recall is lower than with real embeddings;
// observed baseline on the seed: acc@5=0.20, acc@10=0.45, MRR≈0.209).
const MIN_ACC_AT_5 = 0.15;

export interface RecallReport {
  questions: number;
  accuracy_at_5: number;
  accuracy_at_10: number;
  mrr: number;
  misses: Array<{ query: string; expected: string }>;
}

export async function runRecallEval(): Promise<RecallReport> {
  const dbPath = path.join(fs.mkdtempSync(path.join(os.tmpdir(), "ginapse-eval-")), "eval.db");
  const fixture = await seedDataset(dbPath);

  // Run against the in-memory store: the local SQLite FTS path errors on the
  // temporal signal's bare "*" query (a known prod-local quirk captured in
  // the parity fixtures), which would mask recall here. Same seed data,
  // same deterministic embedder/vectors, so rankings are identical.
  const memStore = new InMemoryStore();
  const memVectors = new InMemoryVectorStore();
  for (const obs of await fixture.store.getAll({ limit: 1000 })) {
    await memStore.save(obs);
    await memVectors.insert(obs.id, await fixture.embedder.embed(obs));
  }
  const req = createRequire(import.meta.url);
  const Database = req("better-sqlite3");
  const raw = new Database(dbPath);
  for (const row of raw.prepare("SELECT query, project, result_types FROM search_log").all() as Array<{
    query: string; project: string; result_types: string;
  }>) {
    await memStore.logSearch(row.query, row.project, JSON.parse(row.result_types) as ObsType[]);
  }
  raw.close();

  const core = new GinapseCore(memStore, memVectors, fixture.embedder, new StableScheduler());

  let hits5 = 0;
  let hits10 = 0;
  let rrSum = 0;
  const misses: Array<{ query: string; expected: string }> = [];

  for (const qa of QA_PAIRS) {
    const results = await core.mem_searchFlat({
      query: qa.query, project: PROJECT, limit: K, scope: "all", detail: "L2",
    });
    const rank = results.findIndex(r => r.id === qa.expected);
    if (rank >= 0 && rank < 5) hits5++;
    if (rank >= 0 && rank < 10) hits10++;
    if (rank >= 0) rrSum += 1 / (rank + 1);
    else misses.push(qa);
  }

  return {
    questions: QA_PAIRS.length,
    accuracy_at_5: hits5 / QA_PAIRS.length,
    accuracy_at_10: hits10 / QA_PAIRS.length,
    mrr: rrSum / QA_PAIRS.length,
    misses,
  };
}

async function main() {
  const report = await runRecallEval();
  console.log(JSON.stringify(report, null, 2));
  if (report.accuracy_at_5 < MIN_ACC_AT_5) {
    console.error(`✗ accuracy@5 ${(report.accuracy_at_5 * 100).toFixed(1)}% < ${(MIN_ACC_AT_5 * 100).toFixed(0)}% threshold`);
    process.exit(1);
  }
  console.log(`✓ accuracy@5 ${(report.accuracy_at_5 * 100).toFixed(1)}% ≥ ${(MIN_ACC_AT_5 * 100).toFixed(0)}% threshold`);
}

if (import.meta.url === `file://${process.argv[1]}`) {
  main().catch(err => { console.error(err); process.exit(1); });
}
