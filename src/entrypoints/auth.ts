// ─────────────────────────────────────────────
// Auth middlewares for ginapse-cf
// Split between public API (/api/*) and internal RPC (/internal/*)
// ─────────────────────────────────────────────

// ── Crypto helpers ──────────────────────────────────────────────────────

export async function sha256Hex(body: string): Promise<string> {
  const buf = await crypto.subtle.digest(
    "SHA-256",
    new TextEncoder().encode(body),
  );
  return [...new Uint8Array(buf)]
    .map(b => b.toString(16).padStart(2, "0"))
    .join("");
}

export async function hmacSha256(secret: string, message: string): Promise<string> {
  const key = await crypto.subtle.importKey(
    "raw",
    new TextEncoder().encode(secret),
    { name: "HMAC", hash: "SHA-256" },
    false,
    ["sign"],
  );
  const sig = await crypto.subtle.sign(
    "HMAC",
    key,
    new TextEncoder().encode(message),
  );
  return [...new Uint8Array(sig)]
    .map(b => b.toString(16).padStart(2, "0"))
    .join("");
}

// Constant-time string comparison.
// Uses the Workers runtime's crypto.subtle.timingSafeEqual when available (guaranteed
// constant-time — the JIT cannot speculate around it). Falls back to a manual byte-by-byte
// XOR loop for Node.js test environments where crypto.subtle is not available.
export async function timingSafeEqual(a: string, b: string): Promise<boolean> {
  const enc = new TextEncoder();
  const [ha, hb] = await Promise.all([
    crypto.subtle.digest("SHA-256", enc.encode(a)),
    crypto.subtle.digest("SHA-256", enc.encode(b)),
  ]);
  // crypto.subtle.timingSafeEqual works on ArrayBuffer — both ha/hb are from digest()
  if (typeof crypto.subtle.timingSafeEqual === "function") {
    return crypto.subtle.timingSafeEqual(ha, hb);
  }
  // Node.js fallback (test env) — manual constant-time XOR loop
  const aBytes = new Uint8Array(ha);
  const bBytes = new Uint8Array(hb);
  return timingSafeEqualBytes(aBytes, bBytes);
}

function timingSafeEqualBytes(a: Uint8Array, b: Uint8Array): boolean {
  if (a.byteLength !== b.byteLength) return false;
  let diff = 0;
  for (let i = 0; i < a.byteLength; i++) {
    diff |= a[i] ^ b[i];
  }
  return diff === 0;
}

export async function canonicalRequest(
  timestamp: string,
  method: string,
  path: string,
  body: string,
): Promise<string> {
  const bodyHash = await sha256Hex(body);
  return `${timestamp}\n${method.toUpperCase()}\n${path}\n${bodyHash}`;
}

// ── Error envelope ──────────────────────────────────────────────────────

export function jsonError(
  code: string,
  message: string,
  status: number,
): Response {
  return new Response(
    JSON.stringify({
      error: {
        code,
        message,
        requestId: crypto.randomUUID(),
        ts: Date.now(),
      },
    }),
    { status, headers: { "Content-Type": "application/json" } },
  );
}

// ── Middleware factories ────────────────────────────────────────────────

/**
 * Bearer-token auth for public API routes (/api/*).
 * No-ops when token is unset (dev mode).
 */
export function tokenAuth(token: string | undefined) {
  return async (req: Request): Promise<Response | null> => {
    if (!token) return null; // dev mode: no auth
    const provided = req.headers.get("Authorization")?.replace("Bearer ", "").trim() ?? "";
    if (!await timingSafeEqual(provided, token)) {
      return jsonError("unauthorized", "Invalid or missing token", 401);
    }
    return null; // pass through
  };
}

/**
 * HMAC-over-canonical-request auth for internal RPC routes (/internal/*).
 * Also performs defense-in-depth Host-header check.
 *
 * - Bypasses entirely when hmacSecret is falsy (local dev).
 * - Returns 404 if Host header matches the configured public hostname.
 * - Returns 401 if timestamp is outside ±60s window.
 * - Returns 401 if HMAC signature is invalid.
 *
 * Secret rotation: when `previousSecret` is provided, a signature valid against
 * EITHER `hmacSecret` (current) OR `previousSecret` is accepted. This permits
 * zero-downtime rotation — see the rotation procedure in the internal-rpc-auth spec.
 */
export function requireInternalBinding(
  hmacSecret: string | undefined,
  publicHost: string | undefined,
  previousSecret?: string | undefined,
) {
  return async (req: Request): Promise<Response | null> => {
    // Local dev bypass — no secret configured
    if (!hmacSecret) return null;

    // Defense-in-depth: Host header check
    const host = req.headers.get("Host");
    if (host && matchesPublicHost(host, publicHost)) {
      return jsonError("host_blocked", "Internal route not accessible publicly", 404);
    }

    // HMAC headers check
    const timestamp = req.headers.get("X-Ginapse-Internal-Timestamp");
    const signature = req.headers.get("X-Ginapse-Internal-Signature");
    if (!timestamp || !signature) {
      return jsonError("hmac_missing", "Missing HMAC headers", 401);
    }

    const ts = parseInt(timestamp, 10);
    if (isNaN(ts) || Math.abs(ts - Math.floor(Date.now() / 1000)) > 60) {
      return jsonError("hmac_expired", "Timestamp outside valid window", 401);
    }

    // Clone body before reading (body is consumed once)
    const body = await req.clone().text();
    const path = new URL(req.url).pathname;
    const canonical = await canonicalRequest(timestamp, req.method, path, body);
    const providedSig = signature.toLowerCase();

    // Validate against the current secret first, then the previous secret (if set).
    // Both comparisons use timingSafeEqual to stay constant-time.
    const expectedCurrent = await hmacSha256(hmacSecret, canonical);
    let valid = await timingSafeEqual(providedSig, expectedCurrent.toLowerCase());
    if (!valid && previousSecret) {
      const expectedPrevious = await hmacSha256(previousSecret, canonical);
      valid = await timingSafeEqual(providedSig, expectedPrevious.toLowerCase());
    }
    if (!valid) {
      return jsonError("hmac_invalid", "HMAC signature mismatch", 401);
    }

    return null; // pass through
  };
}

function matchesPublicHost(host: string, configuredHost: string | undefined): boolean {
  if (!configuredHost) {
    // Default: block any .workers.dev host
    return host.endsWith(".workers.dev");
  }
  return host === configuredHost;
}
