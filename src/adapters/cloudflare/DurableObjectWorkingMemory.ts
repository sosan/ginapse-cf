import type { IWorkingMemory } from "../../core/working-memory";
import type { AgentContext, MemSaveInput } from "../../core/types";
import { DEFAULT_WORKING_MEMORY_TTL } from "../../core/working-memory";

export class DurableObjectWorkingMemory implements IWorkingMemory {
  private _ttlMs: number;
  constructor(private storage: DurableObjectStorage, ttlMs = DEFAULT_WORKING_MEMORY_TTL) {
    this._ttlMs = ttlMs;
  }
  ttlMs(): number { return this._ttlMs; }
  async set(sessionId: string, key: string, value: unknown, ttlMs?: number): Promise<void> {
    const expiresAt = Date.now() + (ttlMs ?? this._ttlMs);
    await this.storage.put(`kv:${key}`, { value, expires_at: expiresAt });
  }
  async get(sessionId: string, key: string): Promise<unknown | null> {
    const entry = await this.storage.get<{ value: unknown; expires_at: number }>(`kv:${key}`);
    if (!entry) return null;
    if (Date.now() > entry.expires_at) { await this.storage.delete(`kv:${key}`); return null; }
    return entry.value;
  }
  async delete(sessionId: string, key: string): Promise<void> { await this.storage.delete(`kv:${key}`); }
  async keys(sessionId: string): Promise<string[]> {
    const map = await this.storage.list({ prefix: "kv:" });
    const now = Date.now();
    const live: string[] = [];
    for (const [k, v] of map) { if ((v as any).expires_at > now) live.push(k.replace("kv:", "")); }
    return live;
  }
  async setContext(_sid: string, ctx: AgentContext): Promise<void> { await this.storage.put("ctx", ctx); }
  async getContext(_sid: string): Promise<AgentContext | null> { return (await this.storage.get<AgentContext>("ctx")) ?? null; }
  async updateContext(_sid: string, patch: Partial<AgentContext>): Promise<void> {
    const e = await this.storage.get<AgentContext>("ctx");
    if (e) await this.storage.put("ctx", { ...e, ...patch, last_active: Date.now() });
  }
  async stageSave(_sid: string, input: Partial<MemSaveInput>): Promise<void> {
    const e = await this.getStagedSaves(_sid);
    e.push(input);
    await this.storage.put("staging", e);
  }
  async getStagedSaves(_sid: string): Promise<Partial<MemSaveInput>[]> {
    return (await this.storage.get<Partial<MemSaveInput>[]>("staging")) ?? [];
  }
  async clearStagedSaves(_sid: string): Promise<void> { await this.storage.delete("staging"); }
  async flush(sessionId: string): Promise<{ context: AgentContext | null; staged_saves: Partial<MemSaveInput>[]; }> {
    const [context, staged_saves] = await Promise.all([this.getContext(sessionId), this.getStagedSaves(sessionId)]);
    await this.clear(sessionId);
    return { context, staged_saves };
  }
  async clear(_sid: string): Promise<void> { await this.storage.deleteAll(); }
}
