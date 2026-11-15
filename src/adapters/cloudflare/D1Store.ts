import type { IStore, StoreStats, PreferencePattern } from "../../core/interfaces";
import type {
  Observation, Session, Relation,
  SearchResult, SearchOpts, SaveResult, ObsType, Belief,
} from "../../core/types";
import { buildExcerpt } from "../../core/utils";

// ─────────────────────────────────────────────
// D1Store — Cloudflare D1 adapter
// Same interface as SQLiteStore, async API
// ─────────────────────────────────────────────

// Typed row shape returned by D1 for the beliefs table.
// Used to replace `first<any>()` and `all<any>()` calls.
interface D1BeliefRow {
  id: string;
  project: string;
  statement: string;
  confidence: number;
  evidence_ids: string;
  contradicted_by: string;
  pinned: number;
  created_at: number;
  updated_at: number;
  deleted_at: number | null;
}

export class D1Store implements IStore {
  constructor(private db: D1Database) { }

  // ── Observations ──────────────────────────────

  async save(obs: Observation): Promise<SaveResult> {
    await this.db.prepare(`
      INSERT INTO observations (
        id, title, type, content, verbatim, topic_key, scope,
        project, room, session_id, agent, prompt_context, privacy,
        content_hash, strength, access_count, last_accessed, archived_at,
        saliency, pinned, relation_degree, contradiction_count, project_centrality,
        evidence_count, merged_from,
        duplicate_count, revision_count, last_seen_at, deleted_at,
        created_at, updated_at
      ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    `).bind(
      obs.id, obs.title, obs.type, obs.content, obs.verbatim, obs.topic_key, obs.scope,
      obs.project, obs.room, obs.session_id, obs.agent, obs.prompt_context, obs.privacy,
      obs.content_hash, obs.strength, obs.access_count, obs.last_accessed, obs.archived_at,
      obs.saliency, obs.pinned, obs.relation_degree, obs.contradiction_count, obs.project_centrality, obs.evidence_count, obs.merged_from,
      obs.duplicate_count, obs.revision_count, obs.last_seen_at, obs.deleted_at,
      obs.created_at, obs.updated_at,
    ).run();

    return { id: obs.id, status: "saved" };
  }

  async update(id: string, patch: Partial<Observation>): Promise<void> {
    const entries = Object.entries(patch).filter(([k]) => k !== "id");
    const fields = entries.map(([k]) => `${k} = ?`).join(", ");
    const values = entries.map(([, v]) => v);

    await this.db.prepare(`UPDATE observations SET ${fields} WHERE id = ?`)
      .bind(...values, id)
      .run();
  }

  async delete(id: string, hard = false): Promise<void> {
    if (hard) {
      await this.db.prepare("DELETE FROM observations WHERE id = ?").bind(id).run();
    } else {
      await this.db.prepare("UPDATE observations SET deleted_at = ? WHERE id = ?")
        .bind(Date.now(), id).run();
    }
  }

  async getById(id: string): Promise<Observation | null> {
    const result = await this.db.prepare(
      "SELECT * FROM observations WHERE id = ?"
    ).bind(id).first<Observation>();
    return result ?? null;
  }

  async getAll(opts?: { project?: string; limit?: number }): Promise<Observation[]> {
    const { project, limit = 1000 } = opts ?? {};
    if (project) {
      const r = await this.db.prepare(
        "SELECT * FROM observations WHERE project = ? AND deleted_at IS NULL LIMIT ?"
      ).bind(project, limit).all<Observation>();
      return r.results;
    }
    const r = await this.db.prepare(
      "SELECT * FROM observations WHERE deleted_at IS NULL LIMIT ?"
    ).bind(limit).all<Observation>();
    return r.results;
  }

  // ── FTS5 keyword search ───────────────────────

  async search(query: string, opts: SearchOpts): Promise<SearchResult[]> {
    const { project, limit = 10, includeArchived = false, since } = opts;

    // D1 doesn't support dynamic WHERE building as cleanly,
    // so we use a parameterized approach
    const params: unknown[] = [
      query === "*" ? "*" : `"${query.replace(/"/g, '""')}"`,
    ];

    let sql = `
      SELECT o.*, snippet(observations_fts, 1, '[', ']', '...', 20) as _excerpt,
             bm25(observations_fts) as _rank
      FROM observations_fts
      JOIN observations o ON o.rowid = observations_fts.rowid
      WHERE observations_fts MATCH ?
        AND o.deleted_at IS NULL
    `;

    if (!includeArchived) sql += " AND o.archived_at IS NULL";
    if (project) { sql += " AND o.project = ?"; params.push(project); }
    if (since) { sql += " AND o.created_at >= ?"; params.push(since); }

    sql += " ORDER BY _rank LIMIT ?";
    params.push(limit);

    const result = await this.db.prepare(sql).bind(...params).all<Observation & { _excerpt: string; _rank: number }>();

    return result.results.map(r => ({
      obs: r,
      score: 1 / (1 + Math.abs(r._rank)),
      excerpt: r._excerpt ?? buildExcerpt(r.content, 150),
      sources: ["fts5" as const],
    }));
  }

  // ── Sessions ──────────────────────────────────

  async saveSession(session: Session): Promise<void> {
    await this.db.prepare(`
      INSERT INTO sessions (id, project, agent, summary, goal, discoveries,
        accomplished, next_steps, files, started_at, ended_at)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    `).bind(
      session.id, session.project, session.agent, session.summary,
      session.goal, session.discoveries, session.accomplished,
      session.next_steps, session.files, session.started_at, session.ended_at,
    ).run();
  }

  async updateSession(id: string, patch: Partial<Session>): Promise<void> {
    const entries = Object.entries(patch).filter(([k]) => k !== "id");
    const fields = entries.map(([k]) => `${k} = ?`).join(", ");
    const values = entries.map(([, v]) => v);
    await this.db.prepare(`UPDATE sessions SET ${fields} WHERE id = ?`)
      .bind(...values, id).run();
  }

  async getSession(id: string): Promise<Session | null> {
    return this.db.prepare("SELECT * FROM sessions WHERE id = ?")
      .bind(id).first<Session>() ?? null;
  }

  // ── Context ───────────────────────────────────

  async context(project: string, limit = 20): Promise<Observation[]> {
    const r = await this.db.prepare(`
      SELECT * FROM observations
      WHERE project = ? AND deleted_at IS NULL AND archived_at IS NULL
      ORDER BY created_at DESC LIMIT ?
    `).bind(project, limit).all<Observation>();
    return r.results;
  }

  async timeline(sessionId: string): Promise<Observation[]> {
    const r = await this.db.prepare(`
      SELECT * FROM observations
      WHERE session_id = ? AND deleted_at IS NULL
      ORDER BY created_at ASC
    `).bind(sessionId).all<Observation>();
    return r.results;
  }

  // ── Relations (graph) ─────────────────────────

  async saveRelation(relation: Relation): Promise<void> {
    await this.db.prepare(`
      INSERT OR REPLACE INTO relations (source_id, target_id, type, strength, evidence, created_at, provenance, confidence, extractor)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
    `).bind(
      relation.source_id, relation.target_id, relation.type,
      relation.strength, relation.evidence, relation.created_at,
      relation.provenance ?? "EXTRACTED",
      relation.confidence ?? relation.strength,
      relation.extractor ?? null,
    ).run();
  }

  async getRelations(obsId: string): Promise<Relation[]> {
    const r = await this.db.prepare(`
      SELECT * FROM relations WHERE source_id = ? OR target_id = ?
      ORDER BY strength DESC
    `).bind(obsId, obsId).all<Relation>();
    return r.results;
  }

  async updateRelationStrength(sourceId: string, targetId: string, strength: number): Promise<void> {
    await this.db.prepare(
      "UPDATE relations SET strength = ? WHERE source_id = ? AND target_id = ?"
    ).bind(strength, sourceId, targetId).run();
  }

  async findRelation(sourceId: string, targetId: string, type: string): Promise<Relation | null> {
    const row = await this.db.prepare(
      "SELECT * FROM relations WHERE source_id = ? AND target_id = ? AND type = ? LIMIT 1"
    ).bind(sourceId, targetId, type).first<Relation>();
    return row ?? null;
  }

  async updateRelation(relation: Relation): Promise<void> {
    await this.saveRelation(relation);
  }

  async deleteRelation(sourceId: string, targetId: string, type: string): Promise<void> {
    await this.db.prepare(
      "DELETE FROM relations WHERE source_id = ? AND target_id = ? AND type = ?"
    ).bind(sourceId, targetId, type).run();
  }

  async findRelationsBetween(sourceId: string, targetId: string): Promise<Relation[]> {
    const r = await this.db.prepare(
      "SELECT * FROM relations WHERE (source_id = ? AND target_id = ?) OR (source_id = ? AND target_id = ?)"
    ).bind(sourceId, targetId, targetId, sourceId).all<Relation>();
    return r.results ?? [];
  }

  // ── Decay ─────────────────────────────────────

  async updateDecay(id: string, strength: number, accessCount: number, lastAccessed: number): Promise<void> {
    await this.db.prepare(`
      UPDATE observations
      SET strength = ?, access_count = ?, last_accessed = ?, updated_at = ?
      WHERE id = ?
    `).bind(strength, accessCount, lastAccessed, Date.now(), id).run();
  }

  async archive(id: string): Promise<void> {
    await this.db.prepare("UPDATE observations SET archived_at = ? WHERE id = ?")
      .bind(Date.now(), id).run();
  }

  async getWeak(threshold: number): Promise<Observation[]> {
    const r = await this.db.prepare(`
      SELECT * FROM observations
      WHERE strength < ? AND deleted_at IS NULL AND archived_at IS NULL
      LIMIT 500
    `).bind(threshold).all<Observation>();
    return r.results;
  }

  async reinforce(id: string): Promise<void> {
    await this.db.prepare(`
      UPDATE observations
      SET access_count  = access_count + 1,
          last_accessed = ?,
          strength      = MIN(1.0, strength + 0.05),
          updated_at    = ?
      WHERE id = ?
    `).bind(Date.now(), Date.now(), id).run();
  }

  // ── Hygiene ───────────────────────────────────

  async findByHash(hash: string, project: string, since: number): Promise<Observation | null> {
    return this.db.prepare(`
      SELECT * FROM observations
      WHERE content_hash = ? AND project = ? AND created_at > ? AND deleted_at IS NULL
      LIMIT 1
    `).bind(hash, project, since).first<Observation>() ?? null;
  }

  async findByTopicKey(topicKey: string, project: string, scope: string): Promise<Observation | null> {
    return this.db.prepare(`
      SELECT * FROM observations
      WHERE topic_key = ? AND project = ? AND scope = ? AND deleted_at IS NULL
      LIMIT 1
    `).bind(topicKey, project, scope).first<Observation>() ?? null;
  }

  // ── Stats ─────────────────────────────────────

  async stats(project?: string): Promise<StoreStats> {
    const where = project ? "WHERE project = ? AND deleted_at IS NULL" : "WHERE deleted_at IS NULL";
    const params = project ? [project] : [];

    const [total, byType, byProject, avgRow, archived, sessions, relations] = await Promise.all([
      this.db.prepare(`SELECT COUNT(*) as n FROM observations ${where}`).bind(...params).first<{ n: number }>(),
      this.db.prepare(`SELECT type, COUNT(*) as n FROM observations ${where} GROUP BY type`).bind(...params).all<{ type: ObsType; n: number }>(),
      this.db.prepare(`SELECT project, COUNT(*) as n FROM observations ${where} GROUP BY project`).bind(...params).all<{ project: string; n: number }>(),
      this.db.prepare(`SELECT AVG(strength) as s FROM observations ${where}`).bind(...params).first<{ s: number }>(),
      this.db.prepare("SELECT COUNT(*) as n FROM observations WHERE archived_at IS NOT NULL AND deleted_at IS NULL").first<{ n: number }>(),
      this.db.prepare("SELECT COUNT(*) as n FROM sessions").first<{ n: number }>(),
      this.db.prepare("SELECT COUNT(*) as n FROM relations").first<{ n: number }>(),
    ]);

    return {
      total_observations: total?.n ?? 0,
      by_type: Object.fromEntries(byType.results.map(r => [r.type, r.n])) as Record<ObsType, number>,
      by_project: Object.fromEntries(byProject.results.map(r => [r.project, r.n])),
      archived: archived?.n ?? 0,
      deleted: 0,
      avg_strength: avgRow?.s ?? 0,
      total_sessions: sessions?.n ?? 0,
      total_relations: relations?.n ?? 0,
    };
  }

  // ── Preference patterns ───────────────────────

  async logSearch(query: string, project: string, resultTypes: ObsType[]): Promise<void> {
    await this.db.prepare(`
      INSERT INTO search_log (id, query, project, result_types, result_count, created_at)
      VALUES (?, ?, ?, ?, ?, ?)
    `).bind(
      crypto.randomUUID(), query, project,
      JSON.stringify(resultTypes), resultTypes.length, Date.now(),
    ).run();
  }

  async getPreferences(project: string, since: number): Promise<PreferencePattern[]> {
    const r = await this.db.prepare(`
      SELECT result_types, COUNT(*) as access_count
      FROM search_log
      WHERE project = ? AND created_at > ?
      GROUP BY result_types
      ORDER BY access_count DESC
      LIMIT 20
    `).bind(project, since).all<{ result_types: string; access_count: number }>();

    return r.results.map(row => {
      const types = JSON.parse(row.result_types) as ObsType[];
      return {
        obs_type: types[0] ?? "discovery",
        topic_family: types.join(","),
        access_count: row.access_count,
      };
    });
  }

  // ── Beliefs (v0.3) ─────────────────────────────────────────

  async saveBelief(belief: Belief): Promise<void> {
    await this.db.prepare(`
      INSERT INTO beliefs (id, project, statement, confidence, evidence_ids, contradicted_by, pinned, created_at, updated_at, deleted_at)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    `).bind(
      belief.id, belief.project, belief.statement, belief.confidence,
      JSON.stringify(belief.evidence_ids), JSON.stringify(belief.contradicted_by),
      belief.pinned ? 1 : 0, belief.created_at, belief.updated_at, belief.deleted_at,
    ).run();
  }

  async updateBelief(id: string, patch: Partial<Belief>): Promise<void> {
    const entries = Object.entries(patch).filter(([k]) => k !== "id");
    const fields = entries.map(([k]) => `${k} = ?`).join(", ");
    const values = entries.map(([, v]) => {
      if (Array.isArray(v)) return JSON.stringify(v);
      return v;
    });
    await this.db.prepare(`UPDATE beliefs SET ${fields} WHERE id = ?`)
      .bind(...values, id).run();
  }

  async getBelief(id: string): Promise<Belief | null> {
    const r = await this.db.prepare("SELECT * FROM beliefs WHERE id = ?").bind(id).first<D1BeliefRow>();
    if (!r) return null;
    return this._coerceBelief(r);
  }

  async listBeliefs(project: string, minConfidence = 0): Promise<Belief[]> {
    const r = await this.db.prepare(`
      SELECT * FROM beliefs
      WHERE project = ? AND confidence >= ? AND deleted_at IS NULL
      ORDER BY confidence DESC
    `).bind(project, minConfidence).all<D1BeliefRow>();
    return r.results.map(row => this._coerceBelief(row));
  }

  async deleteBelief(id: string): Promise<void> {
    await this.db.prepare("UPDATE beliefs SET deleted_at = ? WHERE id = ?")
      .bind(Date.now(), id).run();
  }

  // ── v0.3 consolidation support ──────────────────────────────

  async getObsByRoom(room: string, project: string, limit = 50): Promise<Observation[]> {
    const r = await this.db.prepare(`
      SELECT * FROM observations
      WHERE room = ? AND project = ? AND deleted_at IS NULL AND archived_at IS NULL
      ORDER BY created_at DESC LIMIT ?
    `).bind(room, project, limit).all<Observation>();
    return r.results;
  }

  async markSuperseded(obsId: string, beliefId: string): Promise<void> {
    await this.db.prepare("UPDATE observations SET superseded_by = ? WHERE id = ?")
      .bind(beliefId, obsId).run();
  }

  async getByTimeRange(project: string, from: number, to: number): Promise<Observation[]> {
    const r = await this.db.prepare(`
      SELECT * FROM observations
      WHERE project = ? AND created_at >= ? AND created_at <= ? AND deleted_at IS NULL
      ORDER BY created_at ASC
    `).bind(project, from, to).all<Observation>();
    return r.results;
  }

  // ── Session keep-alive (v0.6) ──────────────────────────

  async touchSession(id: string, lastActivity: number): Promise<boolean> {
    const result = await this.db.prepare(
      "UPDATE sessions SET last_activity = ? WHERE id = ?"
    ).bind(lastActivity, id).run();
    return result.meta?.changes !== 0;
  }

  // ── Helpers ──────────────────────────────────────────────

  private _coerceBelief(row: D1BeliefRow): Belief {
    let evidence_ids: string[] = [];
    let contradicted_by: string[] = [];
    try {
      if (row.evidence_ids) evidence_ids = JSON.parse(row.evidence_ids);
    } catch {
      console.error("[d1] belief evidence_ids parse error", row.id, row.evidence_ids);
    }
    try {
      if (row.contradicted_by) contradicted_by = JSON.parse(row.contradicted_by);
    } catch {
      console.error("[d1] belief contradicted_by parse error", row.id, row.contradicted_by);
    }
    return {
      id: row.id,
      project: row.project,
      statement: row.statement,
      confidence: row.confidence,
      evidence_ids,
      contradicted_by,
      pinned: row.pinned !== 0,
      created_at: row.created_at,
      updated_at: row.updated_at,
      deleted_at: row.deleted_at,
    };
  }
}
