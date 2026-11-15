export type RetrievalIntentType = "factual" | "procedural" | "comparative" | "exploratory" | "temporal";

export interface RetrievalIntent {
  type: RetrievalIntentType;
  query: string;
  priority: number;
}

export class IntentAnalyzer {
  analyze(query: string): RetrievalIntent[] {
    const trimmed = query.trim();
    const lower = trimmed.toLowerCase();
    const intents: RetrievalIntent[] = [];

    if (/\b(compare|versus| vs |difference between)\b/.test(lower)) {
      intents.push(...this.comparative(trimmed));
    }

    if (/^(how to|how do i|implement|steps|procedure)\b/.test(lower)) {
      intents.push({ type: "procedural", query: this.stripLeadIn(trimmed, /^(how to|how do i|implement)\s+/i), priority: 0.9 });
    }

    if (/\b(recent|recently|timeline|when|changed|evolved|history)\b/.test(lower)) {
      intents.push({ type: "temporal", query: trimmed, priority: 0.75 });
    }

    if (/\b(main topics|what topics|overview|explore|missing|unknown|coverage)\b/.test(lower)) {
      intents.push({ type: "exploratory", query: trimmed, priority: 0.7 });
    }

    if (/\b(gotcha|gotchas|pitfall|edge case)\b/.test(lower)) {
      intents.push({ type: "factual", query: this.focusGotchas(trimmed), priority: 0.65 });
    }

    if (intents.length === 0 || !intents.some(i => i.type === "factual")) {
      intents.push({ type: "factual", query: trimmed, priority: 0.5 });
    }

    return this.dedup(intents).slice(0, 5);
  }

  private comparative(query: string): RetrievalIntent[] {
    const normalized = query
      .replace(/^compare\s+/i, "")
      .replace(/\s+versus\s+/i, " vs ")
      .replace(/\s+and\s+/i, " vs ");
    const parts = normalized.split(/\s+vs\s+/i).map(p => p.trim()).filter(Boolean);
    const result: RetrievalIntent[] = [{ type: "comparative", query: normalized, priority: 1.0 }];
    for (const part of parts.slice(0, 2)) {
      result.push({ type: "factual", query: `${part} auth`, priority: 0.6 });
    }
    return result;
  }

  private stripLeadIn(query: string, pattern: RegExp): string {
    return query.replace(pattern, "").trim() || query;
  }

  private focusGotchas(query: string): string {
    const cleaned = query.replace(/^(how to|how do i)\s+/i, "").trim();
    return cleaned.includes("gotcha") ? cleaned : `${cleaned} gotchas`;
  }

  private dedup(intents: RetrievalIntent[]): RetrievalIntent[] {
    const seen = new Set<string>();
    const result: RetrievalIntent[] = [];
    for (const intent of intents.sort((a, b) => b.priority - a.priority)) {
      const key = `${intent.type}:${intent.query.toLowerCase()}`;
      if (seen.has(key)) continue;
      seen.add(key);
      result.push(intent);
    }
    return result;
  }
}
