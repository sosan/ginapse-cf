import type { IStore, IVectorStore, StoreStats, PreferencePattern, VectorQueryOpts } from "../../core/interfaces";
import type {
  Observation, Session, Relation,
  SearchResult, SearchOpts, SaveResult,
  EmbeddingMap, VectorMatch, ObsType, Belief,
} from "../../core/types";
import { buildExcerpt } from "../../core/utils";

// ─────────────────────────────────────────────
// ClickHouseStore
// Implements BOTH IStore and IVectorStore.
// One system replaces Postgres + Qdrant entirely.
//
// Uses ClickHouse HTTP API — no client library needed.
// Tested with ClickHouse 23.x+
//
// VPS setup:
//   docker run -d --name clickhouse \
//     -p 8123:8123 -p 9000:9000 \
//     -v $(pwd)/ch-data:/var/lib/clickhouse \
//     clickhouse/clickhouse-server:23-alpine
//
//   curl -X POST http://localhost:8123 \
//     --data-binary @migrations/other-engines/clickhouse.sql
// ─────────────────────────────────────────────

type Level = "root" | "wing" | "room" | "drawer";
const VECTOR_TABLE: Record<Level, string> = {
  root: "vectors_root",
  wing: "vectors_wing",
  room: "vectors_room",
  drawer: "vectors_drawer",
};

export class ClickHouseStore implements IStore, IVectorStore {
  constructor(
    private baseUrl: string = "http://localhost:8123",
    private database: string = "default",
    private user: string = "default",
    private password: string = "",
  ) { }

  // ─────────────────────────────────────────────
  // IStore — observations
  // ─────────────────────────────────────────────

  async save(obs: Observation): Promise<SaveResult> {
    // ReplacingMergeTree handles upserts — just INSERT
    await this._insert("observations", [this._obsToRow(obs)]);
    return { id: obs.id, status: "saved" };
  }

  async update(id: string, patch: Partial<Observation>): Promise<void> {
    // ClickHouse is append-only — fetch, merge, re-insert
    const existing = await this.getById(id);
    if (!existing) return;
    const merged = { ...existing, ...patch, updated_at: Date.now() };
    await this._insert("observations", [this._obsToRow(merged)]);
  }

  // IStore.delete
  async delete(id: string, hard?: boolean): Promise<void>;
  // IVectorStore.delete
  async delete(ids: string[]): Promise<void>;
  async delete(idOrIds: string | string[], hard?: boolean): Promise<void> {
    if (typeof idOrIds === "string") {
      if (hard) {
        await this._query(`DELETE FROM observations WHERE id = '${esc(idOrIds)}'`);
      } else {
        await this.update(idOrIds, { deleted_at: Date.now() });
      }
    } else {
      await Promise.all((["root", "wing", "room", "drawer"] as Level[]).map(level =>
        this._query(`DELETE FROM ${VECTOR_TABLE[level]} WHERE obs_id IN (${idOrIds.map(id => `'${esc(id)}'`).join(", ")})`)
      ));
    }
  }

  async getById(id: string): Promise<Observation | null> {
    const rows = await this._select<Observation>(
      `SELECT * FROM observations FINAL WHERE id = '${esc(id)}' LIMIT 1`
    );
    return rows[0] ?? null;
  }

  async getAll(opts?: { project?: string; limit?: number }): Promise<Observation[]> {
    const { project, limit = 1000 } = opts ?? {};
    const where = project
      ? `WHERE project = '${esc(project)}' AND deleted_at = 0`
      : `WHERE deleted_at = 0`;
    return this._select<Observation>(
      `SELECT * FROM observations FINAL ${where} LIMIT ${limit}`
    );
  }

  // ── Full-text search ──────────────────────────
  // Uses tokenbf_v1 bloom filter + hasToken() for fast keyword matching
  // Falls back to LIKE for partial matches

  async search(query: string, opts: SearchOpts): Promise<SearchResult[]> {
    const { project, limit = 10, includeArchived = false, since } = opts;
    const terms = query.trim().split(/\s+/).filter(Boolean);

    const conditions: string[] = ["deleted_at = 0"];
    if (!includeArchived) conditions.push("archived_at = 0");
    if (project) conditions.push(`project = '${esc(project)}'`);
    if (since) conditions.push(`created_at >= ${since}`);

    // Bloom filter conditions — fast pre-filter
    if (terms.length > 0) {
      const tokenConditions = terms.map(t =>
        `(hasToken(title, '${esc(t)}') OR hasToken(content, '${esc(t)}'))`
      );
      conditions.push(`(${tokenConditions.join(" OR ")})`);
    }

    // Relevance score: count of matching tokens in title (weighted 2x) + content
    const scoreExpr = terms.length > 0
      ? terms.map(t =>
        `(multiSearchAny(lower(title), ['${esc(t.toLowerCase())}']) * 2 +
            multiSearchAny(lower(content), ['${esc(t.toLowerCase())}']))`
      ).join(" + ")
      : "1";

    const sql = `
      SELECT *,
             (${scoreExpr}) AS _score
      FROM observations FINAL
      WHERE ${conditions.join(" AND ")}
      ORDER BY _score DESC, strength DESC
      LIMIT ${limit}
      FORMAT JSONEachRow
    `;

    const rows = await this._select<Observation & { _score: number }>(sql);

    return rows.map(row => ({
      obs: this._rowToObs(row as unknown as Record<string, unknown>),
      score: row._score / (terms.length * 3 || 1), // normalize 0-1
      excerpt: buildExcerpt(row.content, 150),
      sources: ["fts5" as const],
    }));
  }

  // ── Sessions ──────────────────────────────────

  async saveSession(session: Session): Promise<void> {
    await this._insert("sessions", [{
      id: session.id,
      project: session.project,
      agent: session.agent ?? "",
      summary: session.summary ?? "",
      goal: session.goal ?? "",
      discoveries: session.discoveries ?? "",
      accomplished: session.accomplished ?? "",
      next_steps: session.next_steps ?? "",
      files: session.files ?? "",
      started_at: session.started_at,
      ended_at: session.ended_at ?? 0,
    }]);
  }

  async updateSession(id: string, patch: Partial<Session>): Promise<void> {
    const existing = await this.getSession(id);
    if (!existing) return;
    await this.saveSession({ ...existing, ...patch });
  }

  async getSession(id: string): Promise<Session | null> {
    const rows = await this._select<Session>(
      `SELECT * FROM sessions FINAL WHERE id = '${esc(id)}' LIMIT 1`
    );
    return rows[0] ?? null;
  }

  async touchSession(id: string, lastActivity: number): Promise<boolean> {
    const existing = await this.getSession(id);
    if (!existing) return false;
    await this.saveSession({ ...existing, last_activity: lastActivity });
    return true;
  }

  // ── Context ───────────────────────────────────

  async context(project: string, limit = 20): Promise<Observation[]> {
    const rows = await this._select<Observation>(`
      SELECT * FROM observations FINAL
      WHERE project = '${esc(project)}'
        AND deleted_at = 0 AND archived_at = 0
      ORDER BY created_at DESC
      LIMIT ${limit}
    `);
    return rows.map(r => this._rowToObs(r as unknown as Record<string, unknown>));
  }

  async timeline(sessionId: string): Promise<Observation[]> {
    const rows = await this._select<Observation>(`
      SELECT * FROM observations FINAL
      WHERE session_id = '${esc(sessionId)}' AND deleted_at = 0
      ORDER BY created_at ASC
    `);
    return rows.map(r => this._rowToObs(r as unknown as Record<string, unknown>));
  }

  // ── Relations ─────────────────────────────────

  async saveRelation(relation: Relation): Promise<void> {
    await this._insert("relations", [{
      source_id: relation.source_id,
      target_id: relation.target_id,
      type: relation.type,
      strength: relation.strength,
      evidence: relation.evidence,
      created_at: relation.created_at,
      provenance: relation.provenance ?? "EXTRACTED",
      confidence: relation.confidence ?? relation.strength,
      extractor: relation.extractor ?? null,
    }]);
  }

  async getRelations(obsId: string): Promise<Relation[]> {
    return this._select<Relation>(`
      SELECT * FROM relations FINAL
      WHERE source_id = '${esc(obsId)}' OR target_id = '${esc(obsId)}'
      ORDER BY strength DESC
    `);
  }

  async updateRelationStrength(sourceId: string, targetId: string, strength: number): Promise<void> {
    const rows = await this._select<Relation>(`
      SELECT * FROM relations FINAL
      WHERE source_id = '${esc(sourceId)}' AND target_id = '${esc(targetId)}'
      LIMIT 1
    `);
    if (rows[0]) {
      await this.saveRelation({ ...rows[0], strength, created_at: Date.now() });
    }
  }

  async findRelation(sourceId: string, targetId: string, type: string): Promise<Relation | null> {
    const rows = await this._select<Relation>(`
      SELECT * FROM relations FINAL
      WHERE source_id = '${esc(sourceId)}' AND target_id = '${esc(targetId)}' AND type = '${esc(type)}'
      LIMIT 1
    `);
    return rows[0] ?? null;
  }

  async updateRelation(relation: Relation): Promise<void> {
    await this.saveRelation(relation);
  }

  async deleteRelation(sourceId: string, targetId: string, type: string): Promise<void> {
    await this._mutate(
      `DELETE FROM relations WHERE source_id = '${esc(sourceId)}' AND target_id = '${esc(targetId)}' AND type = '${esc(type)}'`,
    );
  }

  async findRelationsBetween(sourceId: string, targetId: string): Promise<Relation[]> {
    return this._select<Relation>(`
      SELECT * FROM relations FINAL
      WHERE (source_id = '${esc(sourceId)}' AND target_id = '${esc(targetId)}')
         OR (source_id = '${esc(targetId)}' AND target_id = '${esc(sourceId)}')
    `);
  }

  // ── Decay ─────────────────────────────────────

  async updateDecay(id: string, strength: number, accessCount: number, lastAccessed: number): Promise<void> {
    await this.update(id, { strength, access_count: accessCount, last_accessed: lastAccessed });
  }

  async archive(id: string): Promise<void> {
    await this.update(id, { archived_at: Date.now() });
  }

  async getWeak(threshold: number): Promise<Observation[]> {
    // Uses the materialized view for fast decay job scans
    const rows = await this._select<Observation>(`
      SELECT o.* FROM observations FINAL o
      INNER JOIN weak_observations w ON o.id = w.id
      WHERE o.strength < ${threshold}
        AND o.deleted_at = 0 AND o.archived_at = 0
      LIMIT 500
    `);
    return rows.map(r => this._rowToObs(r as unknown as Record<string, unknown>));
  }

  async reinforce(id: string): Promise<void> {
    const obs = await this.getById(id);
    if (!obs) return;
    await this.update(id, {
      access_count: obs.access_count + 1,
      last_accessed: Date.now(),
      strength: Math.min(1.0, obs.strength + 0.05),
    });
  }

  // ── Hygiene ───────────────────────────────────

  async findByHash(hash: string, project: string, since: number): Promise<Observation | null> {
    const rows = await this._select<Observation>(`
      SELECT * FROM observations FINAL
      WHERE content_hash = '${esc(hash)}'
        AND project = '${esc(project)}'
        AND created_at > ${since}
        AND deleted_at = 0
      LIMIT 1
    `);
    return rows[0] ? this._rowToObs(rows[0] as unknown as Record<string, unknown>) : null;
  }

  async findByTopicKey(topicKey: string, project: string, scope: string): Promise<Observation | null> {
    const rows = await this._select<Observation>(`
      SELECT * FROM observations FINAL
      WHERE topic_key = '${esc(topicKey)}'
        AND project   = '${esc(project)}'
        AND scope     = '${esc(scope)}'
        AND deleted_at = 0
      LIMIT 1
    `);
    return rows[0] ? this._rowToObs(rows[0] as unknown as Record<string, unknown>) : null;
  }

  // ── Stats ─────────────────────────────────────

  async stats(project?: string): Promise<StoreStats> {
    const where = project
      ? `WHERE project = '${esc(project)}' AND deleted_at = 0`
      : `WHERE deleted_at = 0`;

    const [totals, byType, byProject, archived, sessions, relations] = await Promise.all([
      this._select<{ total: string; avg_strength: string }>(`
        SELECT count() as total, avg(strength) as avg_strength
        FROM observations FINAL ${where}
      `),
      this._select<{ type: string; n: string }>(`
        SELECT type, count() as n FROM observations FINAL ${where}
        GROUP BY type
      `),
      this._select<{ project: string; n: string }>(`
        SELECT project, count() as n FROM observations FINAL ${where}
        GROUP BY project
      `),
      this._select<{ n: string }>(`
        SELECT count() as n FROM observations FINAL
        WHERE archived_at > 0 AND deleted_at = 0
      `),
      this._select<{ n: string }>("SELECT count() as n FROM sessions FINAL"),
      this._select<{ n: string }>("SELECT count() as n FROM relations FINAL"),
    ]);

    return {
      total_observations: parseInt(totals[0]?.total ?? "0"),
      by_type: Object.fromEntries(byType.map(r => [r.type, parseInt(r.n)])) as Record<ObsType, number>,
      by_project: Object.fromEntries(byProject.map(r => [r.project, parseInt(r.n)])),
      archived: parseInt(archived[0]?.n ?? "0"),
      deleted: 0,
      avg_strength: parseFloat(totals[0]?.avg_strength ?? "0"),
      total_sessions: parseInt(sessions[0]?.n ?? "0"),
      total_relations: parseInt(relations[0]?.n ?? "0"),
    };
  }

  // ── Preference patterns ───────────────────────

  async logSearch(query: string, project: string, resultTypes: ObsType[]): Promise<void> {
    await this._insert("search_log", [{
      id: crypto.randomUUID(),
      query,
      project,
      result_types: JSON.stringify(resultTypes),
      result_count: resultTypes.length,
      created_at: Date.now(),
    }]);
  }

  async getPreferences(project: string, since: number): Promise<PreferencePattern[]> {
    const rows = await this._select<{ result_types: string; access_count: string }>(`
      SELECT result_types, count() as access_count
      FROM search_log
      WHERE project = '${esc(project)}' AND created_at > ${since}
      GROUP BY result_types
      ORDER BY access_count DESC
      LIMIT 20
    `);

    return rows.map(row => {
      const types = JSON.parse(row.result_types) as ObsType[];
      return {
        obs_type: types[0] ?? "discovery",
        topic_family: types.join(","),
        access_count: parseInt(row.access_count),
      };
    });
  }

  // ─────────────────────────────────────────────
  // IVectorStore — semantic search
  // Same instance, different tables
  // ─────────────────────────────────────────────

  async insert(id: string, embeddings: EmbeddingMap): Promise<void> {
    await Promise.all((["root", "wing", "room", "drawer"] as Level[]).map(level =>
      this._insert(VECTOR_TABLE[level], [{
        obs_id: id,
        vector: embeddings[level],
      }])
    ));
  }

  async query(embedding: number[], level: Level, opts: VectorQueryOpts): Promise<VectorMatch[]> {
    const table = VECTOR_TABLE[level];
    const vecLiteral = `[${embedding.join(",")}]`;

    // ClickHouse cosineDistance — lower = more similar
    const sql = `
      SELECT obs_id,
             1 - cosineDistance(vector, ${vecLiteral}::Array(Float32)) AS score
      FROM ${table}
      WHERE score >= ${opts.threshold ?? 0}
      ORDER BY score DESC
      LIMIT ${opts.topK}
    `;

    const rows = await this._select<{ obs_id: string; score: string }>(sql);

    return rows.map(r => ({
      id: r.obs_id,
      score: parseFloat(r.score),
    }));
  }

  async embedderVersion(): Promise<string> {
    return "clickhouse/v1";
  }

  // ─────────────────────────────────────────────
  // ClickHouse HTTP API helpers
  // ─────────────────────────────────────────────

  private async _query(sql: string): Promise<void> {
    const resp = await fetch(this._url(), {
      method: "POST",
      headers: this._headers(),
      body: sql,
    });
    if (!resp.ok) {
      const body = await resp.text();
      throw new Error(`ClickHouse query failed: ${resp.status} — ${body.slice(0, 300)}`);
    }
  }

  private async _mutate(sql: string): Promise<void> {
    await this._query(sql);
  }

  private async _select<T>(sql: string): Promise<T[]> {
    const withFormat = sql.includes("FORMAT") ? sql : `${sql} FORMAT JSONEachRow`;
    const resp = await fetch(this._url(), {
      method: "POST",
      headers: this._headers(),
      body: withFormat,
    });
    if (!resp.ok) {
      const body = await resp.text();
      throw new Error(`ClickHouse select failed: ${resp.status} — ${body.slice(0, 300)}`);
    }
    const text = await resp.text();
    if (!text.trim()) return [];
    return text.trim().split("\n").map(line => JSON.parse(line) as T);
  }

  private async _insert(table: string, rows: Record<string, unknown>[]): Promise<void> {
    if (rows.length === 0) return;
    const ndjson = rows.map(r => JSON.stringify(r)).join("\n");
    const resp = await fetch(
      `${this._url()}&query=INSERT+INTO+${table}+FORMAT+JSONEachRow`,
      {
        method: "POST",
        headers: { ...this._headers(), "Content-Type": "application/json" },
        body: ndjson,
      }
    );
    if (!resp.ok) {
      const body = await resp.text();
      throw new Error(`ClickHouse insert into ${table} failed: ${resp.status} — ${body.slice(0, 300)}`);
    }
  }

  private _url(): string {
    return `${this.baseUrl}/?database=${encodeURIComponent(this.database)}`;
  }

  private _headers(): Record<string, string> {
    const headers: Record<string, string> = { "Content-Type": "text/plain" };
    if (this.user) headers["X-ClickHouse-User"] = this.user;
    if (this.password) headers["X-ClickHouse-Key"] = this.password;
    return headers;
  }

  // ─────────────────────────────────────────────
  // Row mapping helpers
  // ─────────────────────────────────────────────

  private _obsToRow(obs: Observation): Record<string, unknown> {
    return {
      id: obs.id,
      title: obs.title,
      type: obs.type,
      content: obs.content,
      verbatim: obs.verbatim ?? "",
      topic_key: obs.topic_key ?? "",
      scope: obs.scope,
      project: obs.project,
      room: obs.room ?? "",
      session_id: obs.session_id,
      agent: obs.agent ?? "",
      prompt_context: obs.prompt_context ?? "",
      privacy: obs.privacy,
      content_hash: obs.content_hash,
      strength: obs.strength,
      access_count: obs.access_count,
      last_accessed: obs.last_accessed,
      archived_at: obs.archived_at ?? 0,
      duplicate_count: obs.duplicate_count,
      revision_count: obs.revision_count,
      last_seen_at: obs.last_seen_at ?? 0,
      deleted_at: obs.deleted_at ?? 0,
      created_at: obs.created_at,
      updated_at: obs.updated_at,
    };
  }

  private _rowToObs(row: Record<string, unknown>): Observation {
    return {
      ...(row as any),
      verbatim: row.verbatim === "" ? null : row.verbatim as string,
      topic_key: row.topic_key === "" ? null : row.topic_key as string,
      room: row.room === "" ? null : row.room as string,
      agent: row.agent === "" ? null : row.agent as string,
      prompt_context: row.prompt_context === "" ? null : row.prompt_context as string,
      archived_at: row.archived_at === 0 ? null : row.archived_at as number,
      last_seen_at: row.last_seen_at === 0 ? null : row.last_seen_at as number,
      deleted_at: row.deleted_at === 0 ? null : row.deleted_at as number,
    } as Observation;
  }

  // ── Beliefs (v0.3) ────────────────────────────────────────

  async saveBelief(belief: Belief): Promise<void> {
    await this._mutate(`
      INSERT INTO beliefs (id, project, statement, confidence, evidence_ids, contradicted_by, pinned, created_at, updated_at, deleted_at)
      VALUES ('${esc(belief.id)}', '${esc(belief.project)}', '${esc(belief.statement)}', ${belief.confidence},
        '${esc(JSON.stringify(belief.evidence_ids))}', '${esc(JSON.stringify(belief.contradicted_by))}',
        ${belief.pinned ? 1 : 0}, ${belief.created_at}, ${belief.updated_at}, ${belief.deleted_at ?? 0})
    `);
  }

  async updateBelief(id: string, patch: Partial<Belief>): Promise<void> {
    const sets = Object.entries(patch)
      .filter(([k]) => k !== "id")
      .map(([k, v]) => {
        const val = Array.isArray(v) ? JSON.stringify(v) : v;
        return k + " = '" + esc(String(val)) + "'";
      }).join(", ");
    if (!sets) return;
    await this._mutate(`UPDATE beliefs SET ${sets} WHERE id = '${esc(id)}'`);
  }

  async getBelief(id: string): Promise<Belief | null> {
    const r = await this._select<any>(`SELECT * FROM beliefs WHERE id = '${esc(id)}' LIMIT 1`);
    if (!r[0]) return null;
    return this._coerceBelief(r[0]);
  }

  async listBeliefs(project: string, minConfidence = 0): Promise<Belief[]> {
    const rows = await this._select<any>(`
      SELECT * FROM beliefs
      WHERE project = '${esc(project)}' AND confidence >= ${minConfidence} AND deleted_at = 0
      ORDER BY confidence DESC
    `);
    return rows.map(row => this._coerceBelief(row));
  }

  async deleteBelief(id: string): Promise<void> {
    await this._mutate(`UPDATE beliefs SET deleted_at = ${Date.now()} WHERE id = '${esc(id)}'`);
  }

  // ── v0.3 consolidation support ────────────────────────────

  async getObsByRoom(room: string, project: string, limit = 50): Promise<Observation[]> {
    const rows = await this._select<any>(`
      SELECT * FROM observations FINAL
      WHERE room = '${esc(room)}' AND project = '${esc(project)}' AND deleted_at = 0 AND archived_at = 0
      ORDER BY created_at DESC LIMIT ${limit}
    `);
    return rows.map(row => this._rowToObs(row));
  }

  async markSuperseded(obsId: string, beliefId: string): Promise<void> {
    await this._mutate(`UPDATE observations SET superseded_by = '${esc(beliefId)}' WHERE id = '${esc(obsId)}'`);
  }

  async getByTimeRange(project: string, from: number, to: number): Promise<Observation[]> {
    const rows = await this._select<any>(`
      SELECT * FROM observations FINAL
      WHERE project = '${esc(project)}' AND created_at >= ${from} AND created_at <= ${to} AND deleted_at = 0
      ORDER BY created_at ASC
    `);
    return rows.map(row => this._rowToObs(row));
  }

  private _coerceBelief(row: any): Belief {
    return {
      ...row,
      evidence_ids: JSON.parse(row.evidence_ids ?? "[]"),
      contradicted_by: JSON.parse(row.contradicted_by ?? "[]"),
      pinned: row.pinned !== 0,
      deleted_at: row.deleted_at === 0 ? null : row.deleted_at,
    };
  }
}

// ─────────────────────────────────────────────
// SQL injection prevention — escapes single quotes
// ─────────────────────────────────────────────

function esc(value: string): string {
  return value.replace(/'/g, "\\'");
}

