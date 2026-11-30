import type { IStore, StoreStats, PreferencePattern } from "../../core/interfaces";
import type {
  Observation, Session, Relation,
  SearchResult, SearchOpts, SaveResult, ObsType, Belief,
} from "../../core/types";
import { buildExcerpt } from "../../core/utils";

// ─────────────────────────────────────────────
// PostgresStore — self-hosted adapter
// Uses pg (node-postgres) + pg_trgm for FTS
//
// Required extensions:
//   CREATE EXTENSION IF NOT EXISTS pg_trgm;
//   CREATE EXTENSION IF NOT EXISTS unaccent;
//
// Run the consolidated, idempotent schema:
//   psql -v ON_ERROR_STOP=1 -1 $DATABASE_URL -f migrations/other-engines/postgres.sql
// ─────────────────────────────────────────────

type PgClient = {
  query<T = Record<string, unknown>>(sql: string, params?: unknown[]): Promise<{ rows: T[] }>;
};

export class PostgresStore implements IStore {
  constructor(private client: PgClient) { }

  // ── Observations ──────────────────────────────

  async save(obs: Observation): Promise<SaveResult> {
    await this.client.query(`
      INSERT INTO observations (
        id, title, type, content, verbatim, topic_key, scope,
        project, room, session_id, agent, prompt_context, privacy,
        content_hash, strength, access_count, last_accessed, archived_at,
        saliency, pinned, relation_degree, contradiction_count, project_centrality,
        evidence_count, merged_from,
        duplicate_count, revision_count, last_seen_at, deleted_at,
        created_at, updated_at
      ) VALUES (
        $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,
        $15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31
      )
    `, [
      obs.id, obs.title, obs.type, obs.content, obs.verbatim,
      obs.topic_key || null, obs.scope, obs.project, obs.room, obs.session_id,
      obs.agent, obs.prompt_context, obs.privacy, obs.content_hash,
      obs.strength, obs.access_count, obs.last_accessed, obs.archived_at,
      obs.saliency, obs.pinned, obs.relation_degree, obs.contradiction_count, obs.project_centrality,
      obs.evidence_count, obs.merged_from,
      obs.duplicate_count, obs.revision_count, obs.last_seen_at, obs.deleted_at,
      obs.created_at, obs.updated_at,
    ]);
    return { id: obs.id, status: "saved" };
  }

  async update(id: string, patch: Partial<Observation>): Promise<void> {
    const entries = Object.entries(patch).filter(([k]) => k !== "id");
    if (entries.length === 0) return;
    const sets = entries.map(([k], i) => `${k} = $${i + 2}`).join(", ");
    const values = entries.map(([, v]) => v);
    await this.client.query(
      `UPDATE observations SET ${sets} WHERE id = $1`,
      [id, ...values],
    );
  }

  async delete(id: string, hard = false): Promise<void> {
    if (hard) {
      await this.client.query("DELETE FROM observations WHERE id = $1", [id]);
    } else {
      await this.client.query(
        "UPDATE observations SET deleted_at = $1 WHERE id = $2",
        [Date.now(), id],
      );
    }
  }

  async getById(id: string): Promise<Observation | null> {
    const r = await this.client.query<Observation>(
      "SELECT * FROM observations WHERE id = $1",
      [id],
    );
    return r.rows[0] ?? null;
  }

  async getAll(opts?: { project?: string; limit?: number }): Promise<Observation[]> {
    const { project, limit = 1000 } = opts ?? {};
    if (project) {
      const r = await this.client.query<Observation>(
        "SELECT * FROM observations WHERE project = $1 AND deleted_at IS NULL LIMIT $2",
        [project, limit],
      );
      return r.rows;
    }
    const r = await this.client.query<Observation>(
      "SELECT * FROM observations WHERE deleted_at IS NULL LIMIT $1",
      [limit],
    );
    return r.rows;
  }

  // ── Full-text search (generated tsvector column) ─
  // Uses the search_vec column defined in migrations/other-engines/postgres.sql
  // ('ginapse' config: english stemming + unaccent, weighted A/B/C, no type).

  async search(query: string, opts: SearchOpts): Promise<SearchResult[]> {
    const { project, limit = 10, includeArchived = false, since } = opts;

    const conditions: string[] = ["o.deleted_at IS NULL"];
    const params: unknown[] = [];
    let p = 1;

    params.push(query);
    conditions.push(`o.search_vec @@ websearch_to_tsquery('ginapse', $${p++})`);

    if (!includeArchived) conditions.push("o.archived_at IS NULL");
    if (project) { params.push(project); conditions.push(`o.project = $${p++}`); }
    if (since) { params.push(since); conditions.push(`o.created_at >= $${p++}`); }

    params.push(limit);
    const sql = `
      SELECT o.*,
             ts_rank(o.search_vec, websearch_to_tsquery('ginapse', $1)) as _rank
      FROM observations o
      WHERE ${conditions.join(" AND ")}
      ORDER BY _rank DESC
      LIMIT $${p}
    `;

    const r = await this.client.query<Observation & { _rank: number }>(sql, params);

    return r.rows.map(row => ({
      obs: row,
      score: row._rank,
      excerpt: buildExcerpt(row.content, 150),
      sources: ["fts5" as const],
    }));
  }

  // ── Sessions ──────────────────────────────────

  async saveSession(session: Session): Promise<void> {
    await this.client.query(`
      INSERT INTO sessions (id, project, agent, summary, goal, discoveries,
        accomplished, next_steps, files, started_at, ended_at)
      VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
    `, [
      session.id, session.project, session.agent, session.summary,
      session.goal, session.discoveries, session.accomplished,
      session.next_steps, session.files, session.started_at, session.ended_at,
    ]);
  }

  async updateSession(id: string, patch: Partial<Session>): Promise<void> {
    const entries = Object.entries(patch).filter(([k]) => k !== "id");
    if (entries.length === 0) return;
    const sets = entries.map(([k], i) => `${k} = $${i + 2}`).join(", ");
    const values = entries.map(([, v]) => v);
    await this.client.query(`UPDATE sessions SET ${sets} WHERE id = $1`, [id, ...values]);
  }

  async getSession(id: string): Promise<Session | null> {
    const r = await this.client.query<Session>("SELECT * FROM sessions WHERE id = $1", [id]);
    return r.rows[0] ?? null;
  }

  async touchSession(id: string, lastActivity: number): Promise<boolean> {
    const r = await this.client.query(
      "UPDATE sessions SET last_activity = $1 WHERE id = $2 RETURNING id",
      [lastActivity, id]
    );
    return (r as any).rowCount > 0;
  }

  // ── Context ───────────────────────────────────

  async context(project: string, limit = 20): Promise<Observation[]> {
    const r = await this.client.query<Observation>(`
      SELECT * FROM observations
      WHERE project = $1 AND deleted_at IS NULL AND archived_at IS NULL
      ORDER BY created_at DESC LIMIT $2
    `, [project, limit]);
    return r.rows;
  }

  async timeline(sessionId: string): Promise<Observation[]> {
    const r = await this.client.query<Observation>(`
      SELECT * FROM observations
      WHERE session_id = $1 AND deleted_at IS NULL
      ORDER BY created_at ASC
    `, [sessionId]);
    return r.rows;
  }

  // ── Relations ─────────────────────────────────

  async saveRelation(relation: Relation): Promise<void> {
    await this.client.query(`
      INSERT INTO relations (source_id, target_id, type, strength, evidence, created_at, provenance, confidence, extractor)
      VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
      ON CONFLICT (source_id, target_id, type) DO UPDATE
        SET strength = EXCLUDED.strength,
            evidence = EXCLUDED.evidence,
            provenance = EXCLUDED.provenance,
            confidence = EXCLUDED.confidence,
            extractor = EXCLUDED.extractor
    `, [
      relation.source_id, relation.target_id, relation.type,
      relation.strength, relation.evidence, relation.created_at,
      relation.provenance ?? "EXTRACTED",
      relation.confidence ?? relation.strength,
      relation.extractor ?? null,
    ]);
  }

  async getRelations(obsId: string): Promise<Relation[]> {
    const r = await this.client.query<Relation>(`
      SELECT * FROM relations
      WHERE source_id = $1 OR target_id = $1
      ORDER BY strength DESC
    `, [obsId]);
    return r.rows;
  }

  async updateRelationStrength(sourceId: string, targetId: string, strength: number): Promise<void> {
    await this.client.query(
      "UPDATE relations SET strength = $1 WHERE source_id = $2 AND target_id = $3",
      [strength, sourceId, targetId],
    );
  }

  async findRelation(sourceId: string, targetId: string, type: string): Promise<Relation | null> {
    const { rows } = await this.client.query<Relation>(
      "SELECT * FROM relations WHERE source_id = $1 AND target_id = $2 AND type = $3 LIMIT 1",
      [sourceId, targetId, type],
    );
    return rows[0] ?? null;
  }

  async updateRelation(relation: Relation): Promise<void> {
    await this.saveRelation(relation);
  }

  async deleteRelation(sourceId: string, targetId: string, type: string): Promise<void> {
    await this.client.query(
      "DELETE FROM relations WHERE source_id = $1 AND target_id = $2 AND type = $3",
      [sourceId, targetId, type],
    );
  }

  async findRelationsBetween(sourceId: string, targetId: string): Promise<Relation[]> {
    const { rows } = await this.client.query<Relation>(
      "SELECT * FROM relations WHERE (source_id = $1 AND target_id = $2) OR (source_id = $2 AND target_id = $1)",
      [sourceId, targetId],
    );
    return rows;
  }

  // ── Decay ─────────────────────────────────────

  async updateDecay(id: string, strength: number, accessCount: number, lastAccessed: number): Promise<void> {
    await this.client.query(`
      UPDATE observations
      SET strength = $1, access_count = $2, last_accessed = $3, updated_at = $4
      WHERE id = $5
    `, [strength, accessCount, lastAccessed, Date.now(), id]);
  }

  async archive(id: string): Promise<void> {
    await this.client.query(
      "UPDATE observations SET archived_at = $1 WHERE id = $2",
      [Date.now(), id],
    );
  }

  async getWeak(threshold: number): Promise<Observation[]> {
    // Use archivable_observations view: requires BOTH low strength AND low saliency AND NOT pinned
    const r = await this.client.query<Observation>(`
      SELECT o.* FROM observations o
      INNER JOIN archivable_observations a ON o.id = a.id
      WHERE o.strength < $1
      LIMIT 500
    `, [threshold]);
    return r.rows;
  }

  async reinforce(id: string): Promise<void> {
    await this.client.query(`
      UPDATE observations SET
        access_count  = access_count + 1,
        last_accessed = $1,
        strength      = LEAST(1.0, strength + 0.05),
        updated_at    = $1
      WHERE id = $2
    `, [Date.now(), id]);
  }

  // ── Hygiene ───────────────────────────────────

  async findByHash(hash: string, project: string, since: number): Promise<Observation | null> {
    const r = await this.client.query<Observation>(`
      SELECT * FROM observations
      WHERE content_hash = $1 AND project = $2 AND created_at > $3 AND deleted_at IS NULL
      LIMIT 1
    `, [hash, project, since]);
    return r.rows[0] ?? null;
  }

  async findByTopicKey(topicKey: string, project: string, scope: string): Promise<Observation | null> {
    if (!topicKey) return null;
    const r = await this.client.query<Observation>(`
      SELECT * FROM observations
      WHERE topic_key = $1 AND project = $2 AND scope = $3 AND deleted_at IS NULL
      LIMIT 1
    `, [topicKey, project, scope]);
    return r.rows[0] ?? null;
  }

  // ── Stats ─────────────────────────────────────

  async stats(project?: string): Promise<StoreStats> {
    const where = project ? "WHERE project = $1 AND deleted_at IS NULL" : "WHERE deleted_at IS NULL";
    const params = project ? [project] : [];

    const [total, byType, byProject, avgRow, archived, sessions, relations, pinned, avgSal, reinforced] = await Promise.all([
      this.client.query<{ n: string }>(`SELECT COUNT(*) as n FROM observations ${where}`, params),
      this.client.query<{ type: ObsType; n: string }>(`SELECT type, COUNT(*) as n FROM observations ${where} GROUP BY type`, params),
      this.client.query<{ project: string; n: string }>(`SELECT project, COUNT(*) as n FROM observations ${where} GROUP BY project`, params),
      this.client.query<{ s: string }>(`SELECT AVG(strength) as s FROM observations ${where}`, params),
      this.client.query<{ n: string }>("SELECT COUNT(*) as n FROM observations WHERE archived_at IS NOT NULL AND deleted_at IS NULL"),
      this.client.query<{ n: string }>("SELECT COUNT(*) as n FROM sessions"),
      this.client.query<{ n: string }>("SELECT COUNT(*) as n FROM relations"),
      this.client.query<{ n: string }>("SELECT COUNT(*) as n FROM observations WHERE pinned = true AND deleted_at IS NULL"),
      this.client.query<{ s: string }>("SELECT AVG(saliency) as s FROM observations WHERE deleted_at IS NULL"),
      this.client.query<{ n: string }>("SELECT COUNT(*) as n FROM observations WHERE evidence_count > 1 AND deleted_at IS NULL"),
    ]);

    return {
      total_observations: parseInt(total.rows[0]?.n ?? "0"),
      by_type: Object.fromEntries(byType.rows.map(r => [r.type, parseInt(r.n)])) as Record<ObsType, number>,
      by_project: Object.fromEntries(byProject.rows.map(r => [r.project, parseInt(r.n)])),
      archived: parseInt(archived.rows[0]?.n ?? "0"),
      deleted: 0,
      avg_strength: parseFloat(avgRow.rows[0]?.s ?? "0"),
      total_sessions: parseInt(sessions.rows[0]?.n ?? "0"),
      total_relations: parseInt(relations.rows[0]?.n ?? "0"),
      pinned_count: parseInt(pinned.rows[0]?.n ?? "0"),
      avg_saliency: parseFloat(avgSal.rows[0]?.s ?? "0"),
      reinforced_count: parseInt(reinforced.rows[0]?.n ?? "0"),
    };
  }

  // ── Preference patterns ───────────────────────

  async logSearch(query: string, project: string, resultTypes: ObsType[]): Promise<void> {
    await this.client.query(`
      INSERT INTO search_log (id, query, project, result_types, result_count, created_at)
      VALUES ($1,$2,$3,$4,$5,$6)
    `, [
      crypto.randomUUID(), query, project,
      JSON.stringify(resultTypes), resultTypes.length, Date.now(),
    ]);
  }

  async getPreferences(project: string, since: number): Promise<PreferencePattern[]> {
    const r = await this.client.query<{ result_types: string; access_count: string }>(`
      SELECT result_types, COUNT(*) as access_count
      FROM search_log
      WHERE project = $1 AND created_at > $2
      GROUP BY result_types
      ORDER BY access_count DESC
      LIMIT 20
    `, [project, since]);

    return r.rows.map(row => {
      const types = JSON.parse(row.result_types) as ObsType[];
      return {
        obs_type: types[0] ?? "discovery",
        topic_family: types.join(","),
        access_count: parseInt(row.access_count),
      };
    });
  }

  // ── Beliefs (v0.3) ─────────────────────────────────────────

  async saveBelief(belief: Belief): Promise<void> {
    await this.client.query(`
      INSERT INTO beliefs (id, project, statement, confidence, evidence_ids, contradicted_by, pinned, created_at, updated_at, deleted_at)
      VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
    `, [
      belief.id, belief.project, belief.statement, belief.confidence,
      JSON.stringify(belief.evidence_ids), JSON.stringify(belief.contradicted_by),
      belief.pinned, belief.created_at, belief.updated_at, belief.deleted_at,
    ]);
  }

  async updateBelief(id: string, patch: Partial<Belief>): Promise<void> {
    const entries = Object.entries(patch).filter(([k]) => k !== "id");
    if (entries.length === 0) return;
    const sets = entries.map(([k], i) => k + " = $" + String(i + 2)).join(", ");
    const values = entries.map(([, v]) => Array.isArray(v) ? JSON.stringify(v) : v);
    await this.client.query(
      `UPDATE beliefs SET ${sets} WHERE id = $1`,
      [id, ...values],
    );
  }

  async getBelief(id: string): Promise<Belief | null> {
    const r = await this.client.query<any>(
      "SELECT * FROM beliefs WHERE id = $1",
      [id],
    );
    if (!r.rows[0]) return null;
    return this._coerceBelief(r.rows[0]);
  }

  async listBeliefs(project: string, minConfidence = 0): Promise<Belief[]> {
    const r = await this.client.query<any>(`
      SELECT * FROM beliefs
      WHERE project = $1 AND confidence >= $2 AND deleted_at IS NULL
      ORDER BY confidence DESC
    `, [project, minConfidence]);
    return r.rows.map((row: any) => this._coerceBelief(row));
  }

  async deleteBelief(id: string): Promise<void> {
    await this.client.query(
      "UPDATE beliefs SET deleted_at = $1 WHERE id = $2",
      [Date.now(), id],
    );
  }

  // ── v0.3 consolidation support ──────────────────────────────

  async getObsByRoom(room: string, project: string, limit = 50): Promise<Observation[]> {
    const r = await this.client.query<Observation>(`
      SELECT * FROM observations
      WHERE room = $1 AND project = $2 AND deleted_at IS NULL AND archived_at IS NULL
      ORDER BY created_at DESC LIMIT $3
    `, [room, project, limit]);
    return r.rows;
  }

  async markSuperseded(obsId: string, beliefId: string): Promise<void> {
    await this.client.query(
      "UPDATE observations SET superseded_by = $1 WHERE id = $2",
      [beliefId, obsId],
    );
  }

  async getByTimeRange(project: string, from: number, to: number): Promise<Observation[]> {
    const r = await this.client.query<Observation>(`
      SELECT * FROM observations
      WHERE project = $1 AND created_at >= $2 AND created_at <= $3 AND deleted_at IS NULL
      ORDER BY created_at ASC
    `, [project, from, to]);
    return r.rows;
  }

  private _coerceBelief(row: any): Belief {
    return {
      ...row,
      evidence_ids: JSON.parse(row.evidence_ids ?? "[]"),
      contradicted_by: JSON.parse(row.contradicted_by ?? "[]"),
    };
  }
}