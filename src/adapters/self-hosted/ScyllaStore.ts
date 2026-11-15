import type { ObsType } from "../../core/types";

// ─────────────────────────────────────────────
// ScyllaStore — write-path adapter
//
// Handles ONLY the high-frequency write operations:
//   - reinforce()      → decay_counters + decay_state
//   - updateDecay()    → decay_state
//   - archive()        → decay_state
//   - logSearch()      → search_log (append-only, TTL 90d)
//   - getPreferences() → preference_counters
//   - session state    → session_state
//
// Reads (observations, FTS, vectors) stay in ClickHouse.
// This is composed with ClickHouseStore via HybridStore.
//
// Uses cassandra-driver (works with ScyllaDB).
// Install: npm install cassandra-driver
// ─────────────────────────────────────────────

export interface ScyllaConfig {
  contactPoints: string[];          // e.g. ["scylla1", "scylla2", "scylla3"]
  localDataCenter: string;          // e.g. "datacenter1"
  keyspace?: string;                // default: "ginapse"
  username?: string;
  password?: string;
}

export class ScyllaStore {
  private client: CassandraClient | null = null;
  private keyspace: string;

  constructor(private config: ScyllaConfig) {
    this.keyspace = config.keyspace ?? "ginapse";
  }

  async connect(): Promise<void> {
    const { Client } = await import("cassandra-driver");
    this.client = new Client({
      contactPoints: this.config.contactPoints,
      localDataCenter: this.config.localDataCenter,
      keyspace: this.keyspace,
      credentials: this.config.username
        ? { username: this.config.username, password: this.config.password ?? "" }
        : undefined,
      queryOptions: { consistency: 1 },  // LOCAL_ONE — fast writes
    });
    await this.client.connect();
  }

  async disconnect(): Promise<void> {
    await this.client?.shutdown();
  }

  // ── Decay: reinforce ──────────────────────────
  // Called on every mem_search hit — must be fast.
  // Two writes: counter increment + state update.
  // Both are fire-and-forget from the caller's perspective.

  async reinforce(obsId: string, currentStrength: number): Promise<void> {
    const now = Date.now();
    const newStrength = Math.min(1.0, currentStrength + 0.05);

    await Promise.all([
      // Atomic counter increment — no read-modify-write needed
      this._execute(
        `UPDATE decay_counters SET access_count = access_count + 1 WHERE obs_id = ?`,
        [obsId]
      ),
      // Update strength and last_accessed
      this._execute(
        `INSERT INTO decay_state (obs_id, strength, last_accessed, archived_at, updated_at)
         VALUES (?, ?, ?, 0, ?)`,
        [obsId, newStrength, now, now]
      ),
    ]);
  }

  // ── Decay: update ─────────────────────────────

  async updateDecay(
    obsId: string,
    strength: number,
    lastAccessed: number,
  ): Promise<void> {
    await this._execute(
      `INSERT INTO decay_state (obs_id, strength, last_accessed, archived_at, updated_at)
       VALUES (?, ?, ?, 0, ?)`,
      [obsId, strength, lastAccessed, Date.now()]
    );
  }

  // ── Decay: archive ────────────────────────────

  async archive(obsId: string): Promise<void> {
    await this._execute(
      `UPDATE decay_state SET archived_at = ?, updated_at = ? WHERE obs_id = ?`,
      [Date.now(), Date.now(), obsId]
    );
  }

  // ── Decay: read state ─────────────────────────
  // Used by HybridStore to merge Scylla decay state into CH observations.

  async getDecayState(obsId: string): Promise<DecayState | null> {
    const [stateRow, counterRow] = await Promise.all([
      this._selectOne<{
        strength: number;
        last_accessed: string;
        archived_at: string;
        updated_at: string;
      }>(
        `SELECT strength, last_accessed, archived_at, updated_at
         FROM decay_state WHERE obs_id = ?`,
        [obsId]
      ),
      this._selectOne<{ access_count: string }>(
        `SELECT access_count FROM decay_counters WHERE obs_id = ?`,
        [obsId]
      ),
    ]);

    if (!stateRow) return null;

    return {
      obs_id: obsId,
      strength: stateRow.strength,
      access_count: parseInt(counterRow?.access_count ?? "0"),
      last_accessed: parseInt(stateRow.last_accessed),
      archived_at: parseInt(stateRow.archived_at) || null,
    };
  }

  async getDecayStateBatch(obsIds: string[]): Promise<Map<string, DecayState>> {
    if (obsIds.length === 0) return new Map();

    const placeholders = obsIds.map(() => "?").join(", ");

    const [stateRows, counterRows] = await Promise.all([
      this._select<{ obs_id: string; strength: number; last_accessed: string; archived_at: string }>(
        `SELECT obs_id, strength, last_accessed, archived_at
         FROM decay_state WHERE obs_id IN (${placeholders})`,
        obsIds
      ),
      this._select<{ obs_id: string; access_count: string }>(
        `SELECT obs_id, access_count FROM decay_counters WHERE obs_id IN (${placeholders})`,
        obsIds
      ),
    ]);

    const counterMap = new Map(counterRows.map(r => [r.obs_id, parseInt(r.access_count)]));
    const result = new Map<string, DecayState>();

    for (const row of stateRows) {
      result.set(row.obs_id, {
        obs_id: row.obs_id,
        strength: row.strength,
        access_count: counterMap.get(row.obs_id) ?? 0,
        last_accessed: parseInt(row.last_accessed),
        archived_at: parseInt(row.archived_at) || null,
      });
    }

    return result;
  }

  // ── Search log ────────────────────────────────
  // Append-only, TTL 90 days. Partitioned by project.

  async logSearch(
    query: string,
    project: string,
    resultTypes: ObsType[],
  ): Promise<void> {
    const now = Date.now();

    await Promise.all([
      // Append to time-series log
      this._execute(
        `INSERT INTO search_log (project, created_at, id, query, result_types, result_count)
         VALUES (?, ?, uuid(), ?, ?, ?)`,
        [project, now, query, resultTypes, resultTypes.length]
      ),
      // Increment preference counters per type
      ...resultTypes.map(type =>
        this._execute(
          `UPDATE preference_counters
           SET access_count = access_count + 1
           WHERE project = ? AND obs_type = ? AND topic_family = ?`,
          [project, type, type]
        )
      ),
    ]);
  }

  // ── Preference patterns ───────────────────────
  // Reads from pre-aggregated counter table — O(1) per project.

  async getPreferences(
    project: string,
  ): Promise<Array<{ obs_type: ObsType; topic_family: string; access_count: number }>> {
    const rows = await this._select<{
      obs_type: string;
      topic_family: string;
      access_count: string;
    }>(
      `SELECT obs_type, topic_family, access_count
       FROM preference_counters
       WHERE project = ?`,
      [project]
    );

    return rows
      .map(r => ({
        obs_type: r.obs_type as ObsType,
        topic_family: r.topic_family,
        access_count: parseInt(r.access_count),
      }))
      .sort((a, b) => b.access_count - a.access_count)
      .slice(0, 20);
  }

  // ── Session state ─────────────────────────────

  async saveSessionState(
    sessionId: string,
    project: string,
    agent: string,
  ): Promise<void> {
    const now = Date.now();
    await this._execute(
      `INSERT INTO session_state (session_id, project, agent, started_at, ended_at, last_active)
       VALUES (?, ?, ?, ?, 0, ?)`,
      [sessionId, project, agent, now, now]
    );
  }

  async touchSession(sessionId: string): Promise<void> {
    await this._execute(
      `UPDATE session_state SET last_active = ? WHERE session_id = ?`,
      [Date.now(), sessionId]
    );
  }

  async endSession(sessionId: string): Promise<void> {
    await this._execute(
      `UPDATE session_state SET ended_at = ?, last_active = ? WHERE session_id = ?`,
      [Date.now(), Date.now(), sessionId]
    );
  }

  // ── Sync cursors ──────────────────────────────

  async getSyncCursor(nodeId: string): Promise<{ last_sync_at: number; checksum: string } | null> {
    return this._selectOne(
      `SELECT last_sync_at, checksum FROM sync_cursors WHERE node_id = ?`,
      [nodeId]
    );
  }

  async setSyncCursor(nodeId: string, lastSyncAt: number, checksum: string): Promise<void> {
    await this._execute(
      `INSERT INTO sync_cursors (node_id, last_sync_at, checksum) VALUES (?, ?, ?)`,
      [nodeId, lastSyncAt, checksum]
    );
  }

  // ── CQL helpers ───────────────────────────────

  private async _execute(query: string, params: unknown[]): Promise<void> {
    if (!this.client) throw new Error("ScyllaStore not connected — call connect() first");
    await this.client.execute(query, params, { prepare: true });
  }

  private async _select<T>(query: string, params: unknown[]): Promise<T[]> {
    if (!this.client) throw new Error("ScyllaStore not connected");
    const result = await this.client.execute(query, params, { prepare: true });
    return result.rows as T[];
  }

  private async _selectOne<T>(query: string, params: unknown[]): Promise<T | null> {
    const rows = await this._select<T>(query, params);
    return rows[0] ?? null;
  }
}

// ─────────────────────────────────────────────
// Types
// ─────────────────────────────────────────────

export interface DecayState {
  obs_id: string;
  strength: number;
  access_count: number;
  last_accessed: number;
  archived_at: number | null;
}

// Minimal Cassandra client type (filled by cassandra-driver at runtime)
interface CassandraClient {
  connect(): Promise<void>;
  shutdown(): Promise<void>;
  execute(query: string, params: unknown[], opts: { prepare: boolean }): Promise<{ rows: unknown[] }>;
}
