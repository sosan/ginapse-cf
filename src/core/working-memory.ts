import type { AgentContext, MemSaveInput } from "./types";

export interface IWorkingMemory {
  set(sessionId: string, key: string, value: unknown, ttlMs?: number): Promise<void>;
  get(sessionId: string, key: string): Promise<unknown | null>;
  delete(sessionId: string, key: string): Promise<void>;
  keys(sessionId: string): Promise<string[]>;
  setContext(sessionId: string, ctx: AgentContext): Promise<void>;
  getContext(sessionId: string): Promise<AgentContext | null>;
  updateContext(sessionId: string, patch: Partial<AgentContext>): Promise<void>;
  stageSave(sessionId: string, input: Partial<MemSaveInput>): Promise<void>;
  getStagedSaves(sessionId: string): Promise<Partial<MemSaveInput>[]>;
  clearStagedSaves(sessionId: string): Promise<void>;
  flush(sessionId: string): Promise<{ context: AgentContext | null; staged_saves: Partial<MemSaveInput>[]; }>;
  clear(sessionId: string): Promise<void>;
  ttlMs(): number;
}

export const DEFAULT_WORKING_MEMORY_TTL = 30 * 60 * 1000; // 30 minutes
