import type { Observation, ObsType, MemSaveInput } from "./types";

// stripPrivate lives in privacy.ts — import from there, not here

// ─────────────────────────────────────────────
// ID generation
// ─────────────────────────────────────────────

export function generateId(): string {
  // Works in both CF Workers (crypto.randomUUID) and Node
  if (typeof crypto !== "undefined" && crypto.randomUUID) {
    return crypto.randomUUID();
  }
  // Node.js fallback
  return require("crypto").randomUUID();
}

// ─────────────────────────────────────────────
// Content hashing — for deduplication
// ─────────────────────────────────────────────

export async function hashObservation(input: MemSaveInput): Promise<string> {
  const text = `${input.title}|${input.type}|${input.content}|${input.scope ?? "project"}`;

  if (typeof crypto !== "undefined" && crypto.subtle) {
    // CF Workers / modern browsers
    const bytes = new TextEncoder().encode(text);
    const buffer = await crypto.subtle.digest("SHA-256", bytes);
    return Array.from(new Uint8Array(buffer))
      .map(b => b.toString(16).padStart(2, "0"))
      .join("")
      .slice(0, 16); // first 16 chars is enough for dedup
  }

  // Node.js fallback
  return require("crypto").createHash("sha256").update(text).digest("hex").slice(0, 16);
}

// ─────────────────────────────────────────────
// Room extraction from topic_key
// topic_key: "architecture/auth-model" → room: "architecture"
// topic_key: "bug/auth-nil-panic"      → room: "bug"
// ─────────────────────────────────────────────

export function buildRoom(topicKey?: string | null): string | null {
  if (!topicKey) return null;
  const parts = topicKey.split("/");
  return parts[0] ?? null;
}

// ─────────────────────────────────────────────
// ginapse:// URI scheme — stable addressing for memory entities
// (OpenViking-inspired). Segments are raw (must not contain "/").
//   ginapse://obs/<id>
//   ginapse://session/<id>
//   ginapse://project/<project>
//   ginapse://project/<project>/room/<room>
//   ginapse://stats | ginapse://health
// ─────────────────────────────────────────────

export function obsURI(id: string): string { return `ginapse://obs/${id}`; }

export function sessionURI(id: string): string { return `ginapse://session/${id}`; }

export function projectURI(project: string): string { return `ginapse://project/${project}`; }

export function roomURI(project: string, room: string): string {
  return `ginapse://project/${project}/room/${room}`;
}

// ─────────────────────────────────────────────
// Excerpt for compact search results
// ─────────────────────────────────────────────

export function buildExcerpt(text: string, maxLen: number): string {
  if (text.length <= maxLen) return text;
  return text.slice(0, maxLen).replace(/\s+\S*$/, "") + "…";
}

// ─────────────────────────────────────────────
// ObsType → topic family mapping
// Mirrors Ginapse original family heuristic
// ─────────────────────────────────────────────

export const TOPIC_FAMILIES: Record<ObsType, string> = {
  architecture: "architecture",
  decision: "decision",
  bugfix: "bug",
  pattern: "pattern",
  config: "config",
  discovery: "discovery",
  learning: "learning",
  rationale: "rationale",
};

// ─────────────────────────────────────────────
// Cosine similarity — used in mem_compare
// ─────────────────────────────────────────────

export function cosineSim(a: number[], b: number[]): number {
  if (a.length !== b.length) throw new Error("Vector dimension mismatch");
  let dot = 0, normA = 0, normB = 0;
  for (let i = 0; i < a.length; i++) {
    dot += a[i] * b[i];
    normA += a[i] * a[i];
    normB += b[i] * b[i];
  }
  return dot / (Math.sqrt(normA) * Math.sqrt(normB) + 1e-8);
}

// ─────────────────────────────────────────────
// Project name detection — 5-case algorithm
// Mirrors Ginapse original detect.go
// ─────────────────────────────────────────────

export async function detectProjectName(cwd: string): Promise<string> {
  // In CF Workers, cwd is not meaningful — use header or env
  if (typeof process === "undefined") return "unknown";

  const fs = require("fs");
  const path = require("path");

  // Case 1: .ginapse/project file
  const ginapseProject = path.join(cwd, ".ginapse", "project");
  if (fs.existsSync(ginapseProject)) {
    return fs.readFileSync(ginapseProject, "utf8").trim();
  }

  // Case 2: package.json name
  const pkg = path.join(cwd, "package.json");
  if (fs.existsSync(pkg)) {
    try {
      return JSON.parse(fs.readFileSync(pkg, "utf8")).name ?? null;
    } catch { /* ignore */ }
  }

  // Case 3: go.mod module name
  const goMod = path.join(cwd, "go.mod");
  if (fs.existsSync(goMod)) {
    const line = fs.readFileSync(goMod, "utf8").split("\n")[0];
    const match = line.match(/^module\s+(.+)$/);
    if (match) return match[1].split("/").pop() ?? match[1];
  }

  // Case 4: Cargo.toml name
  const cargo = path.join(cwd, "Cargo.toml");
  if (fs.existsSync(cargo)) {
    const match = fs.readFileSync(cargo, "utf8").match(/^name\s*=\s*"(.+)"/m);
    if (match) return match[1];
  }

  // Case 5: directory basename
  return path.basename(cwd) || "unknown";
}
