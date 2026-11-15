import type { IWorkingMemory } from "../../core/working-memory";
import type { AgentContext, MemSaveInput } from "../../core/types";
import { DEFAULT_WORKING_MEMORY_TTL } from "../../core/working-memory";

interface SessionData {
  kv: Map<string, { value: unknown; expires_at: number }>;
  context: AgentContext | null;
  staged_saves: Partial<MemSaveInput>[];
}

export class InMemoryWorkingMemory implements IWorkingMemory {
  private sessions = new Map<string, SessionData>();
  private _ttlMs: number;
  constructor(ttlMs = DEFAULT_WORKING_MEMORY_TTL) {
    this._ttlMs = ttlMs;
    if (typeof setInterval !== "undefined") setInterval(() => this._cleanup(), 5 * 60 * 1000);
  }
  ttlMs(): number { return this._ttlMs; }
  private _session(id: string): SessionData {
    if (!this.sessions.has(id)) this.sessions.set(id, { kv: new Map(), context: null, staged_saves: [] });
    return this.sessions.get(id)!;
  }
  async set(sid: string, key: string, value: unknown, ttlMs?: number): Promise<void> {
    this._session(sid).kv.set(key, { value, expires_at: Date.now() + (ttlMs ?? this._ttlMs) });
  }
  async get(sid: string, key: string): Promise<unknown | null> {
    const e = this._session(sid).kv.get(key);
    if (!e) return null;
    if (Date.now() > e.expires_at) { this._session(sid).kv.delete(key); return null; }
    return e.value;
  }
  async delete(sid: string, key: string): Promise<void> { this._session(sid).kv.delete(key); }
  async keys(sid: string): Promise<string[]> {
    const now = Date.now();
    return [...this._session(sid).kv.entries()].filter(([, v]) => v.expires_at > now).map(([k]) => k);
  }
  async setContext(sid: string, ctx: AgentContext): Promise<void> { this._session(sid).context = ctx; }
  async getContext(sid: string): Promise<AgentContext | null> { return this._session(sid).context; }
  async updateContext(sid: string, patch: Partial<AgentContext>): Promise<void> {
    const s = this._session(sid);
    if (s.context) s.context = { ...s.context, ...patch, last_active: Date.now() };
  }
  async stageSave(sid: string, input: Partial<MemSaveInput>): Promise<void> { this._session(sid).staged_saves.push(input); }
  async getStagedSaves(sid: string): Promise<Partial<MemSaveInput>[]> { return [...this._session(sid).staged_saves]; }
  async clearStagedSaves(sid: string): Promise<void> { this._session(sid).staged_saves = []; }
  async flush(sid: string): Promise<{ context: AgentContext | null; staged_saves: Partial<MemSaveInput>[]; }> {
    const s = this._session(sid);
    const r = { context: s.context, staged_saves: [...s.staged_saves] };
    await this.clear(sid);
    return r;
  }
  async clear(sid: string): Promise<void> { this.sessions.delete(sid); }
  private _cleanup(): void {
    const now = Date.now();
    for (const [sid, s] of this.sessions) {
      for (const [k, v] of s.kv) if (v.expires_at < now) s.kv.delete(k);
      if (s.context && (s.context.last_active ?? s.context.startedAt) < now - this._ttlMs * 2) this.sessions.delete(sid);
    }
  }
}
