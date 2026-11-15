# Internal RPC — Session Keep-Alive

> **Contract version:** v0.6
> **Consumer:** proxy-llms (via Cloudflare service binding)
> **Provider:** ginapse-cf

## Endpoint

```
POST /internal/mem/session/keep-alive
```

Extends a session's `last_activity` timestamp, preventing the 30-minute inactivity timeout from triggering.

## Request

```json
{ "session_id": "string" }
```

| Field | Type | Required | Notes |
|-------|------|----------|-------|
| `session_id` | string | ✅ | UUID of an active session |

## Responses

### 200 OK — session found

```json
{ "ok": true, "expires_at": 1700001800000 }
```

`expires_at` = server unix milliseconds = `now + 30 minutes`.

### 400 Bad Request — missing or invalid body

```json
{ "error": { "code": "session_required", "message": "session_id is required and must be a string" } }
```

### 404 Not Found — session does not exist

```json
{ "error": { "code": "session_not_found", "message": "Session not found" } }
```

## Service Binding Usage

```typescript
const response = await env.GINAPSE.fetch(
  new Request("https://internal/mem/session/keep-alive", {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Ginapse-Internal-Timestamp": String(Math.floor(Date.now() / 1000)),
      "X-Ginapse-Internal-Signature": computeHmac(secret, canonicalRequest),
    },
    body: JSON.stringify({ session_id: "client-uuid-1" }),
  })
);
```

### 404 Not Found — host blocked

```json
{ "error": { "code": "host_blocked", "message": "Internal route not accessible publicly" } }
```

Returned when a request with a `Host` header matching the public hostname reaches `/internal/*`. See [docs/internal-rpc-auth.md](docs/internal-rpc-auth.md) for the defense-in-depth rationale.

## Open Questions

- The 30-minute timeout window is hardcoded. Future changes may make this configurable via env var.
