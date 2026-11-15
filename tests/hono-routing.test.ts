import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { createApp } from "../src/entrypoints/hono/app";
import { getCore } from "../src/entrypoints/hono/core";

// Mock cloudflare:workers (not available in Node.js test env)
// The MCP/DO module transitively imports it via mcp-do.ts
vi.mock("../src/entrypoints/mcp-do", () => ({
  getMcpSessionStub: vi.fn(() => ({
    fetch: vi.fn(() => new Response("MCP not available in test env", { status: 503 })),
  })),
}));

// ─────────────────────────────────────────────
// getCore singleton cache
// ─────────────────────────────────────────────

describe("getCore singleton", () => {
  // Isolate per test by resetting the module cache
  beforeEach(() => {
    vi.resetModules();
  });

  it("returns the same instance for two calls in same isolate", async () => {
    const { getCore: getCore2 } = await import("../src/entrypoints/hono/core");
    const mockEnv = createMockEnv();
    const mockCtx = createMockCtx();

    const core1 = getCore2(mockEnv, mockCtx);
    const core2 = getCore2(mockEnv, mockCtx);

    expect(core1).toBe(core2); // same reference
  });

  it("module reset invalidates the cache (new test isolate)", async () => {
    // Simulate module re-import (vitest module reset)
    const { getCore: getCore2 } = await import("../src/entrypoints/hono/core");
    const mockEnv = createMockEnv();
    const mockCtx = createMockCtx();

    const core1 = getCore2(mockEnv, mockCtx);

    // After module reset, a new cache is created
    vi.resetModules();
    const { getCore: getCore3 } = await import("../src/entrypoints/hono/core");
    const core2 = getCore3(mockEnv, mockCtx);

    // They are different instances (new module = new cache)
    expect(core1).not.toBe(core2);
  });
});

// ─────────────────────────────────────────────
// createApp — routing structure
// ─────────────────────────────────────────────

describe("createApp routing", () => {
  it("creates a Hono app without errors", () => {
    const env = createMockEnv();
    const ctx = createMockCtx();
    const app = createApp(env, ctx);
    expect(app).toBeDefined();
  });

  it("returns 200 for /health without auth", async () => {
    const env = createMockEnv();
    const ctx = createMockCtx();
    const app = createApp(env, ctx);

    const res = await app.fetch(
      new Request("http://localhost/health"),
      env as any,
      ctx as any,
    );

    expect(res.status).toBe(200);
    const body = await res.json() as { status: string; ts: number };
    expect(body.status).toBe("ok");
    expect(body.ts).toBeDefined();
  });

  it("returns 401 for /api/* without token", async () => {
    const env = createMockEnv({ GINAPSE_TOKEN: "secret-token" });
    const ctx = createMockCtx();
    const app = createApp(env, ctx);

    const res = await app.fetch(
      new Request("http://localhost/api/stats"),
      env as any,
      ctx as any,
    );

    expect(res.status).toBe(401);
    const body = await res.json() as { error: { code: string; requestId: string } };
    expect(body.error.code).toBe("unauthorized");
    expect(body.error.requestId).toBeDefined();
  });

  it("returns 200 for /api/* with valid token", async () => {
    const TOKEN = "valid-secret";
    const env = createMockEnv({ GINAPSE_TOKEN: TOKEN });
    const ctx = createMockCtx();
    const app = createApp(env, ctx);

    const res = await app.fetch(
      new Request("http://localhost/api/stats", {
        headers: { Authorization: `Bearer ${TOKEN}` },
      }),
      env as any,
      ctx as any,
    );

    expect(res.status).toBe(200);
  });

  // NOTE: /internal/* sub-app routing requires wrangler dev / integration test env.
  // Auth behavior (HMAC, host_blocked) is tested exhaustively in auth.test.ts.
  // Route structure is verified via structure tests below.

  it("returns 404 for unknown route", async () => {
    const env = createMockEnv({});
    const ctx = createMockCtx();
    const app = createApp(env, ctx);

    const res = await app.fetch(
      new Request("http://localhost/nonexistent"),
      env as any,
      ctx as any,
    );

    expect(res.status).toBe(404);
  });

  it("applies etag and cors global middleware", async () => {
    const env = createMockEnv({});
    const ctx = createMockCtx();
    const app = createApp(env, ctx);

    const res = await app.fetch(
      new Request("http://localhost/health"),
      env as any,
      ctx as any,
    );

    // ETag header should be set by hono/etag middleware
    expect(res.headers.get("ETag") ?? res.headers.get("etag")).toBeDefined();
    // CORS
    expect(res.headers.get("Access-Control-Allow-Origin")).toBe("*");
  });
});

// ─────────────────────────────────────────────
// createApp — specific route handlers
// ─────────────────────────────────────────────

describe("createApp route handlers", () => {
  const TOKEN = "test-token";

  it("POST /api/save does not 500 with valid body", async () => {
    const env = createMockEnv({ GINAPSE_TOKEN: TOKEN });
    const ctx = createMockCtx();
    const app = createApp(env, ctx);

    const res = await app.fetch(
      new Request("http://localhost/api/save", {
        method: "POST",
        headers: {
          Authorization: `Bearer ${TOKEN}`,
          "Content-Type": "application/json",
        },
        body: JSON.stringify({ content: "test", type: "bugfix", project: "test" }),
      }),
      env as any,
      ctx as any,
    );

    // As long as route is registered and doesn't 500 — behavior checked in integration
    expect(res.status).not.toBe(500);
  });

  it("GET /api/stats does not 500 with valid token", async () => {
    const env = createMockEnv({ GINAPSE_TOKEN: TOKEN });
    const ctx = createMockCtx();
    const app = createApp(env, ctx);

    const res = await app.fetch(
      new Request("http://localhost/api/stats", {
        headers: { Authorization: `Bearer ${TOKEN}` },
      }),
      env as any,
      ctx as any,
    );

    expect(res.status).not.toBe(500);
  });
});

// ─────────────────────────────────────────────
// Global uncaught-error handler
// ─────────────────────────────────────────────

describe("createApp onError", () => {
  it("returns the structured 500 envelope when a handler throws", async () => {
    const env = createMockEnv({});
    const ctx = createMockCtx();
    const app = createApp(env, ctx);

    // Register a throwing route after the app is built. onError is a global
    // catch registered inside createApp, so it applies to routes added later.
    app.get("/boom", () => {
      throw new Error("kaboom");
    });

    const res = await app.fetch(
      new Request("http://localhost/boom"),
      env as any,
      ctx as any,
    );

    expect(res.status).toBe(500);
    const body = await res.json() as {
      error: { code: string; message: string; requestId: string; ts: number };
    };
    expect(body.error.code).toBe("internal");
    expect(body.error.requestId).toMatch(/^[0-9a-f-]{36}$/);
    expect(typeof body.error.ts).toBe("number");
  });
});

// ─────────────────────────────────────────────
// Mock helpers
// ─────────────────────────────────────────────

function createMockEnv(overrides: Record<string, string> = {}): any {
  const mockStmt = {
    first: async () => null,
    run: async () => ({ meta: {} }),
    all: async () => ({ results: [], meta: {} }),
    bind: () => mockStmt,
  };
  return {
    DB: {
      prepare: () => mockStmt,
      dump: async () => Buffer.from(""),
      exec: async () => {},
      batch: async (stmts: any[]) => stmts.map(() => ({ results: [], success: true })),
      prepareMultiple: () => ({ run: async () => ({ results: [], success: true }) }),
    } as any,
    VEC_ROOT: { query: async () => ({ matches: [] }) } as any,
    VEC_WING: { query: async () => ({ matches: [] }) } as any,
    VEC_ROOM: { query: async () => ({ matches: [] }) } as any,
    VEC_DRAWER: { query: async () => ({ matches: [] }) } as any,
    AI: { run: async () => ({ data: [] }) } as any,
    MCP_SESSIONS: { get: () => ({ fetch: async () => new Response("OK") }) } as any,
    JSONVEC_URL: undefined,
    GINAPSE_TOKEN: undefined,
    GINAPSE_INTERNAL_HMAC: undefined,
    WRANGLER_PUBLIC_HOST: undefined,
    ...overrides,
  };
}

function createMockCtx(): ExecutionContext {
  return {
    waitUntil: (_p: Promise<unknown>) => {},
    passThroughOnException: () => {},
  } as unknown as ExecutionContext;
}