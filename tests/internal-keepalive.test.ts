import { describe, it, expect, vi, beforeEach } from "vitest";

// Mock cloudflare:workers (transitively imported via mcp-do → core)
vi.mock("../src/entrypoints/mcp-do", () => ({
  getMcpSessionStub: vi.fn(),
}));

// Stub getCore so the keep-alive handler reaches a "known" session without
// needing real CF bindings. mem_session_keep_alive always succeeds here.
const keepAliveStub = vi.fn(async (_id: string) => ({
  expires_at: Date.now() + 30 * 60 * 1000,
}));

vi.mock("../src/entrypoints/hono/core", () => ({
  getCore: vi.fn(() => ({
    mem_session_keep_alive: keepAliveStub,
  })),
}));

import { createInternalApp } from "../src/entrypoints/hono/internal";

function mockEnv(): any {
  return {
    // HMAC unset → dev bypass, so we can hit /internal/* without signing
    GINAPSE_INTERNAL_HMAC: undefined,
    WRANGLER_PUBLIC_HOST: undefined,
    GINAPSE_INTERNAL_HMAC_PREVIOUS: undefined,
  };
}

function mockCtx(): ExecutionContext {
  return { waitUntil: () => {}, passThroughOnException: () => {} } as unknown as ExecutionContext;
}

function keepAliveReq(sessionId: string): Request {
  return new Request("http://localhost/mem/session/keep-alive", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ session_id: sessionId }),
  });
}

describe("keep-alive rate limit", () => {
  beforeEach(() => {
    keepAliveStub.mockClear();
  });

  it("rejects a second call within 60s with 429 and does not extend the session", async () => {
    const env = mockEnv();
    const ctx = mockCtx();
    const app = createInternalApp(env, ctx);
    const sessionId = `sess-${crypto.randomUUID()}`;

    const first = await app.fetch(keepAliveReq(sessionId), env, ctx);
    expect(first.status).toBe(200);
    const firstBody = await first.json() as { ok: boolean; expires_at: number };
    expect(firstBody.ok).toBe(true);

    const second = await app.fetch(keepAliveReq(sessionId), env, ctx);
    expect(second.status).toBe(429);
    const secondBody = await second.json() as { error: { code: string } };
    expect(secondBody.error.code).toBe("rate_limited");

    // The rejected call must NOT have touched the session (core not called twice)
    expect(keepAliveStub).toHaveBeenCalledTimes(1);
  });

  it("allows calls for different session_ids independently", async () => {
    const env = mockEnv();
    const ctx = mockCtx();
    const app = createInternalApp(env, ctx);

    const a = await app.fetch(keepAliveReq(`a-${crypto.randomUUID()}`), env, ctx);
    const b = await app.fetch(keepAliveReq(`b-${crypto.randomUUID()}`), env, ctx);

    expect(a.status).toBe(200);
    expect(b.status).toBe(200);
  });
});
