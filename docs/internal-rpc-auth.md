# Internal RPC Auth — HMAC Contract

> **Version:** v0.6
> **Consumer:** proxy-llms
> **Provider:** ginapse-cf

## Trust Model

`/internal/*` routes are protected by two layers:

1. **Network isolation** — Cloudflare service bindings route traffic internally; it never leaves the Cloudflare network.
2. **HMAC-SHA256** — Even if a binding is misconfigured, requests must be signed.

## Required Headers

Every request to `/internal/*` must include:

| Header | Format | Notes |
|--------|--------|-------|
| `X-Ginapse-Internal-Timestamp` | Unix seconds (integer) | Must be within ±60s of server time |
| `X-Ginapse-Internal-Signature` | Lowercase hex string | HMAC-SHA256, 64 chars |

## Canonical Request String

To compute the HMAC, build the canonical request like this:

```
{timestamp}\n{METHOD}\n{PATH}\n{SHA256_HEX(body)}
```

Where:
- `timestamp`: unix seconds (integer), must match the header
- `METHOD`: HTTP method in **uppercase** (`GET`, `POST`)
- `PATH`: request path **without query string** (e.g. `/internal/mem/health`, not `/internal/mem/context?project=foo`)
- `SHA256_HEX(body)`: lowercase hex SHA-256 of the raw request body bytes. For empty body: `e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855`

## HMAC Computation

```typescript
async function computeHmac(secret: string, timestamp: string, method: string, path: string, body: string): Promise<string> {
  const bodyHash = await sha256Hex(body);
  const canonical = `${timestamp}\n${method.toUpperCase()}\n${path}\n${bodyHash}`;
  return await hmacSha256(secret, canonical);
}

async function sha256Hex(text: string): Promise<string> {
  const buf = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text));
  return [...new Uint8Array(buf)].map(b => b.toString(16).padStart(2, "0")).join("");
}
```

## proxy-llms Integration Snippet

```typescript
// In proxy-llms — sign and forward a request to ginapse /internal/*
async function ginapseInternalFetch(
  ginapseBinding: Fetcher, // the GINAPSE service binding
  path: string,
  method: string,
  body: object | null,
): Promise<Response> {
  const timestamp = String(Math.floor(Date.now() / 1000));
  const bodyStr = body ? JSON.stringify(body) : "";
  const bodyHash = await sha256Hex(bodyStr);
  const canonical = `${timestamp}\n${method.toUpperCase()}\n${path}\n${bodyHash}`;
  const sig = await hmacSha256(process.env.GINAPSE_INTERNAL_HMAC!, canonical);

  return ginapseBinding.fetch(
    `https://internal${path}`,
    {
      method,
      headers: {
        "Content-Type": "application/json",
        "X-Ginapse-Internal-Timestamp": timestamp,
        "X-Ginapse-Internal-Signature": sig,
      },
      body: bodyStr || undefined,
    }
  );
}
```

## Stable Error Codes

All auth failures return:

```json
{ "error": { "code": "<code>", "message": "...", "requestId": "uuid" } }
```

| HTTP Status | `code` | When |
|---|---|---|
| 401 | `hmac_missing` | Missing `X-Ginapse-Internal-Timestamp` or `X-Ginapse-Internal-Signature` header |
| 401 | `hmac_expired` | Timestamp outside ±60s window |
| 401 | `hmac_invalid` | HMAC signature mismatch |
| 404 | `host_blocked` | `Host` header matches public hostname (public exposure guard) |

## Local Development

In local dev (`wrangler dev`), HMAC validation is **bypassed** when `GINAPSE_INTERNAL_HMAC` is unset. This means you can call `/internal/*` without signing.

Set the secret to bypass in production:

```bash
wrangler secret put GINAPSE_INTERNAL_HMAC
# paste the same secret used by proxy-llms
```

## Defense-in-Depth: Host Header

If a request reaches `/internal/*` with a `Host` header matching the configured public hostname (e.g. `ginapse.example.workers.dev`), it returns 404. This guards against accidental public exposure if the worker is deployed without binding-level isolation.

In local dev, this check is also bypassed when `WRANGLER_PUBLIC_HOST` is not set.
