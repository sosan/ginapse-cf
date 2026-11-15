// ─────────────────────────────────────────────
// Privacy — two-layer sanitization
//
// Layer 1 (ginapse.ts/mem_save): strips before storage
// Layer 2 (embedder): strips before vectorization
//
// Supported tags:
//   <private>...</private>  → [REDACTED]
//   <secret>...</secret>    → [REDACTED]
//   <token>...</token>      → [REDACTED]
//
// PrivacyLevel semantics:
//   public   → stored, embedded, synced to cloud
//   local    → stored + embedded locally, NOT synced to cloud
//   session  → stored only for session duration, auto-deleted on mem_session_end
//   redacted → content stripped before any storage
// ─────────────────────────────────────────────

const PRIVATE_TAGS_RE = /<(private|secret|token)>[\s\S]*?<\/\1>/gi;

export function stripPrivate(text: string): string {
  return text.replace(PRIVATE_TAGS_RE, "[REDACTED]").trim();
}

export function hasPrivateTags(text: string): boolean {
  PRIVATE_TAGS_RE.lastIndex = 0;
  return PRIVATE_TAGS_RE.test(text);
}

// Checks whether an observation should be excluded from cloud sync
export function isLocalOnly(privacy: string): boolean {
  return privacy === "local" || privacy === "session" || privacy === "redacted";
}

// Checks whether an observation should be vectorized
export function isEmbeddable(privacy: string): boolean {
  return privacy !== "redacted" && privacy !== "session";
}
