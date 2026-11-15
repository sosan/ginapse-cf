import { describe, it, expect, beforeEach } from "vitest";
import { SyncableStore } from "../src/sync/index";
import { buildTestCore, makeObsInput, InMemoryStore, InMemoryVectorStore, DeterministicEmbedder } from "./helpers";

// ─────────────────────────────────────────────
// SyncableStore tests
// ─────────────────────────────────────────────

function buildSyncable(nodeId = "node-a") {
  const store = new InMemoryStore();
  const vectors = new InMemoryVectorStore();
  const embedder = new DeterministicEmbedder();
  const syncable = new SyncableStore(store, vectors, embedder, nodeId);
  return { store, vectors, embedder, syncable };
}

async function populateSyncable(syncable: SyncableStore, store: InMemoryStore, count = 3) {
  const ids: string[] = [];
  for (let i = 0; i < count; i++) {
    const obs = makeObsInput({ title: `Observation ${i}` });
    const full = {
      id: `obs-${i}`,
      title: obs.title,
      type: obs.type as any,
      content: obs.content,
      verbatim: null,
      topic_key: null,
      scope: "project" as const,
      project: obs.project,
      room: null,
      session_id: obs.session_id,
      agent: null,
      prompt_context: null,
      privacy: "public" as const,
      content_hash: `hash-${i}`,
      strength: 1.0,
      access_count: 0,
      last_accessed: Date.now(),
      archived_at: null,
      saliency: 0.5,
      pinned: false,
      relation_degree: 0,
      contradiction_count: 0,
      project_centrality: 0,
      evidence_count: 0,
      merged_from: null,
      duplicate_count: 0,
      revision_count: 0,
      last_seen_at: null,
      deleted_at: null,
      created_at: Date.now() - i * 1000,
      updated_at: Date.now() - i * 1000,
      superseded_by: null,
    };
    await store.save(full);
    ids.push(full.id);
  }
  return ids;
}

describe("manifest", () => {
  it("returns node_id and obs_count", async () => {
    const { store, syncable } = buildSyncable("node-test");
    await populateSyncable(syncable, store, 3);

    const manifest = await syncable.manifest();
    expect(manifest.node_id).toBe("node-test");
    expect(manifest.obs_count).toBe(3);
    expect(manifest.checksum).toBeTruthy();
  });

  it("checksum changes when observations change", async () => {
    const { store, syncable } = buildSyncable();
    const m1 = await syncable.manifest();
    await populateSyncable(syncable, store, 2);
    const m2 = await syncable.manifest();
    expect(m1.checksum).not.toBe(m2.checksum);
  });
});

describe("exportChunk", () => {
  it("exports all observations with decay state", async () => {
    const { store, syncable } = buildSyncable();
    await populateSyncable(syncable, store, 3);

    const chunk = await syncable.exportChunk(0, "re-embed");

    expect(chunk.observations.length).toBe(3);
    expect(chunk.decay_state.length).toBe(3);
    expect(chunk.strategy).toBe("re-embed");
  });

  it("exports only observations updated since timestamp", async () => {
    const { store, syncable } = buildSyncable();
    const ids = await populateSyncable(syncable, store, 3);

    // Update only the first one
    const since = Date.now() - 500;
    await store.update(ids[0], { updated_at: Date.now(), content: "Updated content" });

    const chunk = await syncable.exportChunk(since, "re-embed");
    expect(chunk.observations.length).toBe(1);
    expect(chunk.observations[0].id).toBe(ids[0]);
  });

  it("skip strategy sends no vector entries", async () => {
    const { store, syncable } = buildSyncable();
    await populateSyncable(syncable, store, 2);

    const chunk = await syncable.exportChunk(0, "skip");
    expect(chunk.vectors.length).toBe(0);
  });
});

describe("importChunk", () => {
  it("imports new observations", async () => {
    const { store: storeA, syncable: syncableA } = buildSyncable("node-a");
    const { store: storeB, syncable: syncableB } = buildSyncable("node-b");

    await populateSyncable(syncableA, storeA, 3);
    const chunk = await syncableA.exportChunk(0, "re-embed");

    const result = await syncableB.importChunk(chunk);

    expect(result.imported).toBe(3);
    expect(result.skipped).toBe(0);

    const obsB = await storeB.getAll();
    expect(obsB.length).toBe(3);
  });

  it("skips identical observations (same hash)", async () => {
    const { store: storeA, syncable: syncableA } = buildSyncable("node-a");
    const { store: storeB, syncable: syncableB } = buildSyncable("node-b");

    await populateSyncable(syncableA, storeA, 2);
    const chunk = await syncableA.exportChunk(0, "re-embed");

    // Import once
    await syncableB.importChunk(chunk);
    // Import again — should skip all
    const result = await syncableB.importChunk(chunk);

    expect(result.skipped).toBe(2);
    expect(result.imported).toBe(0);
  });

  it("takes higher access_count when merging decay state", async () => {
    const { store: storeA, syncable: syncableA } = buildSyncable("node-a");
    const { store: storeB, syncable: syncableB } = buildSyncable("node-b");

    const ids = await populateSyncable(syncableA, storeA, 1);

    // Node A has accessed more
    await storeA.updateDecay(ids[0], 0.9, 10, Date.now());

    // Node B has the same obs with fewer accesses
    await storeB.save({ ...(await storeA.getById(ids[0]))!, access_count: 2 });

    const chunk = await syncableA.exportChunk(0, "skip");
    await syncableB.importChunk(chunk);

    const merged = await storeB.getById(ids[0]);
    expect(merged?.access_count).toBe(10); // took the higher value
  });
});

describe("resolveConflict", () => {
  it("remote wins when it has higher revision_count", async () => {
    const { syncable } = buildSyncable();
    const now = Date.now();

    const local = { revision_count: 1, updated_at: now - 1000 } as any;
    const remote = { revision_count: 5, updated_at: now - 2000 } as any;

    const resolution = await syncable.resolveConflict(local, remote);
    expect(resolution.winner).toBe("remote");
  });

  it("local wins when it has higher revision_count", async () => {
    const { syncable } = buildSyncable();
    const now = Date.now();

    const local = { revision_count: 8, updated_at: now } as any;
    const remote = { revision_count: 2, updated_at: now } as any;

    const resolution = await syncable.resolveConflict(local, remote);
    expect(resolution.winner).toBe("local");
  });

  it("newer updated_at wins on equal revision_count", async () => {
    const { syncable } = buildSyncable();
    const now = Date.now();

    const local = { revision_count: 1, updated_at: now - 5000 } as any;
    const remote = { revision_count: 1, updated_at: now } as any;

    const resolution = await syncable.resolveConflict(local, remote);
    expect(resolution.winner).toBe("remote");
  });

  it("local wins on exact tie", async () => {
    const { syncable } = buildSyncable();
    const now = Date.now();

    const local = { revision_count: 1, updated_at: now } as any;
    const remote = { revision_count: 1, updated_at: now } as any;

    const resolution = await syncable.resolveConflict(local, remote);
    expect(resolution.winner).toBe("local");
  });
});
