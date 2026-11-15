import type { IEvaluator, IStore, SearchStrategy, EvalDatasetOpts, EvalComparison } from "../core/interfaces";
import type { EvalDataset, EvalQuestion, EvalResult, Observation, ObsType } from "../core/types";

// ─────────────────────────────────────────────
// Evaluator — measures R@5 and R@10
// Generates dataset from real observations.
// Compares strategies: fts5, semantic, hybrid_v4, hybrid_v4+decay
// ─────────────────────────────────────────────

export class Evaluator implements IEvaluator {

  // ── Dataset generation ───────────────────────────────────────────
  // Creates questions from real observations.
  // Query = title (agent wrote it — it should always be findable)
  // Difficulty = by age and number of similar observations

  async generateDataset(store: IStore, opts: EvalDatasetOpts): Promise<EvalDataset> {
    const observations = await store.getAll({ limit: opts.limit ?? 500 });
    const active = observations.filter(o => !o.deleted_at && !o.archived_at);

    const questions: EvalQuestion[] = active.map(obs => ({
      query: obs.title,
      expected_id: obs.id,
      project: obs.project,
      difficulty: this._classifyDifficulty(obs, active),
      obs_type: obs.type,
    }));

    return {
      questions,
      generated_at: Date.now(),
      obs_count: active.length,
      embedder: opts.embedder,
    };
  }

  // ── Eval runner ──────────────────────────────────────────────────
  // Measures recall@5 and recall@10 for each strategy.
  // Reports by difficulty and by ObsType.

  async run(
    dataset: EvalDataset,
    strategies: Record<string, SearchStrategy>,
  ): Promise<EvalResult[]> {
    const results: EvalResult[] = [];

    for (const [name, searchFn] of Object.entries(strategies)) {
      const startMs = Date.now();

      let hits5 = 0;
      let hits10 = 0;

      const byDifficulty: Record<string, { hits5: number; total: number }> = {
        easy: { hits5: 0, total: 0 },
        medium: { hits5: 0, total: 0 },
        hard: { hits5: 0, total: 0 },
      };

      const byType: Record<string, { hits5: number; total: number }> = {};

      for (const question of dataset.questions) {
        let rawResults: { obs: Observation; score: number }[] = [];

        try {
          rawResults = await searchFn(question.query, question.project);
        } catch (err) {
          console.error(`[eval] ${name} failed on "${question.query}":`, err);
          continue;
        }

        const top5 = rawResults.slice(0, 5).map(r => r.obs?.id ?? r);
        const top10 = rawResults.slice(0, 10).map(r => r.obs?.id ?? r);

        const inTop5 = top5.includes(question.expected_id);
        const inTop10 = top10.includes(question.expected_id);

        if (inTop5) hits5++;
        if (inTop10) hits10++;

        // By difficulty
        byDifficulty[question.difficulty].total++;
        if (inTop5) byDifficulty[question.difficulty].hits5++;

        // By type
        if (!byType[question.obs_type]) byType[question.obs_type] = { hits5: 0, total: 0 };
        byType[question.obs_type].total++;
        if (inTop5) byType[question.obs_type].hits5++;
      }

      const total = dataset.questions.length;

      results.push({
        strategy: name,
        recall_at_5: total > 0 ? hits5 / total : 0,
        recall_at_10: total > 0 ? hits10 / total : 0,
        by_difficulty: Object.fromEntries(
          Object.entries(byDifficulty).map(([k, v]) =>
            [k, v.total > 0 ? v.hits5 / v.total : 0]
          )
        ),
        by_type: Object.fromEntries(
          Object.entries(byType).map(([k, v]) =>
            [k, v.total > 0 ? v.hits5 / v.total : 0]
          )
        ),
        latency_ms: Date.now() - startMs,
      });
    }

    return results.sort((a, b) => b.recall_at_5 - a.recall_at_5);
  }

  // ── Compare ──────────────────────────────────────────────────────

  compare(results: EvalResult[]): EvalComparison {
    if (results.length === 0) {
      return { winner: "none", delta_recall: {}, summary: "No results to compare" };
    }

    const sorted = [...results].sort((a, b) => b.recall_at_5 - a.recall_at_5);
    const winner = sorted[0];
    const baseline = sorted[sorted.length - 1];

    const delta_recall = Object.fromEntries(
      sorted.map(r => [r.strategy, r.recall_at_5 - baseline.recall_at_5])
    );

    const lines = sorted.map(r =>
      `  ${r.strategy.padEnd(25)} R@5=${pct(r.recall_at_5)}  R@10=${pct(r.recall_at_10)}  ${r.latency_ms}ms`
    );

    const summary = [
      `Winner: ${winner.strategy} (R@5=${pct(winner.recall_at_5)})`,
      "",
      ...lines,
    ].join("\n");

    return { winner: winner.strategy, delta_recall, summary };
  }

  // ── Difficulty classification ─────────────────────────────────────
  // easy:   recently created, unique title
  // medium: older or has similar observations in same project
  // hard:   old + many similar types in same project

  private _classifyDifficulty(obs: Observation, all: Observation[]): "easy" | "medium" | "hard" {
    const ageMs = Date.now() - obs.created_at;
    const ageDays = ageMs / 86_400_000;

    const sameTypeInProject = all.filter(
      o => o.project === obs.project && o.type === obs.type && o.id !== obs.id
    ).length;

    if (ageDays < 7 && sameTypeInProject < 3) return "easy";
    if (ageDays > 30 || sameTypeInProject > 10) return "hard";
    return "medium";
  }
}

// ─────────────────────────────────────────────
// CLI runner — prints eval table to stdout
// Usage: npx ginapse-cf eval [project]
// ─────────────────────────────────────────────

export async function runEvalCLI(
  store: IStore,
  strategies: Record<string, SearchStrategy>,
  embedder: string,
  project?: string,
): Promise<void> {
  const evaluator = new Evaluator();

  console.log("[eval] Generating dataset...");
  const dataset = await evaluator.generateDataset(store, { embedder });

  const filtered = project
    ? { ...dataset, questions: dataset.questions.filter(q => q.project === project) }
    : dataset;

  console.log(`[eval] Running ${Object.keys(strategies).length} strategies on ${filtered.questions.length} questions...\n`);

  const results = await evaluator.run(filtered, strategies);
  const comparison = evaluator.compare(results);

  console.log(comparison.summary);
  console.log("\nBy type (R@5):");

  const allTypes = [...new Set(results.flatMap(r => Object.keys(r.by_type)))];
  for (const type of allTypes) {
    const row = results.map(r => `${r.strategy.slice(0, 12).padEnd(12)}:${pct(r.by_type[type] ?? 0)}`).join("  ");
    console.log(`  ${type.padEnd(14)} ${row}`);
  }
}

function pct(n: number): string {
  return `${(n * 100).toFixed(1)}%`;
}
