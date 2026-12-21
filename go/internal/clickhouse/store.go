// Package clickhouse — ClickHouse adapter for the core Store and Vectors
// ports (Go counterpart of src/adapters/self-hosted/ClickHouseStore.ts).
//
// One system replaces Postgres + Qdrant: observations, sessions, relations,
// beliefs and the four palace-level vector tables. Uses the ClickHouse HTTP
// API with bound parameters ({name:Type} + param_* query args) instead of the
// string interpolation the TS adapter uses.
//
// Schema: migrations/other-engines/clickhouse.sql. Open()
// runs EnsureSchema to add the columns/tables the core needs but the base CH
// schema predates (superseded_by, cognitive columns, beliefs, last_activity).
package clickhouse

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"ginapse-go/internal/core"
)

type Config struct {
	URL        string // http://localhost:8123 (HTTP transport only)
	Database   string // ginapse
	User       string // ginapse
	Password   string
	VectorDims int           // must match the vector index dims (schema: 768)
	Timeout    time.Duration // default 15s (HTTP transport only)
}

type Store struct {
	q        Querier
	database string
	dims     int
	ann      bool // índice HNSW vector_similarity activo en vectors_*
}

// Open connects over the ClickHouse HTTP API, verifies connectivity and
// prepares the compatibility schema.
func Open(cfg Config) (*Store, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	if base == "" {
		base = "http://localhost:8123"
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("clickhouse: invalid URL %q", cfg.URL)
	}
	if cfg.User == "" {
		cfg.User = "default"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	hq := &httpQuerier{
		baseURL:  base,
		user:     cfg.User,
		password: cfg.Password,
		client:   &http.Client{Timeout: cfg.Timeout},
	}
	return NewWithQuerier(cfg, hq)
}

func (s *Store) Close() error {
	if s.q == nil {
		return nil
	}
	if c, ok := s.q.(interface{ Close() error }); ok {
		return c.Close()
	}
	return nil
}

// EnsureSchema provisions everything the adapter needs, idempotently:
// the base tables from migrations/other-engines/clickhouse.sql, the
// compatibility columns the core patches rely on, and the beliefs table.
//
// It exists because the shipped CH migration has two problems on modern
// ClickHouse: the docker initdb step runs it against `default` (not the
// configured database), and its weak_observations MATERIALIZED VIEW uses
// FINAL, which ClickHouse 24 rejects ("MATERIALIZED VIEW cannot have
// PREWHERE, SAMPLE or FINAL"). The Go adapter creates a plain VIEW instead.
func (s *Store) EnsureSchema() error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS observations
		(
			id              String,
			title           String CODEC(ZSTD(3)),
			type            LowCardinality(String),
			content         String CODEC(ZSTD(3)),
			verbatim        String DEFAULT '' CODEC(ZSTD(3)),
			topic_key       String DEFAULT '',
			scope           LowCardinality(String) DEFAULT 'project',
			project         LowCardinality(String),
			room            LowCardinality(String) DEFAULT '', -- LC solo en installs nuevos: en CH 26.2 no se puede MODIFY una columna con índice (idx_obs_room)
			session_id      String,
			agent           LowCardinality(String) DEFAULT '',
			prompt_context  String DEFAULT '' CODEC(ZSTD(3)),
			privacy         LowCardinality(String) DEFAULT 'public',
			content_hash    String,
			strength        Float32 DEFAULT 1.0,
			access_count    UInt32 DEFAULT 0,
			last_accessed   Int64 DEFAULT 0,
			archived_at     Int64 DEFAULT 0,
			duplicate_count UInt32 DEFAULT 0,
			revision_count  UInt32 DEFAULT 0,
			last_seen_at    Int64 DEFAULT 0,
			deleted_at      Int64 DEFAULT 0,
			created_at      Int64,
			updated_at      Int64,
			saliency        Float32 DEFAULT 0.5,
			pinned          UInt8 DEFAULT 0,
			relation_degree UInt32 DEFAULT 0,
			contradiction_count UInt32 DEFAULT 0,
			project_centrality Float32 DEFAULT 0,
			evidence_count  UInt32 DEFAULT 1,
			merged_from     String DEFAULT '',
			superseded_by   String DEFAULT '',
			parent_id       String DEFAULT '',
			CONSTRAINT chk_type    CHECK type IN ('bugfix','architecture','decision','pattern','config','discovery','learning','rationale'),
			CONSTRAINT chk_scope   CHECK scope IN ('project','personal'),
			CONSTRAINT chk_privacy CHECK privacy IN ('public','local','session','redacted'),
			INDEX idx_title_text   lower(title)   TYPE text(tokenizer = 'splitByNonAlpha') GRANULARITY 1,
			INDEX idx_content_text lower(content) TYPE text(tokenizer = 'splitByNonAlpha') GRANULARITY 1,
			INDEX idx_topic_text   lower(topic_key) TYPE text(tokenizer = 'splitByNonAlpha') GRANULARITY 1,
			INDEX idx_created  created_at TYPE minmax GRANULARITY 1,
			INDEX idx_obs_id   id TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_session session_id TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_hash content_hash TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_topic topic_key TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_room room TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_parent parent_id TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_agent agent TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_privacy privacy TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_superseded superseded_by TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_strength strength TYPE minmax GRANULARITY 1
		)
		ENGINE = ReplacingMergeTree(updated_at)
		PRIMARY KEY (project, id)
		ORDER BY (project, id)
		SETTINGS index_granularity = 1024`,
		`CREATE TABLE IF NOT EXISTS sessions
		(
			id           String,
			project      LowCardinality(String),
			agent        LowCardinality(String) DEFAULT '',
			summary      String DEFAULT '',
			goal         String DEFAULT '',
			discoveries  String DEFAULT '',
			accomplished String DEFAULT '',
			next_steps   String DEFAULT '',
			files        String DEFAULT '',
			started_at   Int64,
			ended_at     Int64 DEFAULT 0,
			last_activity Int64 DEFAULT 0,
			beliefs_formed String DEFAULT '[]',
			episode_id   String DEFAULT '',
			updated_at   Int64 DEFAULT 0,
			INDEX idx_sess_started started_at TYPE minmax GRANULARITY 1
		)
		ENGINE = ReplacingMergeTree(updated_at)
		ORDER BY (project, id)`,
		`CREATE TABLE IF NOT EXISTS relations
		(
			source_id   String,
			target_id   String,
			type        LowCardinality(String),
			strength    Float32 DEFAULT 1.0,
			evidence    String DEFAULT '',
			created_at  Int64,
			updated_at  Int64 DEFAULT 0,
			provenance  LowCardinality(String) DEFAULT 'EXTRACTED',
			confidence  Float32 DEFAULT 1.0,
			extractor   String DEFAULT '',
			CONSTRAINT chk_rel_type CHECK type IN ('supersedes','contradicts','extends','related','caused_by','rationale_for'),
			CONSTRAINT chk_provenance CHECK provenance IN ('USER','EXTRACTED','INFERRED','AMBIGUOUS'),
			INDEX idx_target target_id TYPE bloom_filter(0.01) GRANULARITY 1
		)
		ENGINE = ReplacingMergeTree(updated_at)
		ORDER BY (source_id, target_id, type)`,
		`CREATE TABLE IF NOT EXISTS search_log
		(
			id           String,
			query        String,
			project      LowCardinality(String),
			result_types Array(String) DEFAULT [],
			result_count UInt32,
			created_at   Int64
		)
		ENGINE = MergeTree()
		PARTITION BY toYYYYMM(toDateTime(created_at / 1000))
		ORDER BY (project, created_at)
		TTL toStartOfMonth(toDateTime(created_at / 1000)) + INTERVAL 3 MONTH
		SETTINGS index_granularity = 8192, ttl_only_drop_parts = 1`,
		`CREATE TABLE IF NOT EXISTS sync_manifest
		(
			node_id      String,
			last_sync_at Int64 DEFAULT 0,
			obs_count    UInt32 DEFAULT 0,
			checksum     String DEFAULT ''
		)
		ENGINE = ReplacingMergeTree(last_sync_at)
		ORDER BY node_id`,
		`CREATE TABLE IF NOT EXISTS eval_datasets
		(
			id           String,
			questions    String,
			generated_at Int64,
			obs_count    UInt32,
			embedder     String
		)
		ENGINE = MergeTree()
		ORDER BY (generated_at, id)`,
		`CREATE TABLE IF NOT EXISTS eval_results
		(
			id         String,
			dataset_id String,
			strategy   String,
			results    String,
			created_at Int64
		)
		ENGINE = MergeTree()
		ORDER BY (dataset_id, created_at, id)`,
		// Same predicate as archivable_observations in PG/SQLite (v0.3).
		// CREATE OR REPLACE is atomic (no window where the decay job fails
		// because the view is missing) and, on CH >= 26, also replaces an old
		// MATERIALIZED VIEW of the same name.
		`CREATE OR REPLACE VIEW weak_observations AS
		SELECT id, project, type, strength, saliency, pinned, access_count, last_accessed, archived_at
		FROM observations FINAL
		WHERE deleted_at = 0 AND archived_at = 0 AND pinned = 0
		  AND superseded_by = '' AND strength < 0.5 AND saliency < 0.3`,
	}
	for _, level := range []string{"root", "wing", "room", "drawer"} {
		statements = append(statements, vectorTableDDL(level))
	}
	statements = append(statements,
		"ALTER TABLE observations ADD COLUMN IF NOT EXISTS saliency Float32 DEFAULT 0.5",
		"ALTER TABLE observations ADD COLUMN IF NOT EXISTS pinned UInt8 DEFAULT 0",
		"ALTER TABLE observations ADD COLUMN IF NOT EXISTS relation_degree UInt32 DEFAULT 0",
		"ALTER TABLE observations ADD COLUMN IF NOT EXISTS contradiction_count UInt32 DEFAULT 0",
		"ALTER TABLE observations ADD COLUMN IF NOT EXISTS project_centrality Float32 DEFAULT 0",
		"ALTER TABLE observations ADD COLUMN IF NOT EXISTS evidence_count UInt32 DEFAULT 1",
		"ALTER TABLE observations ADD COLUMN IF NOT EXISTS merged_from String DEFAULT ''",
		"ALTER TABLE observations ADD COLUMN IF NOT EXISTS superseded_by String DEFAULT ''",
		"ALTER TABLE observations ADD COLUMN IF NOT EXISTS parent_id String DEFAULT ''",
		// schema-pk-prioritize-filters: created_at al ORDER BY (ver CREATE arriba)
		// NOTA (schema-pk-prioritize-filters): el ORDER BY ideal sería
		// (project, created_at, id), pero en CH 26.2 PRIMARY KEY es inmutable
		// y debe ser prefix del ORDER BY → no se puede migrar en vivo.
		// created_at queda cubierto por el skip index minmax idx_created.
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_strength strength TYPE minmax GRANULARITY 1",
		// Fase 12/25 — índices para parent-child, filtros agent/privacy y superseded
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_parent parent_id TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_agent agent TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_privacy privacy TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_superseded superseded_by TYPE bloom_filter(0.01) GRANULARITY 1",
		// Índices de texto invertidos (CH >= 26.2). ADD INDEX IF NOT EXISTS no
		// materializa datos previos; para ello, por índice:
		//   ALTER TABLE observations MATERIALIZE INDEX idx_title_text; (idem content/topic)
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_title_text lower(title) TYPE text(tokenizer = 'splitByNonAlpha') GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_content_text lower(content) TYPE text(tokenizer = 'splitByNonAlpha') GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_topic_text lower(topic_key) TYPE text(tokenizer = 'splitByNonAlpha') GRANULARITY 1",
		"ALTER TABLE sessions ADD COLUMN IF NOT EXISTS last_activity Int64 DEFAULT 0",
		"ALTER TABLE sessions ADD COLUMN IF NOT EXISTS beliefs_formed String DEFAULT '[]'",
		"ALTER TABLE sessions ADD COLUMN IF NOT EXISTS episode_id String DEFAULT ''",
		"ALTER TABLE sessions ADD COLUMN IF NOT EXISTS updated_at Int64 DEFAULT 0",
		"ALTER TABLE relations ADD COLUMN IF NOT EXISTS updated_at Int64 DEFAULT 0",
		"ALTER TABLE relations DROP INDEX IF EXISTS idx_source", // prefix of ORDER BY
		// CHECK repair: DROP+ADD (not ADD IF NOT EXISTS) so an old constraint
		// missing 'rationale'/'rationale_for' is actually replaced (verified on
		// chDB 26.11; ADD IF NOT EXISTS alone leaves the stale CHECK in place).
		"ALTER TABLE observations DROP CONSTRAINT IF EXISTS chk_type",
		"ALTER TABLE observations ADD CONSTRAINT chk_type CHECK type IN ('bugfix','architecture','decision','pattern','config','discovery','learning','rationale','episode')",
		"ALTER TABLE observations DROP CONSTRAINT IF EXISTS chk_scope",
		"ALTER TABLE observations ADD CONSTRAINT chk_scope CHECK scope IN ('project','personal')",
		"ALTER TABLE observations DROP CONSTRAINT IF EXISTS chk_privacy",
		"ALTER TABLE observations ADD CONSTRAINT chk_privacy CHECK privacy IN ('public','local','session','redacted')",
		"ALTER TABLE relations DROP CONSTRAINT IF EXISTS chk_rel_type",
		"ALTER TABLE relations ADD CONSTRAINT chk_rel_type CHECK type IN ('supersedes','contradicts','extends','related','caused_by','rationale_for')",
		"ALTER TABLE relations DROP CONSTRAINT IF EXISTS chk_provenance",
		"ALTER TABLE relations ADD CONSTRAINT chk_provenance CHECK provenance IN ('USER','EXTRACTED','INFERRED','AMBIGUOUS')",
		// Lookup columns absent from ORDER BY (project, id): without these,
		// GetByID / FindByHash / FindByTopicKey / Timeline / GetObsByRoom are
		// full scans on top of a FINAL dedup merge. idx_obs_id serves id-only
		// lookups (relations stores only ids); id sits after project in the key.
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_created created_at TYPE minmax GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_id id TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_session session_id TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_hash content_hash TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_topic topic_key TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_room room TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE sessions ADD INDEX IF NOT EXISTS idx_sess_started started_at TYPE minmax GRANULARITY 1",
		`CREATE TABLE IF NOT EXISTS beliefs
		(
			id              String,
			project         LowCardinality(String),
			statement       String,
			confidence      Float32 DEFAULT 0.5,
			evidence_ids    String DEFAULT '[]',
			contradicted_by String DEFAULT '[]',
			pinned          UInt8 DEFAULT 0,
			created_at      Int64,
			updated_at      Int64,
			deleted_at      Int64 DEFAULT 0
		)
		ENGINE = ReplacingMergeTree(updated_at)
		ORDER BY (project, id)`,
		`CREATE TABLE IF NOT EXISTS working_memory_log
		(
			id           String,
			session_id   String,
			project      LowCardinality(String),
			flushed_at   Int64,
			staged_count UInt32 DEFAULT 0,
			context_json String DEFAULT ''
		)
		ENGINE = MergeTree()
		ORDER BY (project, session_id, flushed_at)`,
		`CREATE TABLE IF NOT EXISTS fts_docs (
			project LowCardinality(String),
			doc_id String,
			doc_len UInt32
		)
		ENGINE = ReplacingMergeTree
		ORDER BY (project, doc_id)`,
		`CREATE TABLE IF NOT EXISTS fts_postings (
			project LowCardinality(String),
			term String,
			doc_id String,
			tf UInt32
		)
		ENGINE = ReplacingMergeTree
		ORDER BY (project, term, doc_id)`,
	)
	for _, statement := range statements {
		if err := s.exec(statement, nil); err != nil {
			return fmt.Errorf("clickhouse schema: %w", err)
		}
	}
	// Tipo de columna vector (siempre, también con NO_ANN): en dev una
	// tabla vieja con otro tipo se dropea y se recrea. Después, índice ANN
	// HNSW nativo (CH >= 26.2) cuando las dims son fijas. Un fallo aquí no
	// rompe el startup: el query vectorial cae a scan exacto (s.ann=false).
	if s.dims > 0 {
		if err := s.ensureVectorColumnType(); err != nil {
			return err
		}
	}
	if err := s.ensureANNIndexes(); err != nil {
		s.ann = false
	}
	if err := s.backfillFTSStats(); err != nil {
		return err
	}
	return nil
}

// backfillFTSStats populates fts_docs/fts_postings for observations that were
// saved before the FTS stats hooks existed. Idempotent and cheap: it groups
// observations by project and skips a project when its stats tables already
// cover it.
func (s *Store) backfillFTSStats() error {
	rows, err := s.selectMaps("SELECT project, count() AS n FROM observations FINAL WHERE deleted_at = 0 GROUP BY project", nil)
	if err != nil {
		return fmt.Errorf("clickhouse schema: fts backfill scan: %w", err)
	}
	for _, row := range rows {
		project := toString(row["project"])
		n := toInt64(row["n"])
		if project == "" || n == 0 {
			continue
		}
		statRows, err := s.selectMaps(
			"SELECT count() AS n FROM (SELECT doc_id FROM fts_docs FINAL WHERE project = {project:String} GROUP BY doc_id)",
			map[string]string{"project": project})
		if err != nil {
			return fmt.Errorf("clickhouse schema: fts backfill check %s: %w", project, err)
		}
		if len(statRows) > 0 && toInt64(statRows[0]["n"]) >= n {
			continue
		}
		obs, err := s.selectMaps(
			"SELECT id, title, content FROM observations FINAL WHERE project = {project:String} AND deleted_at = 0",
			map[string]string{"project": project})
		if err != nil {
			return fmt.Errorf("clickhouse schema: fts backfill scan %s: %w", project, err)
		}
		for _, o := range obs {
			if err := s.upsertFTSDocument(project, toString(o["id"]), toString(o["title"]), toString(o["content"])); err != nil {
				return fmt.Errorf("clickhouse schema: fts backfill %s: %w", project, err)
			}
		}
	}
	return nil
}

func errInvalidDatabase(name string) error {
	return fmt.Errorf("clickhouse: invalid database name %q", name)
}

// validIdentifier — database names are interpolated into DDL; allow only
// unquoted ClickHouse identifier characters.
func validIdentifier(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		b := value[i]
		if !((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_') {
			return false
		}
	}
	return true
}

// ── transport wrappers ───────────────────────────────────────────
// The Store methods below keep their historical signatures; the actual
// transport lives in the Querier (HTTP in http.go, chDB in internal/chdb).

func (s *Store) exec(query string, params map[string]string) error {
	return s.q.Exec(context.Background(), s.database, query, params)
}

// execIn — run a statement against another database (used to create the
// target database itself).
func (s *Store) execIn(database, query string) error {
	return s.q.Exec(context.Background(), database, query, nil)
}

func (s *Store) execData(query, data string) error {
	return s.q.ExecData(context.Background(), s.database, query, data)
}

func (s *Store) selectMaps(query string, params map[string]string) ([]map[string]any, error) {
	return s.q.SelectMaps(context.Background(), s.database, query, params)
}

func (s *Store) scalarIntIn(database, query string, params ...map[string]string) (int64, error) {
	var p map[string]string
	if len(params) > 0 {
		p = params[0]
	}
	return s.q.ScalarInt(context.Background(), database, query, p)
}

func (s *Store) insertRows(table string, columns []string, rows []map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		encoded, err := encodeOrdered(row, columns)
		if err != nil {
			return err
		}
		lines = append(lines, encoded)
	}
	query := fmt.Sprintf("INSERT INTO %s (%s) FORMAT JSONEachRow", table, strings.Join(columns, ", "))
	return s.execData(query, strings.Join(lines, "\n"))
}

// encodeOrdered emits a JSON object whose key order matches columns exactly, so
// the insert is unambiguous whether ClickHouse maps JSONEachRow by position or
// by name.
func encodeOrdered(row map[string]any, columns []string) (string, error) {
	var b strings.Builder
	b.WriteByte('{')
	written := 0
	for _, column := range columns {
		value, ok := row[column]
		if !ok {
			continue
		}
		if written > 0 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(column)
		b.Write(key)
		b.WriteByte(':')
		encoded, err := json.Marshal(value)
		if err != nil {
			return "", fmt.Errorf("clickhouse: encode %s: %w", column, err)
		}
		b.Write(encoded)
		written++
	}
	b.WriteByte('}')
	return b.String(), nil
}

// ── value helpers ────────────────────────────────────────────────

func toInt64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	case int64:
		return x
	case int:
		return int64(x)
	case bool:
		if x {
			return 1
		}
	}
	return 0
}

func toFloat64(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	case int64:
		return float64(x)
	}
	return 0
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", x)
	}
}

func strPtrOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func int64PtrOrNil(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

func floatBits(value float64) (uint32, error) {
	if value != value || value > 3.4028235e38 || value < -3.4028235e38 {
		return 0, fmt.Errorf("clickhouse: non-finite or out-of-range vector value")
	}
	return math.Float32bits(float32(value)), nil
}

// vectorLiteral — el vector viaja como binario (hex de float32 LE) y se
// reinterpreta en CH: reinterpret(unhex(...), 'Array(Float32)'). Evita
// parsear ~5KB de texto por query con vectores de 768 dims.
func (s *Store) vectorLiteral(embedding []float64) (string, string, error) {
	buf := make([]byte, 4*len(embedding))
	for i, value := range embedding {
		bits, err := floatBits(value)
		if err != nil {
			return "", "", err
		}
		binary.LittleEndian.PutUint32(buf[4*i:], bits)
	}
	hex := hex.EncodeToString(buf)
	return "reinterpret(unhex({vec:String}), 'Array(Float32)')", hex, nil
}

// vectorTableDDL — tabla de vectores por nivel. En dev las tablas viejas con
// otro tipo de columna se dropean, ver ensureANNIndexes).
func vectorTableDDL(level string) string {
	return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS vectors_%s
		(
			obs_id String,
			project LowCardinality(String) DEFAULT '',
			content_hash String DEFAULT '',
			model String DEFAULT '',
			vector Array(Float32),
			updated_at Int64 DEFAULT 0,
			INDEX idx_project project TYPE bloom_filter(0.01) GRANULARITY 1
		)
		ENGINE = ReplacingMergeTree(updated_at)
		ORDER BY obs_id
		SETTINGS index_granularity = 512`, level)
}

func (s *Store) createVectorTable(level string) error {
	return s.exec(vectorTableDDL(level), nil)
}

// ensureVectorColumnType — en dev, si la columna vector de alguna tabla
// vectors_<level> no es Array(Float32) (install viejo con otro tipo), dropea
// y recrea la tabla (datos disposable en dev). Siempre corre cuando hay dims
// fijas, también con CLICKHOUSE_NO_ANN=1.
func (s *Store) ensureVectorColumnType() error {
	for _, level := range []string{"root", "wing", "room", "drawer"} {
		table := vectorTables[level]
		colRows, err := s.selectMaps(
			"SELECT type AS data_type FROM system.columns WHERE database = {db:String} AND table = {t:String} AND name = 'vector'",
			map[string]string{"db": s.database, "t": table})
		if err != nil {
			return err
		}
		if len(colRows) > 0 && toString(colRows[0]["data_type"]) != "Array(Float32)" {
			if err := s.exec("DROP TABLE "+table, nil); err != nil {
				return err
			}
			if err := s.createVectorTable(level); err != nil {
				return err
			}
		}
	}
	return nil
}

// ensureANNIndexes — crea el índice vector_similarity('hnsw') en cada tabla
// vectors_<level> si s.dims > 0. Si el índice existe con otras dims (cambió
// el embedder), se dropea y se recrea. Activa s.ann.
func (s *Store) ensureANNIndexes() error {
	if s.dims <= 0 || os.Getenv("CLICKHOUSE_NO_ANN") == "1" {
		return nil
	}
	want := fmt.Sprintf("vector_similarity('hnsw', 'cosineDistance', %d)", s.dims)
	for _, level := range []string{"root", "wing", "room", "drawer"} {
		table := vectorTables[level]
		// system.indexes no existe en CH 26.2: los índices secundarios viven
		// en el create_table_query de system.tables.
		rows, err := s.selectMaps(
			"SELECT create_table_query AS def FROM system.tables WHERE database = {db:String} AND name = {t:String}",
			map[string]string{"db": s.database, "t": table})
		if err != nil {
			return err
		}
		def := ""
		if len(rows) > 0 {
			def = toString(rows[0]["def"])
		}
		has := strings.Contains(def, "ann_idx")
		if has && strings.Contains(def, fmt.Sprintf("%d", s.dims)) {
			continue // dims correctas, índice ya existe
		}
		if has {
			if err := s.exec("ALTER TABLE "+table+" DROP INDEX ann_idx", nil); err != nil {
				return err
			}
		}
		if err := s.exec(fmt.Sprintf("ALTER TABLE %s ADD INDEX ann_idx vector TYPE %s", table, want), nil); err != nil {
			return err
		}
	}
	s.ann = true
	return nil
}

var vectorTables = map[string]string{
	"root": "vectors_root", "wing": "vectors_wing",
	"room": "vectors_room", "drawer": "vectors_drawer",
}

func (s *Store) tableFor(level string) (string, bool) {
	table, ok := vectorTables[level]
	return table, ok
}

var _ core.Store = (*Store)(nil)

// Vectors is a separate wrapper (see vectors.go): core.Store and core.Vectors
// both declare Delete with different signatures.
