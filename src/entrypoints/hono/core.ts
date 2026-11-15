import { GinapseCore } from "../../core/ginapse";
import { D1Store } from "../../adapters/cloudflare/D1Store";
import { VectorizeStore } from "../../adapters/cloudflare/VectorizeStore";
import { WorkersAIEmbedder } from "../../adapters/cloudflare/WorkersAIEmbedder";
import { WaitUntilScheduler } from "../../adapters/cloudflare/WaitUntilScheduler";
import type { Env } from "../env";

// ─────────────────────────────────────────────
// GinapseCore lazy cache — one instance per isolate
// Invalidated implicitly on redeploy (isolate restart
// ─────────────────────────────────────────────

let cachedCore: GinapseCore | null = null;

export function getCore(env: Env, ctx: ExecutionContext): GinapseCore {
  if (cachedCore) return cachedCore;

  cachedCore = new GinapseCore(
    new D1Store(env.DB),
    new VectorizeStore({
      root: env.VEC_ROOT,
      wing: env.VEC_WING,
      room: env.VEC_ROOM,
      drawer: env.VEC_DRAWER,
    }),
    new WorkersAIEmbedder(env.AI, env.JSONVEC_URL),
    new WaitUntilScheduler(ctx),
  );

  return cachedCore;
}
