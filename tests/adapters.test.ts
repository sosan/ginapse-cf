import { describe, it, expect, vi, beforeEach } from "vitest";

// D1Database touchSession uses D1's API surface:
// D1Result.meta.changes === 0 when no row matched

describe("D1Store.touchSession", () => {
  // These tests use a mock D1Database because the cloudflare adapter
  // is excluded from the node test environment (vitest.config.ts).
  // They will pass in full once @cloudflare/vitest-pool-workers is configured
  // (see hono-router-adoption change, task 6.1).

  it("returns true when session exists and last_activity is updated", async () => {
    const mockDb = {
      prepare: vi.fn().mockReturnValue({
        bind: vi.fn().mockReturnValue({
          run: vi.fn().mockResolvedValue({ meta: { changes: 1 } }),
        }),
      }),
    } as unknown as D1Database;

    const { D1Store } = await import("../src/adapters/cloudflare/D1Store.js");
    const store = new D1Store(mockDb);

    const result = await store.touchSession("session-001", 1700000000000);

    expect(result).toBe(true);
    expect(mockDb.prepare).toHaveBeenCalledWith(
      "UPDATE sessions SET last_activity = ? WHERE id = ?"
    );
  });

  it("returns false when session does not exist", async () => {
    const mockDb = {
      prepare: vi.fn().mockReturnValue({
        bind: vi.fn().mockReturnValue({
          run: vi.fn().mockResolvedValue({ meta: { changes: 0 } }),
        }),
      }),
    } as unknown as D1Database;

    const { D1Store } = await import("../src/adapters/cloudflare/D1Store.js");
    const store = new D1Store(mockDb);

    const result = await store.touchSession("nonexistent", 1700000000000);

    expect(result).toBe(false);
  });
});
