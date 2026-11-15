#!/usr/bin/env node
// ─────────────────────────────────────────────
// Sync CLI
// Bidirectional sync between local SQLite and cloud D1
//
// Usage:
//   ENGRAM_CLOUD_URL=https://... GINAPSE_TOKEN=... npx ginapse-cf sync [cmd]
//
//   npx ginapse-cf sync          # bidirectional (default)
//   npx ginapse-cf sync push     # local → cloud
//   npx ginapse-cf sync pull     # cloud → local
//   npx ginapse-cf sync status   # compare manifests
// ─────────────────────────────────────────────

import * as path from "path";
import * as os from "os";
import * as fs from "fs";
import { SQLiteStore } from "../adapters/local/SQLiteStore";
import { LanceDBStore } from "../adapters/local/LanceDBStore";
import { OllamaEmbedder } from "../adapters/local/OllamaEmbedder";
import { SyncableStore, SyncClient } from "./index";
import type { VectorSyncStrategy } from "../core/types";

const DB_PATH = path.join(os.homedir(), ".ginapse", "ginapse.db");
const SCHEMA = fs.readFileSync(path.join(__dirname, "../../migrations/001_init.sql"), "utf8");
const LANCE_DIR = path.join(os.homedir(), ".ginapse", "vectors");

async function main() {
  const [, , , cmd = "sync"] = process.argv;

  const cloudUrl = process.env.ENGRAM_CLOUD_URL;
  const token = process.env.GINAPSE_TOKEN ?? "";

  if (!cloudUrl && cmd !== "status") {
    console.error("[sync] ENGRAM_CLOUD_URL is required");
    process.exit(1);
  }

  // Determine vector sync strategy
  // shared-model: both nodes use same json2vec → vectors portable
  // re-embed:     receiver re-embeds from text (always safe, slower)
  const strategy: VectorSyncStrategy =
    process.env.JSONVEC_URL ? "shared-model" : "re-embed";

  const store = new SQLiteStore(DB_PATH, SCHEMA);
  const vectors = new LanceDBStore(LANCE_DIR);
  const embedder = new OllamaEmbedder({
    model: "nomic-embed-text",
    phase: 1,
    jsonVecUrl: process.env.JSONVEC_URL,
  });

  const syncable = new SyncableStore(store, vectors, embedder);
  const client = new SyncClient(cloudUrl!, token, syncable, strategy);

  switch (cmd) {
    case "push": {
      console.error("[sync] Pushing local → cloud...");
      const result = await client.push();
      console.log(`Pushed: imported=${result.imported} skipped=${result.skipped} conflicts=${result.conflicts.length}`);
      if (result.conflicts.length) {
        console.log("Conflicts (run mem_judge to resolve):");
        for (const c of result.conflicts) {
          console.log(`  local:${c.local_id} vs remote:${c.remote_id} — ${c.reason}`);
        }
      }
      break;
    }

    case "pull": {
      console.error("[sync] Pulling cloud → local...");
      const result = await client.pull();
      console.log(`Pulled: imported=${result.imported} skipped=${result.skipped} conflicts=${result.conflicts.length}`);
      break;
    }

    case "status": {
      const localManifest = await syncable.manifest();
      console.log("Local:");
      console.log(`  node_id:      ${localManifest.node_id}`);
      console.log(`  obs_count:    ${localManifest.obs_count}`);
      console.log(`  last_sync_at: ${localManifest.last_sync_at ? new Date(localManifest.last_sync_at).toISOString() : "never"}`);
      console.log(`  checksum:     ${localManifest.checksum}`);
      console.log(`  strategy:     ${strategy}`);

      if (cloudUrl) {
        try {
          const resp = await fetch(`${cloudUrl}/api/sync/manifest`, {
            headers: { Authorization: `Bearer ${token}` },
          });
          if (resp.ok) {
            const remote = await resp.json() as typeof localManifest;
            console.log("\nCloud:");
            console.log(`  node_id:      ${remote.node_id}`);
            console.log(`  obs_count:    ${remote.obs_count}`);
            console.log(`  last_sync_at: ${remote.last_sync_at ? new Date(remote.last_sync_at).toISOString() : "never"}`);
            console.log(`  checksum:     ${remote.checksum}`);
            const insync = localManifest.checksum === remote.checksum;
            console.log(`\nStatus: ${insync ? "✓ in sync" : "⚠ out of sync"}`);
          } else {
            console.error(`[sync] Cloud manifest fetch failed: ${resp.status}`);
          }
        } catch (err) {
          console.error(`[sync] Cloud unreachable: ${err}`);
        }
      }
      break;
    }

    case "sync":
    default: {
      console.error(`[sync] Bidirectional sync (strategy: ${strategy})...`);
      const { pushed, pulled } = await client.bidirectional();
      console.log(`Push: imported=${pushed.imported} skipped=${pushed.skipped} conflicts=${pushed.conflicts.length}`);
      console.log(`Pull: imported=${pulled.imported} skipped=${pulled.skipped} conflicts=${pulled.conflicts.length}`);

      const allConflicts = [...pushed.conflicts, ...pulled.conflicts];
      if (allConflicts.length) {
        console.log(`\n${allConflicts.length} conflict(s) need resolution — use mem_judge in your agent session.`);
      } else {
        console.log("\n✓ Sync complete, no conflicts.");
      }
      break;
    }
  }
}

main().catch(err => { console.error(err); process.exit(1); });
