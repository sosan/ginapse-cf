import { describe, it, expect, beforeEach } from "vitest";
import { SaliencyEngine } from "../src/core/saliency";
import { InMemoryWorkingMemory } from "../src/adapters/local/InMemoryWorkingMemory";
import { buildTestCore, makeObsInput } from "./helpers";

describe("SaliencyEngine", () => {
  const engine = new SaliencyEngine();
  it("pinned → 1.0", () => expect(engine.compute({ pinned: true, type: "bugfix" } as any)).toBe(1.0));
  it("architecture > discovery", () => {
    const base = { pinned: false, relation_degree: 0, contradiction_count: 0, project_centrality: 0, revision_count: 0, evidence_count: 1 };
    expect(engine.compute({ ...base, type: "architecture" } as any))
      .toBeGreaterThan(engine.compute({ ...base, type: "discovery" } as any));
  });
  it("shouldArchive requires both low decay AND low saliency", () => {
    const highSal = { pinned: false, type: "architecture", saliency: 0.9, strength: 0.05 } as any;
    expect(engine.shouldArchive(highSal, 0.1)).toBe(false);
    const bothLow = { pinned: false, type: "discovery", saliency: 0.1, strength: 0.05 } as any;
    expect(engine.shouldArchive(bothLow, 0.2)).toBe(true);
    const pinnedObs = { pinned: true, type: "config", saliency: 0.1, strength: 0.01 } as any;
    expect(engine.shouldArchive(pinnedObs, 0.5)).toBe(false);
  });
});

describe("InMemoryWorkingMemory", () => {
  const SESSION = "test-session";
  it("set and get", async () => {
    const wm = new InMemoryWorkingMemory();
    await wm.set(SESSION, "key", { x: 1 });
    expect(await wm.get(SESSION, "key")).toEqual({ x: 1 });
  });
  it("TTL expires", async () => {
    const wm = new InMemoryWorkingMemory();
    await wm.set(SESSION, "exp", "val", 1);
    await new Promise(r => setTimeout(r, 10));
    expect(await wm.get(SESSION, "exp")).toBeNull();
  });
  it("flush returns staged saves and clears", async () => {
    const wm = new InMemoryWorkingMemory();
    await wm.setContext(SESSION, { sessionId: SESSION, project: "p", agentId: "test", startedAt: Date.now() });
    await wm.stageSave(SESSION, { title: "staged" } as any);
    const { context, staged_saves } = await wm.flush(SESSION);
    expect(context?.project).toBe("p");
    expect(staged_saves).toHaveLength(1);
    expect(await wm.getContext(SESSION)).toBeNull();
  });
});

describe("mem_pin", () => {
  it("pinned memories survive decay job", async () => {
    const { core, store } = buildTestCore();
    const { id } = await core.mem_save(makeObsInput({ type: "config" }));
    await core.mem_pin(id, true, "critical");
    await store.updateDecay(id, 0.001, 0, Date.now() - 200 * 86_400_000);
    await store.update(id, { saliency: 0.01 });
    const result = await core.runDecayJob();
    const obs = await store.getById(id);
    expect(obs?.archived_at).toBeNull();
  });
});
