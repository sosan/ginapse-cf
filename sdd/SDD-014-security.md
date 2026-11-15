# SDD-014 — Security & Privacy Model

**Scope:** All versions  
**Theme:** Authentication, data privacy, threat model, compliance  
**Status:** ⚠️ Basic auth implemented, several gaps remain

---

## Threat model

### Assets to protect

```
1. Observations (content)
   → May contain architectural secrets, API keys, credentials
   → Agent-generated — may accidentally include sensitive data

2. Session context
   → Prompt content — may reveal ongoing work
   → Agent identity — could be used for targeting

3. Vector indexes
   → Embed semantic meaning — could leak via inversion attacks
   → Less sensitive than raw text, but not public

4. Working memory
   → Session scratchpad — highest sensitivity, shortest-lived
   → May contain passwords, tokens, credentials in transit
```

### Threat actors

```
External attacker:
  → Unauthenticated API access
  → Network interception (HTTP without TLS)
  → Server compromise (VPS attack)

Insider / misconfigured agent:
  → Agent writes <private> content without tags
  → Agent saves credentials to public scope
  → Memory exported to wrong project

Inference attack:
  → Reconstructing text from embeddings
   (theoretically possible, not yet practical at scale)
```

---

## Authentication

### Current state

```
✅ Bearer token auth (ENGRAM_TOKEN)
✅ Skipped in dev mode (no token set)
⚠️ No token rotation mechanism
⚠️ No per-project access control
❌ No MCP-level auth (any MCP client can call any tool)
❌ No audit log for auth failures
```

### Bearer token implementation

```typescript
// In worker.ts and http-server.ts:
function checkAuth(request: Request, token?: string): Response | null {
  if (!token) return null;  // dev mode — no auth
  const provided = request.headers.get("Authorization")
    ?.replace("Bearer ", "").trim();
  if (provided !== token) {
    return new Response(JSON.stringify({ error: "Unauthorized" }), {
      status:  401,
      headers: { "Content-Type": "application/json", "WWW-Authenticate": "Bearer" },
    });
  }
  return null;
}
```

### Recommended token setup

```bash
# Generate strong token (32 bytes = 256 bits)
openssl rand -base64 32

# Set in Cloudflare
wrangler secret put ENGRAM_TOKEN

# Set in self-hosted (.env file — never commit)
echo "ENGRAM_TOKEN=$(openssl rand -base64 32)" >> .env
```

### Per-project access control (planned — not implemented)

Future: support multiple tokens scoped to specific projects.

```typescript
// Future: ENGRAM_TOKENS env var as JSON
// {
//   "token-abc": ["project-a", "project-b"],
//   "token-xyz": ["project-c"],
//   "admin-token": ["*"]  // all projects
// }
```

---

## Privacy layers

### Layer 1: `<private>` tag stripping (implemented ✅)

Before storage, private tags are stripped from all text fields:

```typescript
// Tags supported:
// <private>...</private>
// <secret>...</secret>
// <token>...</token>

function stripPrivate(text: string): string {
  return text.replace(/<(private|secret|token)>[\s\S]*?<\/\1>/gi, "[REDACTED]");
}
```

Applied in `mem_save` before:
1. Writing to store (layer 1)
2. Passing to embedder (layer 2)

**Never embedded:** `prompt_context` is always excluded from embedding
regardless of privacy tags.

### Layer 2: Privacy tiers (implemented ✅)

| Level | Store | Embed | Sync to cloud |
|---|---|---|---|
| `public` | ✅ full content | ✅ | ✅ |
| `local` | ✅ full content | ✅ locally | ❌ never |
| `session` | ✅ during session | ❌ | ❌ |
| `redacted` | `[REDACTED]` in all fields | ❌ | ❌ |

```typescript
// src/core/privacy.ts
export function isLocalOnly(privacy: string): boolean {
  return privacy === "local" || privacy === "session" || privacy === "redacted";
}

export function isEmbeddable(privacy: string): boolean {
  return privacy !== "redacted" && privacy !== "session";
}
```

### Layer 3: Session cleanup (partially implemented)

`session` privacy observations should be deleted when the session ends:

```typescript
// TODO: implement in mem_session_end()
async mem_session_end(id: string): Promise<void> {
  // Existing: flush working memory
  // TODO: hard-delete session-privacy observations
  const sessionObs = await this.store.timeline(id);
  for (const obs of sessionObs.filter(o => o.privacy === "session")) {
    await this.store.delete(obs.id, true);  // hard delete
    await this.vectors.delete([obs.id]);
  }
  await this.store.updateSession(id, { ended_at: Date.now() });
}
```

**Status:** Not yet implemented — tracked in SDD-001.

---

## Credential protection patterns

Agents frequently handle credentials. Recommended patterns:

### Pattern 1: `<private>` tag (manual)

```typescript
// Agent should wrap credentials:
await mem_save({
  title:   "Database credentials rotated",
  type:    "config",
  content: `What: rotated DB credentials. Why: quarterly rotation.
             Where: .env, Vault, CI secrets.
             New credentials: <private>DB_PASSWORD=new-password-here</private>
             Learned: use Vault for future rotations instead of .env files.`,
  project: "my-app",
  session_id,
});
// Stored as: "... New credentials: [REDACTED] ..."
```

### Pattern 2: `privacy: "local"` (never synced)

```typescript
// Keep credential references local-only:
await mem_save({
  title:   "API key location",
  type:    "config",
  content: "API key stored in ~/.config/my-app/credentials.json",
  privacy: "local",  // won't sync to cloud or other team members
  project: "my-app",
  session_id,
});
```

### Pattern 3: Use verbatim for code, content for explanation

```typescript
await mem_save({
  title:   "JWT config",
  type:    "config",
  content: "JWT uses RS256 with 1h expiry. Key stored in Vault at secret/my-app/jwt",
  verbatim: `// jwt.config.ts - NO SECRETS IN CODE
              algorithm: 'RS256',
              expiresIn: '1h',
              // Key loaded from: process.env.JWT_PRIVATE_KEY`,
  project: "my-app",
  session_id,
});
```

---

## Transport security

### Cloudflare Workers

```
✅ HTTPS enforced by default (CF handles TLS)
✅ TLS 1.3
✅ HSTS
✅ DDoS protection via CF network
⚠️ No IP allowlisting (available via CF Access rules)
```

### Self-hosted HTTP server

```
❌ No TLS by default
❌ No HTTPS
→ MUST run behind a reverse proxy (nginx, Caddy) in production
```

**Required nginx config:**
```nginx
server {
  listen 443 ssl;
  server_name ginapse.company.com;

  ssl_certificate     /etc/letsencrypt/live/ginapse.company.com/fullchain.pem;
  ssl_certificate_key /etc/letsencrypt/live/ginapse.company.com/privkey.pem;
  ssl_protocols TLSv1.2 TLSv1.3;
  ssl_ciphers ECDHE-RSA-AES256-GCM-SHA512:DHE-RSA-AES256-GCM-SHA512;

  location / {
    proxy_pass http://localhost:7437;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header Authorization $http_authorization;

    # SSE: disable buffering for MCP streaming
    proxy_buffering off;
    proxy_cache off;
    chunked_transfer_encoding on;
  }
}

# Redirect HTTP → HTTPS
server {
  listen 80;
  return 301 https://$host$request_uri;
}
```

**Or use Caddy (simpler, auto-TLS):**
```caddy
ginapse.company.com {
  reverse_proxy localhost:7437 {
    flush_interval -1  # required for SSE
  }
}
```

---

## Working memory security

Working memory (Redis/DO) has highest sensitivity — contains session scratchpad.

### Redis security

```bash
# Use password auth
docker run -d --name ginapse-redis \
  -p 127.0.0.1:6379:6379 \  # bind to localhost only
  valkey/valkey:7-alpine \
  valkey-server --requirepass "$(openssl rand -base64 32)" \
  --save "" --appendonly no

# Use TLS Redis for remote connections
# redis-tls://user:password@host:6380
```

**Key prefix isolation:**
```typescript
// src/adapters/self-hosted/RedisWorkingMemory.ts
// Key format: ginapse:wm:{session_id}:{key}
// All ginapse keys are namespaced — safe to share Redis with other apps
const prefix = config.keyPrefix ?? "ginapse:wm:";
```

**TTL enforcement:** All working memory entries have explicit TTL.
Even if session_end is never called, keys expire automatically.

### Durable Object security

DO storage is isolated per DO instance. Each agent session is a separate DO.
One agent cannot read another agent's working memory.

---

## Data retention

### Soft delete retention period

Soft-deleted observations (`deleted_at IS NOT NULL`) are kept indefinitely
by default. For compliance, add a purge job:

```typescript
// Purge soft-deleted obs older than 90 days
async purgeDeleted(olderThanMs = 90 * 86_400_000): Promise<number> {
  const cutoff = Date.now() - olderThanMs;
  const toDelete = await this.store.db.prepare(
    "SELECT id FROM observations WHERE deleted_at IS NOT NULL AND deleted_at < ?"
  ).all(cutoff);

  for (const { id } of toDelete.results) {
    await this.store.delete(id as string, true);  // hard delete
    await this.vectors.delete([id as string]);
  }
  return toDelete.results.length;
}
```

### Search log retention

`search_log` entries auto-expire:
- SQLite: no TTL — manual purge needed
- ClickHouse: `TTL toDateTime(created_at / 1000) + INTERVAL 90 DAY`
- ScyllaDB: `default_time_to_live = 7776000` (90 days)

For SQLite, add to decay cron:

```typescript
// In runDecayJob():
const cutoff = Date.now() - 90 * 86_400_000;
await this.store.db.prepare(
  "DELETE FROM search_log WHERE created_at < ?"
).run(cutoff);
```

### GDPR considerations

For teams with GDPR obligations:

```typescript
// Right to erasure: hard delete all observations for a user
async eraseUser(agent: string, project?: string): Promise<number> {
  const where = project
    ? `WHERE agent = ? AND project = ?`
    : `WHERE agent = ?`;
  const params = project ? [agent, project] : [agent];

  const obs = await this.store.db.prepare(
    `SELECT id FROM observations ${where}`
  ).all(...params);

  for (const { id } of obs.results) {
    await this.store.delete(id as string, true);
    await this.vectors.delete([id as string]);
  }
  return obs.results.length;
}
```

---

## Input sanitization

### SQL injection prevention

**SQLite/D1:** Always use parameterized queries (already implemented).
```typescript
// ✅ Safe:
this.db.prepare("SELECT * FROM observations WHERE project = ?").get(project);

// ❌ Never:
this.db.prepare(`SELECT * FROM observations WHERE project = '${project}'`).get();
```

**ClickHouse:** Uses the `esc()` helper for string interpolation.
```typescript
// In ClickHouseStore:
function esc(value: string): string {
  return value.replace(/'/g, "\\'");
}

// ⚠️ Still use with care — prefer HTTP API parameters when possible
```

**Known gap:** ClickHouseStore uses string interpolation with `esc()` for some
queries. Should migrate to parameterized queries where ClickHouse HTTP API supports it.

### Content sanitization

```typescript
// Strip HTML/script tags from content before storage
// Prevents XSS if content is ever rendered in a web UI
function sanitizeContent(text: string): string {
  return text
    .replace(/<script\b[^<]*(?:(?!<\/script>)<[^<]*)*<\/script>/gi, "")
    .replace(/<[^>]+>/g, "");  // strip remaining HTML
}

// Note: currently NOT implemented — add in v0.3
```

---

## Security checklist

| Item | Status | Notes |
|---|---|---|
| Bearer token auth on HTTP endpoints | ✅ | Optional in dev mode |
| `<private>` tag stripping (layer 1) | ✅ | Before storage |
| `<private>` tag stripping (layer 2) | ✅ | Before embedding |
| `prompt_context` excluded from embedding | ✅ | Always |
| Privacy tier enforcement | ✅ | public/local/session/redacted |
| `session` privacy cleanup on session end | ❌ | SDD-001 task |
| HTTPS enforcement (CF) | ✅ | Automatic |
| HTTPS enforcement (self-hosted) | ❌ | Requires nginx/Caddy setup |
| Redis password auth | ⚠️ | Documented but not enforced |
| Redis local-only binding | ⚠️ | Documented but not in compose |
| ClickHouse password auth | ⚠️ | Uses `changeme` in compose |
| ScyllaDB auth (production) | ❌ | developer-mode in compose |
| Search log TTL (SQLite) | ❌ | No purge job |
| Soft delete purge job | ❌ | Not implemented |
| Input SQL injection prevention (SQLite) | ✅ | Parameterized queries |
| Input SQL injection prevention (ClickHouse) | ⚠️ | esc() helper only |
| Content XSS sanitization | ❌ | Not implemented |
| Rate limiting on HTTP API | ❌ | SDD-005 INFRA-003 |
| Audit log for auth failures | ❌ | Not implemented |
| Token rotation mechanism | ❌ | Manual rotation only |
| Per-project access control | ❌ | Planned |
| GDPR erasure endpoint | ❌ | Not implemented |

---

## Pending security tasks

| # | Task | Priority | Status |
|---|---|---|---|
| SEC-001 | `session` privacy cleanup on session end | HIGH | ⬜ |
| SEC-002 | Redis password + local-only binding in compose | HIGH | ⬜ |
| SEC-003 | ClickHouse strong password in compose | HIGH | ⬜ |
| SEC-004 | nginx/Caddy setup guide in SETUP.md | HIGH | ⬜ |
| SEC-005 | ScyllaDB auth for production compose | MEDIUM | ⬜ |
| SEC-006 | Search log purge in SQLite decay cron | MEDIUM | ⬜ |
| SEC-007 | ClickHouse parameterized queries (replace esc()) | MEDIUM | ⬜ |
| SEC-008 | Rate limiting (SDD-005 INFRA-003) | MEDIUM | ⬜ |
| SEC-009 | Content XSS sanitization | LOW | ⬜ |
| SEC-010 | GDPR erasure endpoint | LOW | ⬜ |
| SEC-011 | Audit log for auth failures | LOW | ⬜ |
| SEC-012 | Token rotation docs | LOW | ⬜ |
| SEC-013 | Soft delete purge job (90 day retention) | MEDIUM | ⬜ |
