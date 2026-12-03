import { describe, it, expect } from "vitest";
import { buildTestCore, makeObsInput } from "./helpers";
import type { Observation } from "../src/core/types";

// v0.7 — ginapse:// URI scheme + OpenViking-inspired navigation
// (mem_resolve_uri, mem_room_overview, mem_search_planned, mem_session_export)

function seedRooms(core: any, store: any) {
  const base = { project: "proj", session_id: "s1" };
  return Promise.all([
    core.mem_save({ ...makeObsInput({ ...base, title: "Auth RS256", type: "architecture", content: "auth model content", topic_key: "architecture/auth" }) }),
    core.mem_save({ ...makeObsInput({ ...base, title: "Refresh cookie", type: "decision", content: "refresh token content", topic_key: "architecture/refresh" }) }),
    core.mem_save({ ...makeObsInput({ ...base, title: "Race fix", type: "bugfix", content: "race condition content", topic_key: "bug/race" }) }),
    core.mem_save({ ...makeObsInput({ ...base, title: "No topic", type: "discovery", content: "unroomed content" }) }),
  ]);
}

describe("v0.7 mem_resolve_uri", () => {
  it("resolves ginapse://obs/<id>", async () => {
    const { core } = buildTestCore();
    const saved = await core.mem_save(makeObsInput({ title: "T", type: "decision", content: "C", project: "p", session_id: "s" }));
    const r: any = await core.mem_resolve_uri(`ginapse://obs/${saved.id}`);
    expect(r.kind).toBe("observation");
    expect(r.found).toBe(true);
    expect(r.observation.id).toBe(saved.id);
    expect(r.uri).toBe(`ginapse://obs/${saved.id}`);
  });

  it("reports found=false for unknown obs", async () => {
    const { core } = buildTestCore();
    const r: any = await core.mem_resolve_uri("ginapse://obs/nope");
    expect(r.kind).toBe("observation");
    expect(r.found).toBe(false);
    expect(r.observation).toBeNull();
  });

  it("resolves ginapse://project/<p> with room counts", async () => {
    const { core, store } = buildTestCore();
    await seedRooms(core, store);
    const r: any = await core.mem_resolve_uri("ginapse://project/proj");
    expect(r.kind).toBe("project");
    expect(r.observation_count).toBe(4);
    expect(r.rooms).toEqual(["architecture", "bug"]);
    expect(r.room_count).toBe(2);
    expect(r.unroomed_count).toBe(1);
  });

  it("resolves ginapse://project/<p>/room/<room>", async () => {
    const { core, store } = buildTestCore();
    await seedRooms(core, store);
    const r: any = await core.mem_resolve_uri("ginapse://project/proj/room/architecture");
    expect(r.kind).toBe("room");
    expect(r.room).toBe("architecture");
    expect(r.found).toBe(true);
    expect(r.observation_count).toBe(2);
    expect(r.abstract).toContain("architecture: 2 observations");
  });

  it("resolves ginapse://session/<id>", async () => {
    const { core } = buildTestCore();
    const started = await core.mem_session_start("proj", "tester");
    const sid = started.session_id;
    for (const t of ["architecture/auth", "architecture/refresh", "bug/race", undefined]) {
      await core.mem_save(makeObsInput({ title: "S " + (t ?? "none"), type: "discovery", content: "c", project: "proj", session_id: sid, topic_key: t }));
    }
    const r: any = await core.mem_resolve_uri(`ginapse://session/${sid}`);
    expect(r.kind).toBe("session");
    expect(r.found).toBe(true);
    expect(r.session.project).toBe("proj");
    expect(r.observations.length).toBe(4);
  });

  it("throws on invalid URI", async () => {
    const { core } = buildTestCore();
    await expect(core.mem_resolve_uri("http://nope")).rejects.toThrow("Invalid URI: http://nope");
    await expect(core.mem_resolve_uri("ginapse://wat/x")).rejects.toThrow("Invalid URI: ginapse://wat/x");
  });
});

describe("v0.7 mem_room_overview", () => {
  it("lists rooms with L0 abstracts, sorted", async () => {
    const { core, store } = buildTestCore();
    await seedRooms(core, store);
    const r: any = await core.mem_room_overview({ project: "proj" });
    expect(r.room_count).toBe(2);
    expect(r.rooms.map((x: any) => x.room)).toEqual(["architecture", "bug"]);
    expect(r.rooms[0].uri).toBe("ginapse://project/proj/room/architecture");
    expect(r.rooms[0].abstract).toMatch(/^architecture: 2 observations; latest: /);
    expect(r.unroomed_count).toBe(1);
  });

  it("returns overview + observations for one room", async () => {
    const { core, store } = buildTestCore();
    await seedRooms(core, store);
    const r: any = await core.mem_room_overview({ project: "proj", room: "architecture", detail: "L2" });
    expect(r.found).toBe(true);
    expect(r.overview).toContain("ginapse://obs/");
    expect(r.observations.length).toBe(2);
    expect(r.observations[0].detail).toBe("L2");
    expect(r.observations[0].uri).toMatch(/^ginapse:\/\/obs\//);
  });

  it("found=false for unknown room", async () => {
    const { core } = buildTestCore();
    const r: any = await core.mem_room_overview({ project: "proj", room: "ghost" });
    expect(r.found).toBe(false);
    expect(r.observation_count).toBe(0);
    expect(r.observations).toEqual([]);
  });
});

describe("v0.7 resolveRoomForQuery + mem_search_planned", () => {
  it("resolves room from query tokens", async () => {
    const { core, store } = buildTestCore();
    await seedRooms(core, store);
    expect(await core.resolveRoomForQuery("architecture auth model", "proj")).toBe("architecture");
    expect(await core.resolveRoomForQuery("bug race condition", "proj")).toBe("bug");
    expect(await core.resolveRoomForQuery("zzz qqq", "proj")).toBeNull();
  });

  it("planned search runs room round then escalates when empty", async () => {
    const { core, store } = buildTestCore();
    await seedRooms(core, store);
    const r: any = await core.mem_search_planned({ query: "architecture auth", project: "proj", limit: 5 });
    expect(r.resolved_room).toBe("architecture");
    expect(r.rounds[0].scope).toBe("room");
    expect(r.rounds[0].room).toBe("architecture");
    // every returned result is in the resolved room (when a room round ran)
    for (const res of r.results) expect(res.room).toBe("architecture");
  });

  it("planned search without room match does a single project round", async () => {
    const { core, store } = buildTestCore();
    await seedRooms(core, store);
    const r: any = await core.mem_search_planned({ query: "zzz qqq", project: "proj", limit: 5 });
    expect(r.resolved_room).toBeNull();
    expect(r.rounds.length).toBe(1);
    expect(r.rounds[0].scope).toBe("project");
  });

  it("explicit room param wins over resolution", async () => {
    const { core, store } = buildTestCore();
    await seedRooms(core, store);
    const r: any = await core.mem_search_planned({ query: "architecture auth", project: "proj", room: "bug", limit: 5 });
    expect(r.resolved_room).toBe("bug");
    expect(r.rounds[0].room).toBe("bug");
  });
});

describe("v0.7 mem_search room filter", () => {
  it("mem_searchFlat filters by room", async () => {
    const { core, store } = buildTestCore();
    await seedRooms(core, store);
    const all: any[] = await core.mem_searchFlat({ query: "content", limit: 10 });
    const roomOnly: any[] = await core.mem_searchFlat({ query: "content", limit: 10, room: "bug" });
    expect(all.length).toBeGreaterThan(roomOnly.length);
    for (const r of roomOnly) expect(r.room).toBe("bug");
  });
});

describe("v0.7 mem_session_export", () => {
  it("exports session as markdown with URIs", async () => {
    const { core } = buildTestCore();
    const started = await core.mem_session_start("proj", "tester");
    const sid = started.session_id;
    const saved = await core.mem_save(makeObsInput({ title: "Export me", type: "learning", content: "export content", project: "proj", session_id: sid }));
    const md = await core.mem_session_export(sid);
    expect(md).toContain(`# Session ${sid}`);
    expect(md).toContain(`- URI: ginapse://session/${sid}`);
    expect(md).toContain("- Project: proj");
    expect(md).toContain("- Agent: tester");
    expect(md).toContain("## Observations (1)");
    expect(md).toContain(`- URI: ginapse://obs/${saved.id}`);
    expect(md).toContain("export content");
  });

  it("throws for unknown session", async () => {
    const { core } = buildTestCore();
    await expect(core.mem_session_export("nope")).rejects.toThrow("Session nope not found");
  });
});

describe("v0.7 CompactResult carries uri", () => {
  it("search results include ginapse://obs/ URIs", async () => {
    const { core } = buildTestCore();
    const saved = await core.mem_save(makeObsInput({ title: "URI check", type: "discovery", content: "uri content", project: "p", session_id: "s" }));
    const r: any[] = await core.mem_searchFlat({ query: "uri content", limit: 5 });
    const hit = r.find(x => x.id === saved.id);
    expect(hit).toBeDefined();
    expect(hit.uri).toBe(`ginapse://obs/${saved.id}`);
  });
});
