import type { IScheduler } from "../../core/interfaces";

// ─────────────────────────────────────────────
// WaitUntilScheduler — Cloudflare Workers
// CF guarantees fn() completes before isolate dies
// ─────────────────────────────────────────────

export class WaitUntilScheduler implements IScheduler {
  constructor(private ctx: ExecutionContext) { }

  schedule(fn: () => Promise<void>): void {
    this.ctx.waitUntil(fn().catch(err => console.error("[ginapse/scheduler]", err)));
  }
}
