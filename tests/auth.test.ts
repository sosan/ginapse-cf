import { describe, it, expect } from "vitest";
import {
  sha256Hex,
  hmacSha256,
  timingSafeEqual,
  canonicalRequest,
  jsonError,
  tokenAuth,
  requireInternalBinding,
} from "../src/entrypoints/auth";

// ─────────────────────────────────────────────
// sha256Hex
// ─────────────────────────────────────────────

describe("sha256Hex", () => {
  it("returns the known SHA-256 of empty string", async () => {
    const hash = await sha256Hex("");
    expect(hash).toBe("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
  });

  it("returns consistent hash for same input", async () => {
    const a = await sha256Hex("hello world");
    const b = await sha256Hex("hello world");
    expect(a).toBe(b);
  });

  it("returns different hashes for different inputs", async () => {
    const a = await sha256Hex("hello");
    const b = await sha256Hex("world");
    expect(a).not.toBe(b);
  });
});

// ─────────────────────────────────────────────
// hmacSha256
// ─────────────────────────────────────────────

describe("hmacSha256", () => {
  it("is deterministic for same key and message", async () => {
    const a = await hmacSha256("secret-key", "hello world");
    const b = await hmacSha256("secret-key", "hello world");
    expect(a).toBe(b);
  });

  it("produces different output for different keys", async () => {
    const a = await hmacSha256("key1", "hello world");
    const b = await hmacSha256("key2", "hello world");
    expect(a).not.toBe(b);
  });

  it("produces different output for different messages", async () => {
    const a = await hmacSha256("secret", "hello");
    const b = await hmacSha256("secret", "world");
    expect(a).not.toBe(b);
  });
});

// ─────────────────────────────────────────────
// timingSafeEqual
// ─────────────────────────────────────────────

describe("timingSafeEqual", () => {
  it("returns true for equal strings", async () => {
    expect(await timingSafeEqual("abc123", "abc123")).toBe(true);
  });

  it("returns false for different strings of same length", async () => {
    expect(await timingSafeEqual("abc123", "xyz123")).toBe(false);
  });

  it("returns false for different lengths", async () => {
    expect(await timingSafeEqual("abc", "abcd")).toBe(false);
  });

  it("returns false for empty vs non-empty", async () => {
    expect(await timingSafeEqual("", "a")).toBe(false);
    expect(await timingSafeEqual("a", "")).toBe(false);
  });
});

// ─────────────────────────────────────────────
// jsonError
// ─────────────────────────────────────────────

describe("jsonError", () => {
  it("returns a Response with the right status and body", async () => {
    const resp = jsonError("unauthorized", "Invalid token", 401);
    expect(resp.status).toBe(401);
    const body = await resp.json();
    expect(body).toEqual({
      error: {
        code: "unauthorized",
        message: "Invalid token",
        requestId: expect.stringMatching(/^[0-9a-f-]{36}$/),
        ts: expect.any(Number),
      },
    });
  });

  it("uses correct Content-Type", () => {
    const resp = jsonError("hmac_invalid", "bad sig", 401);
    expect(resp.headers.get("Content-Type")).toBe("application/json");
  });
});

// ─────────────────────────────────────────────
// tokenAuth
// ─────────────────────────────────────────────

describe("tokenAuth", () => {
  const VALID_TOKEN = "secret-token";

  it("passes through (returns null) when token matches", async () => {
    const mw = tokenAuth(VALID_TOKEN);
    const req = new Request("http://localhost/api/save", {
      headers: { Authorization: `Bearer ${VALID_TOKEN}` },
    });
    const result = await mw(req);
    expect(result).toBeNull();
  });

  it("returns 401 when token does not match", async () => {
    const mw = tokenAuth(VALID_TOKEN);
    const req = new Request("http://localhost/api/save", {
      headers: { Authorization: "Bearer wrong-token" },
    });
    const result = await mw(req);
    expect(result?.status).toBe(401);
  });

  it("returns 401 when Authorization header is missing", async () => {
    const mw = tokenAuth(VALID_TOKEN);
    const req = new Request("http://localhost/api/save");
    const result = await mw(req);
    expect(result?.status).toBe(401);
  });

  it("passes through (no-op) when token is undefined (dev mode)", async () => {
    const mw = tokenAuth(undefined);
    const req = new Request("http://localhost/api/save");
    const result = await mw(req);
    expect(result).toBeNull();
  });

  it("passes through when token is empty string (treated as unset)", async () => {
    const mw = tokenAuth("");
    const req = new Request("http://localhost/api/save");
    const result = await mw(req);
    expect(result).toBeNull();
  });
});

// ─────────────────────────────────────────────
// requireInternalBinding
// ─────────────────────────────────────────────

describe("requireInternalBinding", () => {
  const SECRET = "hmac-secret-123";
  const PUBLIC_HOST = "ginapse.example.workers.dev";

  it("passes through when secret is undefined (dev mode)", async () => {
    const mw = requireInternalBinding(undefined, undefined);
    const req = new Request("http://localhost/internal/mem/health");
    const result = await mw(req);
    expect(result).toBeNull();
  });

  it("returns null when HMAC headers are valid", async () => {
    const timestamp = String(Math.floor(Date.now() / 1000));
    const path = "/internal/mem/health";
    const body = "";
    const canonical = await canonicalRequest(timestamp, "GET", path, body);
    const sig = await hmacSha256(SECRET, canonical);

    const mw = requireInternalBinding(SECRET, PUBLIC_HOST);
    const req = new Request(`http://localhost${path}`, {
      method: "GET",
      headers: {
        "X-Ginapse-Internal-Timestamp": timestamp,
        "X-Ginapse-Internal-Signature": sig,
      },
    });
    const result = await mw(req);
    expect(result).toBeNull();
  });

  it("returns 401 hmac_missing when timestamp header is missing", async () => {
    const mw = requireInternalBinding(SECRET, PUBLIC_HOST);
    const req = new Request("http://localhost/internal/mem/health", {
      headers: { "X-Ginapse-Internal-Signature": "abc" },
    });
    const result = await mw(req);
    expect(result?.status).toBe(401);
    const body = await (result as Response).json() as { error: { code: string } };
    expect(body.error.code).toBe("hmac_missing");
  });

  it("returns 401 hmac_missing when signature header is missing", async () => {
    const mw = requireInternalBinding(SECRET, PUBLIC_HOST);
    const req = new Request("http://localhost/internal/mem/health", {
      headers: { "X-Ginapse-Internal-Timestamp": String(Math.floor(Date.now() / 1000)) },
    });
    const result = await mw(req);
    expect(result?.status).toBe(401);
    const body = await (result as Response).json() as { error: { code: string } };
    expect(body.error.code).toBe("hmac_missing");
  });

  it("returns 401 hmac_expired when timestamp is stale", async () => {
    const staleTimestamp = String(Math.floor(Date.now() / 1000) - 120); // 2 min ago
    const path = "/internal/mem/health";
    const body = "";
    const canonical = await canonicalRequest(staleTimestamp, "GET", path, body);
    const sig = await hmacSha256(SECRET, canonical);

    const mw = requireInternalBinding(SECRET, PUBLIC_HOST);
    const req = new Request(`http://localhost${path}`, {
      method: "GET",
      headers: {
        "X-Ginapse-Internal-Timestamp": staleTimestamp,
        "X-Ginapse-Internal-Signature": sig,
      },
    });
    const result = await mw(req);
    expect(result?.status).toBe(401);
    const body2 = await (result as Response).json() as { error: { code: string } };
    expect(body2.error.code).toBe("hmac_expired");
  });

  it("returns 401 hmac_invalid when signature is wrong", async () => {
    const timestamp = String(Math.floor(Date.now() / 1000));
    const mw = requireInternalBinding(SECRET, PUBLIC_HOST);
    const req = new Request("http://localhost/internal/mem/health", {
      method: "GET",
      headers: {
        "X-Ginapse-Internal-Timestamp": timestamp,
        "X-Ginapse-Internal-Signature": "wrongsignature0000000000000000000000000000000000000000000",
      },
    });
    const result = await mw(req);
    expect(result?.status).toBe(401);
    const body = await (result as Response).json() as { error: { code: string } };
    expect(body.error.code).toBe("hmac_invalid");
  });

  it("accepts a signature valid against the previous secret during rotation", async () => {
    const OLD_SECRET = "old-hmac-secret";
    const NEW_SECRET = "new-hmac-secret";
    const timestamp = String(Math.floor(Date.now() / 1000));
    const path = "/internal/mem/health";
    const canonical = await canonicalRequest(timestamp, "GET", path, "");
    // Caller still signs with the OLD secret
    const sig = await hmacSha256(OLD_SECRET, canonical);

    // Current = NEW, previous = OLD
    const mw = requireInternalBinding(NEW_SECRET, PUBLIC_HOST, OLD_SECRET);
    const req = new Request(`http://localhost${path}`, {
      method: "GET",
      headers: {
        "X-Ginapse-Internal-Timestamp": timestamp,
        "X-Ginapse-Internal-Signature": sig,
      },
    });
    const result = await mw(req);
    expect(result).toBeNull();
  });

  it("returns 401 when signature matches neither current nor previous secret", async () => {
    const timestamp = String(Math.floor(Date.now() / 1000));
    const path = "/internal/mem/health";
    const canonical = await canonicalRequest(timestamp, "GET", path, "");
    const sig = await hmacSha256("some-other-secret", canonical);

    const mw = requireInternalBinding("current-secret", PUBLIC_HOST, "previous-secret");
    const req = new Request(`http://localhost${path}`, {
      method: "GET",
      headers: {
        "X-Ginapse-Internal-Timestamp": timestamp,
        "X-Ginapse-Internal-Signature": sig,
      },
    });
    const result = await mw(req);
    expect(result?.status).toBe(401);
    const body = await (result as Response).json() as { error: { code: string } };
    expect(body.error.code).toBe("hmac_invalid");
  });

  it("returns 404 host_blocked when Host matches public hostname", async () => {
    const timestamp = String(Math.floor(Date.now() / 1000));
    const sig = "a".repeat(64);
    const mw = requireInternalBinding(SECRET, PUBLIC_HOST);
    const req = new Request("http://localhost/internal/mem/health", {
      headers: {
        Host: PUBLIC_HOST,
        "X-Ginapse-Internal-Timestamp": timestamp,
        "X-Ginapse-Internal-Signature": sig,
      },
    });
    const result = await mw(req);
    expect(result?.status).toBe(404);
    const body = await (result as Response).json() as { error: { code: string } };
    expect(body.error.code).toBe("host_blocked");
  });

  it("passes through when Host is set but does not match public hostname", async () => {
    const timestamp = String(Math.floor(Date.now() / 1000));
    // Use an absolute URL so pathname extraction is correct
    const urlStr = "http://localhost/internal/mem/health";
    const path = new URL(urlStr).pathname; // "/internal/mem/health"
    const body = "";
    const canonical = await canonicalRequest(timestamp, "GET", path, body);
    const sig = await hmacSha256(SECRET, canonical);

    // publicHost is different.example.com, but the request Host is other.example.com → not blocked
    const mw = requireInternalBinding(SECRET, "different.example.com");
    const req = new Request(urlStr, {
      method: "GET",
      headers: {
        Host: "other.example.com",
        "X-Ginapse-Internal-Timestamp": timestamp,
        "X-Ginapse-Internal-Signature": sig,
      },
    });
    const result = await mw(req);
    expect(result).toBeNull();
  });
});

// ─────────────────────────────────────────────
// canonicalRequest
// ─────────────────────────────────────────────

describe("canonicalRequest", () => {
  it("produces expected format", async () => {
    const result = await canonicalRequest(
      "1700000000",
      "GET",
      "/internal/mem/health",
      "",
    );
    expect(result).toBe(
      "1700000000\nGET\n/internal/mem/health\ne3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
    );
  });

  it("uppercases the method", async () => {
    const result = await canonicalRequest("1700000000", "get", "/path", "");
    expect(result).toBe(
      "1700000000\nGET\n/path\ne3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
    );
  });

  it("round-trips: sign then verify produces same sig", async () => {
    const timestamp = "1700000000";
    const method = "POST";
    const path = "/internal/mem/session/start";
    const body = JSON.stringify({ project: "myapp" });
    const canonical = await canonicalRequest(timestamp, method, path, body);
    const sig = await hmacSha256("test-secret", canonical);
    // Verify: recompute canonical from same inputs and sig
    const canonical2 = await canonicalRequest(timestamp, method, path, body);
    const sig2 = await hmacSha256("test-secret", canonical2);
    expect(sig).toBe(sig2);
  });
});
