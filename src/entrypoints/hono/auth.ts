// Re-export auth utilities from auth-split-public-internal (archived 2026-06-30)
// Plus Hono-compatible middleware wrappers for use in hono/app.ts

import type { Context, Next } from "hono";
import {
  sha256Hex,
  hmacSha256,
  timingSafeEqual,
  canonicalRequest,
  jsonError,
  tokenAuth as _tokenAuth,
  requireInternalBinding as _requireInternalBinding,
} from "../auth";

export { sha256Hex, hmacSha256, timingSafeEqual, canonicalRequest, jsonError };

// ── Hono middleware wrappers ──────────────────────────────────────────────

export function tokenAuth(token: string | undefined) {
  const base = _tokenAuth(token);
  return async (_c: Context, next: Next): Promise<Response | void> => {
    const result = await base(_c.req.raw);
    if (result) return result;
    return next();
  };
}

export function requireInternalBinding(
  secret: string | undefined,
  publicHost: string | undefined,
  previousSecret?: string | undefined,
) {
  const base = _requireInternalBinding(secret, publicHost, previousSecret);
  return async (_c: Context, next: Next): Promise<Response | void> => {
    const result = await base(_c.req.raw);
    if (result) return result;
    return next();
  };
}
