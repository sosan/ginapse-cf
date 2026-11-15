import { describe, it, expect } from "vitest";
import { TOOL_REGISTRY } from "../src/mcp/tools";
import { ZodError } from "zod";

// ─────────────────────────────────────────────
// Tool schema validation
// Ensures every tool's Zod schema correctly
// accepts valid input and rejects invalid input
// ─────────────────────────────────────────────

describe("TOOL_REGISTRY", () => {
  it("exports exactly 29 tools", () => {
    expect(Object.keys(TOOL_REGISTRY).length).toBe(29);
  });

  it("every tool has a non-empty description", () => {
    for (const [name, def] of Object.entries(TOOL_REGISTRY)) {
      expect(def.description.length, `${name} missing description`).toBeGreaterThan(10);
    }
  });
});

describe("mem_save schema", () => {
  const { schema } = TOOL_REGISTRY.mem_save;

  it("accepts valid minimal input", () => {
    expect(() => schema.parse({
      title: "Test",
      type: "bugfix",
      content: "What happened",
      project: "my-project",
      session_id: "sess-001",
    })).not.toThrow();
  });

  it("defaults scope to project", () => {
    const result = schema.parse({
      title: "T", type: "decision", content: "C",
      project: "p", session_id: "s",
    });
    expect(result.scope).toBe("project");
  });

  it("defaults capture_prompt to true", () => {
    const result = schema.parse({
      title: "T", type: "learning", content: "C",
      project: "p", session_id: "s",
    });
    expect(result.capture_prompt).toBe(true);
  });

  it("rejects invalid type", () => {
    expect(() => schema.parse({
      title: "T", type: "invalid_type", content: "C",
      project: "p", session_id: "s",
    })).toThrow(ZodError);
  });

  it("rejects missing required fields", () => {
    expect(() => schema.parse({ title: "T" })).toThrow(ZodError);
  });

  it("rejects empty title", () => {
    expect(() => schema.parse({
      title: "", type: "bugfix", content: "C",
      project: "p", session_id: "s",
    })).toThrow(ZodError);
  });

  it("accepts all valid ObsTypes", () => {
    const types = ["bugfix", "architecture", "decision", "pattern", "config", "discovery", "learning"];
    for (const type of types) {
      expect(() => schema.parse({
        title: "T", type, content: "C", project: "p", session_id: "s",
      })).not.toThrow();
    }
  });
});

describe("mem_search schema", () => {
  const { schema } = TOOL_REGISTRY.mem_search;

  it("accepts minimal input", () => {
    expect(() => schema.parse({ query: "auth" })).not.toThrow();
  });

  it("defaults limit to 10", () => {
    const result = schema.parse({ query: "test" });
    expect(result.limit).toBe(10);
  });

  it("rejects limit > 50", () => {
    expect(() => schema.parse({ query: "test", limit: 100 })).toThrow(ZodError);
  });

  it("rejects empty query", () => {
    expect(() => schema.parse({ query: "" })).toThrow(ZodError);
  });
});

describe("mem_judge schema", () => {
  const { schema } = TOOL_REGISTRY.mem_judge;

  it("requires winner_id, loser_id, reason", () => {
    expect(() => schema.parse({
      winner_id: "a", loser_id: "b", reason: "a is better",
    })).not.toThrow();
  });

  it("rejects missing reason", () => {
    expect(() => schema.parse({ winner_id: "a", loser_id: "b" })).toThrow(ZodError);
  });
});

describe("mem_related schema", () => {
  const { schema } = TOOL_REGISTRY.mem_related;

  it("defaults maxDepth=2, minStrength=0.2", () => {
    const result = schema.parse({ id: "obs-001" });
    expect(result.max_depth).toBe(2);
    expect(result.min_strength).toBe(0.2);
  });

  it("rejects maxDepth > 4", () => {
    expect(() => schema.parse({ id: "x", max_depth: 10 })).toThrow(ZodError);
  });
});

describe("mem_suggest_topic_key schema", () => {
  const { schema } = TOOL_REGISTRY.mem_suggest_topic_key;

  it("accepts valid type + title", () => {
    expect(() => schema.parse({ type: "architecture", title: "Auth model" })).not.toThrow();
  });

  it("rejects empty title", () => {
    expect(() => schema.parse({ type: "bugfix", title: "" })).toThrow(ZodError);
  });
});

describe("mem_delete schema", () => {
  const { schema } = TOOL_REGISTRY.mem_delete;

  it("defaults hard to false", () => {
    const result = schema.parse({ id: "obs-001" });
    expect(result.hard).toBe(false);
  });

  it("accepts hard=true", () => {
    const result = schema.parse({ id: "obs-001", hard: true });
    expect(result.hard).toBe(true);
  });
});

describe("mem_session_summary schema", () => {
  const { schema } = TOOL_REGISTRY.mem_session_summary;

  it("accepts full summary", () => {
    expect(() => schema.parse({
      session_id: "sess-001",
      project: "my-project",
      goal: "Refactor auth",
      discoveries: "JWT is easier than OAuth2 for this case",
      accomplished: "Moved to RS256",
      next_steps: "Update docs",
      files: "src/auth/jwt.ts, src/auth/keys.ts",
    })).not.toThrow();
  });

  it("requires only session_id and project", () => {
    expect(() => schema.parse({
      session_id: "sess-001",
      project: "my-project",
    })).not.toThrow();
  });
});
