import type { IScheduler } from "../../core/interfaces";

// ─────────────────────────────────────────────
// AsyncScheduler — local / self-hosted
// Fire-and-forget: errors are logged, not thrown
// ─────────────────────────────────────────────

export class AsyncScheduler implements IScheduler {
  schedule(fn: () => Promise<void>): void {
    fn().catch(err => console.error("[ginapse/scheduler]", err));
  }
}
