import { createRequire } from "module";
import type { IStore, StoreStats, PreferencePattern } from "../../core/interfaces";
import type {
  Observation, Session, Relation, SearchResult,
  SearchOpts, SaveResult, ObsType, Belief,
} from "../../core/types";
import { buildExcerpt } from "../../core/utils";

// better-sqlite3 is CJS-only — createRequire is the ESM-safe loader
const _require = createRequire(import.meta.url);

// ─────────────────────────────────────────────
// SQLiteStore — local adapter
// Uses better-sqlite3 (sync API, fast, zero config)
// Drop-in replacement for D1Store
// ─────────────────────────────────────────────

export class SQLiteStore implements IStore {
  private db: BetterSQLite3.Database;

  constructor(dbPath: string, private schema: string) {
    const Database = _require("better-sqlite3");
    this.db = new Database(dbPath);
    this.db.pragma("journal_mode = WAL");
    this.db.pragma("foreign_keys = ON");
    this.db.exec(schema);
  }

  // ── Observations ──────────────────────────────

  async save(obs: Observation): Promise<SaveResult> {
    this.db.prepare(`
      INSERT INTO observations (
        id, title, type, content, verbatim, topic_key, scope,
        project, room, session_id, agent, prompt_context, privacy,
        content_hash, strength, access_count, last_accessed, archived_at,
        duplicate_count, revision_count, last_seen_at, deleted_at,
        created_at, updated_at
      ) VALUES (
        @id, @title, @type, @content, @verbatim, @topic_key, @scope,
        @project, @room, @session_id, @agent, @prompt_context, @privacy,
        @content_hash, @strength, @access_count, @last_accessed, @archived_at,
        @duplicate_count, @revision_count, @last_seen_at, @deleted_at,
        @created_at, @updated_at
      )
    `).run(obs);
    return { id: obs.id, status: "saved" };
  }

  async update(id: string, patch: Partial<Observation>): Promise<void> {
    const fields = Object.keys(patch)
      .map(k => `${k} = @${k}`)
      .join(", ");
    this.db.prepare(`UPDATE observations SET ${fields} WHERE id = @id`)
      .run({ ...patch, id });
  }

  async delete(id: string, hard = false): Promise<void> {
    if (hard) {
      this.db.prepare("DELETE FROM observations WHERE id = ?").run(id);
    } else {
      this.db.prepare("UPDATE observations SET deleted_at = ? WHERE id = ?")
        .run(Date.now(), id);
    }
  }

  async getById(id: string): Promise<Observation | null> {
    return this.db.prepare("SELECT * FROM observations WHERE id = ?").get(id) as Observation ?? null;
  }

  async getAll(opts?: { project?: string; limit?: number }): Promise<Observation[]> {
    const { project, limit = 1000 } = opts ?? {};
    if (project) {
      return this.db.prepare(
        "SELECT * FROM observations WHERE project = ? AND deleted_at IS NULL LIMIT ?"
      ).all(project, limit) as Observation[];
    }
    return this.db.prepare(
      "SELECT * FROM observations WHERE deleted_at IS NULL LIMIT ?"
    ).all(limit) as Observation[];
  }

  // ── FTS5 keyword search ───────────────────────

  async search(query: string, opts: SearchOpts): Promise<SearchResult[]> {
    const { project, limit = 10, includeArchived = false, since } = opts;

    let sql = `
      SELECT o.*, snippet(observations_fts, 1, '[', ']', '...', 20) as _excerpt,
             bm25(observations_fts) as _rank
      FROM observations_fts
      JOIN observations o ON o.rowid = observations_fts.rowid
      WHERE observations_fts MATCH ?
        AND o.deleted_at IS NULL
    `;
    const params: unknown[] = [query === "*" ? "*" : `"${query.replace(/"/g, '""')}"`];

    if (!includeArchived) { sql += " AND o.archived_at IS NULL"; }
    if (project) { sql += " AND o.project = ?"; params.push(project); }
    if (since) { sql += " AND o.created_at >= ?"; params.push(since); }

    sql += " ORDER BY _rank LIMIT ?";
    params.push(limit);

    const rows = this.db.prepare(sql).all(...params) as (Observation & { _excerpt: string; _rank: number })[];

    return rows.map(r => ({
      obs: r,
      score: 1 / (1 + Math.abs(r._rank)), // BM25 is negative in SQLite
      excerpt: r._excerpt ?? buildExcerpt(r.content, 150),
      sources: ["fts5" as const],
    }));
  }

  // ── Sessions ──────────────────────────────────

  async saveSession(session: Session): Promise<void> {
    this.db.prepare(`
      INSERT INTO sessions (id, project, agent, summary, goal, discoveries,
        accomplished, next_steps, files, started_at, ended_at)
      VALUES (@id, @project, @agent, @summary, @goal, @discoveries,
        @accomplished, @next_steps, @files, @started_at, @ended_at)
    `).run(session);
  }

  async updateSession(id: string, patch: Partial<Session>): Promise<void> {
    const fields = Object.keys(patch).map(k => `${k} = @${k}`).join(", ");
    this.db.prepare(`UPDATE sessions SET ${fields} WHERE id = @id`).run({ ...patch, id });
  }

  async getSession(id: string): Promise<Session | null> {
    return this.db.prepare("SELECT * FROM sessions WHERE id = ?").get(id) as Session ?? null;
  }

  async touchSession(id: string, lastActivity: number): Promise<boolean> {
    // better-sqlite3 run() returns void — check affected rows via a second query
    this.db.prepare(
      "UPDATE sessions SET last_activity = ? WHERE id = ?"
    ).run(lastActivity, id);
    const row = this.db.prepare("SELECT 1 FROM sessions WHERE id = ?").get(id);
    return row !== undefined;
  }

  // ── Context ───────────────────────────────────

  async context(project: string, limit = 20): Promise<Observation[]> {
    return this.db.prepare(`
      SELECT * FROM observations
      WHERE project = ? AND deleted_at IS NULL AND archived_at IS NULL
      ORDER BY created_at DESC
      LIMIT ?
    `).all(project, limit) as Observation[];
  }

  async timeline(sessionId: string): Promise<Observation[]> {
    return this.db.prepare(`
      SELECT * FROM observations
      WHERE session_id = ? AND deleted_at IS NULL
      ORDER BY created_at ASC
    `).all(sessionId) as Observation[];
  }

  // ── Relations (graph) ─────────────────────────

  async saveRelation(relation: Relation): Promise<void> {
    this.db.prepare(`
      INSERT OR REPLACE INTO relations (source_id, target_id, type, strength, evidence, created_at, provenance, confidence, extractor)
      VALUES (@source_id, @target_id, @type, @strength, @evidence, @created_at, @provenance, @confidence, @extractor)
    `).run({
      ...relation,
      provenance: relation.provenance ?? "EXTRACTED",
      confidence: relation.confidence ?? relation.strength,
      extractor: relation.extractor ?? null,
    });
  }

  async getRelations(obsId: string): Promise<Relation[]> {
    return this.db.prepare(`
      SELECT * FROM relations WHERE source_id = ? OR target_id = ?
      ORDER BY strength DESC
    `).all(obsId, obsId) as Relation[];
  }

  async updateRelationStrength(sourceId: string, targetId: string, strength: number): Promise<void> {
    this.db.prepare(
      "UPDATE relations SET strength = ? WHERE source_id = ? AND target_id = ?"
    ).run(strength, sourceId, targetId);
  }

  async findRelation(sourceId: string, targetId: string, type: string): Promise<Relation | null> {
    const row = this.db.prepare(
      "SELECT * FROM relations WHERE source_id = ? AND target_id = ? AND type = ? LIMIT 1"
    ).get(sourceId, targetId, type) as Relation | undefined;
    return row ?? null;
  }

  async updateRelation(relation: Relation): Promise<void> {
    await this.saveRelation(relation);
  }

  async deleteRelation(sourceId: string, targetId: string, type: string): Promise<void> {
    this.db.prepare(
      "DELETE FROM relations WHERE source_id = ? AND target_id = ? AND type = ?"
    ).run(sourceId, targetId, type);
  }

  async findRelationsBetween(sourceId: string, targetId: string): Promise<Relation[]> {
    return this.db.prepare(
      "SELECT * FROM relations WHERE (source_id = ? AND target_id = ?) OR (source_id = ? AND target_id = ?)"
    ).all(sourceId, targetId, targetId, sourceId) as Relation[];
  }

  // ── Decay ─────────────────────────────────────

  async updateDecay(id: string, strength: number, accessCount: number, lastAccessed: number): Promise<void> {
    this.db.prepare(`
      UPDATE observations SET strength = ?, access_count = ?, last_accessed = ?, updated_at = ?
      WHERE id = ?
    `).run(strength, accessCount, lastAccessed, Date.now(), id);
  }

  async archive(id: string): Promise<void> {
    this.db.prepare("UPDATE observations SET archived_at = ? WHERE id = ?")
      .run(Date.now(), id);
  }

  async getWeak(threshold: number): Promise<Observation[]> {
    // Use archivable_observations view: requires BOTH low strength AND low saliency AND NOT pinned
    return this.db.prepare(`
      SELECT o.* FROM observations o
      INNER JOIN archivable_observations a ON o.id = a.id
      WHERE o.strength < ?
      LIMIT 500
    `).all(threshold) as Observation[];
  }

  async reinforce(id: string): Promise<void> {
    this.db.prepare(`
      UPDATE observations
      SET access_count  = access_count + 1,
          last_accessed = ?,
          strength      = MIN(1.0, strength + 0.05),
          updated_at    = ?
      WHERE id = ?
    `).run(Date.now(), Date.now(), id);
  }

  // ── Hygiene ───────────────────────────────────

  async findByHash(hash: string, project: string, since: number): Promise<Observation | null> {
    return this.db.prepare(`
      SELECT * FROM observations
      WHERE content_hash = ? AND project = ? AND created_at > ? AND deleted_at IS NULL
      LIMIT 1
    `).get(hash, project, since) as Observation ?? null;
  }

  async findByTopicKey(topicKey: string, project: string, scope: string): Promise<Observation | null> {
    return this.db.prepare(`
      SELECT * FROM observations
      WHERE topic_key = ? AND project = ? AND scope = ? AND deleted_at IS NULL
      LIMIT 1
    `).get(topicKey, project, scope) as Observation ?? null;
  }

  // ── Stats ─────────────────────────────────────

  async stats(project?: string): Promise<StoreStats> {
    const where = project ? "WHERE project = ? AND deleted_at IS NULL" : "WHERE deleted_at IS NULL";
    const params = project ? [project] : [];

    const total = (this.db.prepare(
      `SELECT COUNT(*) as n FROM observations ${where}`
    ).get(...params) as any).n;

    const byType = this.db.prepare(
      `SELECT type, COUNT(*) as n FROM observations ${where} GROUP BY type`
    ).all(...params) as { type: ObsType; n: number }[];

    const byProject = this.db.prepare(
      `SELECT project, COUNT(*) as n FROM observations ${where} GROUP BY project`
    ).all(...params) as { project: string; n: number }[];

    const avgStrength = (this.db.prepare(
      `SELECT AVG(strength) as s FROM observations ${where}`
    ).get(...params) as any).s ?? 0;

    const archived = (this.db.prepare(
      `SELECT COUNT(*) as n FROM observations WHERE archived_at IS NOT NULL AND deleted_at IS NULL`
    ).get() as any).n;

    const totalSessions = (this.db.prepare("SELECT COUNT(*) as n FROM sessions").get() as any).n;
    const totalRelations = (this.db.prepare("SELECT COUNT(*) as n FROM relations").get() as any).n;

    return {
      total_observations: total,
      by_type: Object.fromEntries(byType.map(r => [r.type, r.n])) as Record<ObsType, number>,
      by_project: Object.fromEntries(byProject.map(r => [r.project, r.n])),
      archived,
      deleted: 0,
      avg_strength: avgStrength,
      total_sessions: totalSessions,
      total_relations: totalRelations,
    };
  }

  // ── Preference patterns ───────────────────────

  async logSearch(query: string, project: string, resultTypes: ObsType[]): Promise<void> {
    this.db.prepare(`
      INSERT INTO search_log (id, query, project, result_types, result_count, created_at)
      VALUES (?, ?, ?, ?, ?, ?)
    `).run(
      Math.random().toString(36).slice(2),
      query, project,
      JSON.stringify(resultTypes),
      resultTypes.length,
      Date.now(),
    );
  }

  async getPreferences(project: string, since: number): Promise<PreferencePattern[]> {
    return this.db.prepare(`
      SELECT result_types, COUNT(*) as access_count
      FROM search_log
      WHERE project = ? AND created_at > ?
      GROUP BY result_types
      ORDER BY access_count DESC
      LIMIT 20
    `).all(project, since).map((r: any) => {
      const types = JSON.parse(r.result_types) as ObsType[];
      return {
        obs_type: types[0] ?? "discovery",
        topic_family: types.join(","),
        access_count: r.access_count,
      };
    });
  }

  // ── Beliefs (v0.3) ─────────────────────────────────────────

  async saveBelief(belief: Belief): Promise<void> {
    this.db.prepare(`
      INSERT INTO beliefs (id, project, statement, confidence, evidence_ids, contradicted_by, pinned, created_at, updated_at, deleted_at)
      VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
    `).run(
      belief.id, belief.project, belief.statement, belief.confidence,
      JSON.stringify(belief.evidence_ids), JSON.stringify(belief.contradicted_by),
      belief.pinned ? 1 : 0, belief.created_at, belief.updated_at, belief.deleted_at,
    );
  }

  async updateBelief(id: string, patch: Partial<Belief>): Promise<void> {
    const entries = Object.entries(patch).filter(([k]) => k !== "id");
    if (entries.length === 0) return;
    const sets = entries.map(([k]) => `${k} = ?`).join(", ");
    const values = entries.map(([, v]) => Array.isArray(v) ? JSON.stringify(v) : v);
    this.db.prepare(`UPDATE beliefs SET ${sets} WHERE id = ?`).run(...values, id);
  }

  async getBelief(id: string): Promise<Belief | null> {
    const row = this.db.prepare("SELECT * FROM beliefs WHERE id = ?").get(id) as any;
    if (!row) return null;
    return this._coerceBelief(row);
  }

  async listBeliefs(project: string, minConfidence = 0): Promise<Belief[]> {
    const rows = this.db.prepare(`
      SELECT * FROM beliefs
      WHERE project = ? AND confidence >= ? AND deleted_at IS NULL
      ORDER BY confidence DESC
    `).all(project, minConfidence) as any[];
    return rows.map(row => this._coerceBelief(row));
  }

  async deleteBelief(id: string): Promise<void> {
    this.db.prepare("UPDATE beliefs SET deleted_at = ? WHERE id = ?").run(Date.now(), id);
  }

  // ── v0.3 consolidation support ──────────────────────────────

  async getObsByRoom(room: string, project: string, limit = 50): Promise<Observation[]> {
    const rows = this.db.prepare(`
      SELECT * FROM observations
      WHERE room = ? AND project = ? AND deleted_at IS NULL AND archived_at IS NULL
      ORDER BY created_at DESC LIMIT ?
    `).all(room, project, limit) as Observation[];
    return rows;
  }

  async markSuperseded(obsId: string, beliefId: string): Promise<void> {
    this.db.prepare("UPDATE observations SET superseded_by = ? WHERE id = ?").run(beliefId, obsId);
  }

  async getByTimeRange(project: string, from: number, to: number): Promise<Observation[]> {
    const rows = this.db.prepare(`
      SELECT * FROM observations
      WHERE project = ? AND created_at >= ? AND created_at <= ? AND deleted_at IS NULL
      ORDER BY created_at ASC
    `).all(project, from, to) as Observation[];
    return rows;
  }

  private _coerceBelief(row: any): Belief {
    return {
      ...row,
      evidence_ids: JSON.parse(row.evidence_ids ?? "[]"),
      contradicted_by: JSON.parse(row.contradicted_by ?? "[]"),
      pinned: row.pinned !== 0,
    };
  }
}

// Minimal type shim — replaced by real better-sqlite3 types at runtime
namespace BetterSQLite3 {
  export interface Database {
    pragma(s: string): void;
    exec(s: string): void;
    prepare(s: string): Statement;
  }
  export interface Statement {
    run(...args: unknown[]): void;
    get(...args: unknown[]): unknown;
    all(...args: unknown[]): unknown[];
  }
}
