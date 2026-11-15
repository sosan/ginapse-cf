// ─────────────────────────────────────────────
// MCP fixture server — TS reference side.
//
// Identical to the production stdio path (src/entrypoints/mcp-stdio.ts)
// except that Ollama/LanceDB/Date-now hydraulics are replaced by
// deterministic stubs and a freshly-seeded fixture DB. Spawned by
// run-parity.ts; speaks JSON-RPC MCP over stdio like any client.
// ─────────────────────────────────────────────

import * as os from "os";
import * as fs from "fs";
import * as path from "path";
import { GinapseCore } from "../../src/core/ginapse";
import { StdioMcpServer } from "../../src/entrypoints/mcp-stdio";
import { seedDataset } from "./seed";
import { StableScheduler } from "./stubs";

(async () => {
  const dbPath = path.join(fs.realpathSync(os.tmpdir()), `ginapse-fixture-${process.pid}.db`);
  const { store, vectors, embedder, observationCount } = await seedDataset(dbPath);

  console.error(`[fixture-server] seeded ${observationCount} observations → ${dbPath}`);

  const core = new GinapseCore(store, vectors, embedder, new StableScheduler());
  await StdioMcpServer.start(core);
})().catch(err => {
  console.error("[fixture-server] fatal:", err);
  process.exit(1);
});
