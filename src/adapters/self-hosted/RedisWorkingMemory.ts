import type { IWorkingMemory } from "../../core/working-memory";
import type { AgentContext, MemSaveInput } from "../../core/types";
import { DEFAULT_WORKING_MEMORY_TTL } from "../../core/working-memory";

export interface RedisConfig {
  host?: string; port?: number; password?: string; db?: number;
  url?: string; keyPrefix?: string;
}

type RedisClient = {
  set(k: string, v: string, ex: string, ttl: number): Promise<unknown>;
  get(k: string): Promise<string | null>;
  del(...keys: string[]): Promise<unknown>;
  keys(p: string): Promise<string[]>;
  quit(): Promise<void>;
};

export class RedisWorkingMemory implements IWorkingMemory {
  private client: RedisClient | null = null;
  private prefix: string;
  private _ttlMs: number;
  constructor(private config: RedisConfig, ttlMs = DEFAULT_WORKING_MEMORY_TTL) {
    this.prefix = config.keyPrefix ?? "ginapse:wm:";
    this._ttlMs = ttlMs;
  }
  async connect(): Promise<void> {
    // ioredis is an optional peer dependency for self-hosted deployments
    // @ts-ignore - optional dep, only present when user installs it
    const { default: Redis } = await import("ioredis");
    this.client = this.config.url ? new Redis(this.config.url) : new Redis({
      host: this.config.host ?? "localhost", port: this.config.port ?? 6379,
      password: this.config.password, db: this.config.db ?? 0, lazyConnect: true,
    });
    await (this.client as any).connect?.();
  }
  async disconnect(): Promise<void> { await this.client?.quit(); }
  ttlMs(): number { return this._ttlMs; }
  private _r(): RedisClient { if (!this.client) throw new Error("Not connected"); return this.client; }
  private _kv(sid: string, k: string) { return `${this.prefix}${sid}:kv:${k}`; }
  private _ctx(sid: string) { return `${this.prefix}${sid}:ctx`; }
  private _stg(sid: string) { return `${this.prefix}${sid}:staging`; }
  async set(sid: string, k: string, v: unknown, ttlMs?: number): Promise<void> {
    await this._r().set(this._kv(sid, k), JSON.stringify(v), "EX", Math.ceil((ttlMs ?? this._ttlMs) / 1000));
  }
  async get(sid: string, k: string): Promise<unknown | null> {
    const r = await this._r().get(this._kv(sid, k)); return r ? JSON.parse(r) : null;
  }
  async delete(sid: string, k: string): Promise<void> { await this._r().del(this._kv(sid, k)); }
  async keys(sid: string): Promise<string[]> {
    const all = await this._r().keys(`${this.prefix}${sid}:kv:*`);
    return all.map(k => k.replace(`${this.prefix}${sid}:kv:`, ""));
  }
  async setContext(sid: string, ctx: AgentContext): Promise<void> {
    await this._r().set(this._ctx(sid), JSON.stringify(ctx), "EX", Math.ceil(this._ttlMs * 2 / 1000));
  }
  async getContext(sid: string): Promise<AgentContext | null> {
    const r = await this._r().get(this._ctx(sid)); return r ? JSON.parse(r) : null;
  }
  async updateContext(sid: string, patch: Partial<AgentContext>): Promise<void> {
    const e = await this.getContext(sid);
    if (e) await this.setContext(sid, { ...e, ...patch, last_active: Date.now() });
  }
  async stageSave(sid: string, input: Partial<MemSaveInput>): Promise<void> {
    const e = await this.getStagedSaves(sid); e.push(input);
    await this._r().set(this._stg(sid), JSON.stringify(e), "EX", Math.ceil(this._ttlMs * 4 / 1000));
  }
  async getStagedSaves(sid: string): Promise<Partial<MemSaveInput>[]> {
    const r = await this._r().get(this._stg(sid)); return r ? JSON.parse(r) : [];
  }
  async clearStagedSaves(sid: string): Promise<void> { await this._r().del(this._stg(sid)); }
  async flush(sid: string): Promise<{ context: AgentContext | null; staged_saves: Partial<MemSaveInput>[]; }> {
    const [c, s] = await Promise.all([this.getContext(sid), this.getStagedSaves(sid)]);
    await this.clear(sid); return { context: c, staged_saves: s };
  }
  async clear(sid: string): Promise<void> {
    const k = await this._r().keys(`${this.prefix}${sid}:*`);
    if (k.length > 0) await this._r().del(...k);
  }
}
