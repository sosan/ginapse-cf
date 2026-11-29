// Package clickhouse — ClickHouse adapter for the core Store and Vectors
// ports (Go counterpart of src/adapters/self-hosted/ClickHouseStore.ts).
//
// One system replaces Postgres + Qdrant: observations, sessions, relations,
// beliefs and the four palace-level vector tables. Uses the ClickHouse HTTP
// API with bound parameters ({name:Type} + param_* query args) instead of the
// string interpolation the TS adapter uses.
//
// Schema: migrations/other-engines/001_init_ch.sql (+006 keepalive). Open()
// runs EnsureSchema to add the columns/tables the core needs but the base CH
// schema predates (superseded_by, cognitive columns, beliefs, last_activity).
package clickhouse

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ginapse-go/internal/core"
)

type Config struct {
	URL        string // http://localhost:8123
	Database   string // ginapse
	User       string // ginapse
	Password   string
	VectorDims int           // must match the usearch index dims (schema: 768)
	Timeout    time.Duration // default 15s
}

type Store struct {
	baseURL  string
	database string
	user     string
	password string
	dims     int
	client   *http.Client
}

// Open verifies connectivity and prepares the compatibility schema.
func Open(cfg Config) (*Store, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	if base == "" {
		base = "http://localhost:8123"
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("clickhouse: invalid URL %q", cfg.URL)
	}
	if cfg.Database == "" {
		cfg.Database = "default"
	}
	if cfg.User == "" {
		cfg.User = "default"
	}
	if cfg.VectorDims <= 0 {
		cfg.VectorDims = 768
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	s := &Store{
		baseURL:  base,
		database: cfg.Database,
		user:     cfg.User,
		password: cfg.Password,
		dims:     cfg.VectorDims,
		client:   &http.Client{Timeout: cfg.Timeout},
	}
	if _, err := s.scalarIntIn("default", "SELECT 1"); err != nil {
		return nil, fmt.Errorf("connect to clickhouse: %w", err)
	}
	if s.database != "default" {
		if !validIdentifier(s.database) {
			return nil, fmt.Errorf("clickhouse: invalid database name %q", s.database)
		}
		if err := s.execIn("default", "CREATE DATABASE IF NOT EXISTS "+s.database); err != nil {
			return nil, fmt.Errorf("clickhouse: create database %q: %w", s.database, err)
		}
	}
	if err := s.EnsureSchema(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	s.client.CloseIdleConnections()
	return nil
}

// EnsureSchema provisions everything the adapter needs, idempotently:
// the base tables from migrations/other-engines/001_init_ch.sql, the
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
			room            String DEFAULT '',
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
			CONSTRAINT chk_type    CHECK type IN ('bugfix','architecture','decision','pattern','config','discovery','learning','rationale'),
			CONSTRAINT chk_scope   CHECK scope IN ('project','personal'),
			CONSTRAINT chk_privacy CHECK privacy IN ('public','local','session','redacted'),
			INDEX idx_title_fts   title   TYPE tokenbf_v1(8192, 3, 0) GRANULARITY 4,
			INDEX idx_content_fts content TYPE tokenbf_v1(16384, 3, 0) GRANULARITY 4,
			INDEX idx_topic_fts   topic_key TYPE tokenbf_v1(4096, 3, 0) GRANULARITY 4,
			INDEX idx_title_ngram title TYPE ngrambf_v1(4, 8192, 3, 0) GRANULARITY 4,
			INDEX idx_created  created_at TYPE minmax GRANULARITY 1,
			INDEX idx_obs_session session_id TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_hash content_hash TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_topic topic_key TYPE bloom_filter(0.01) GRANULARITY 1,
			INDEX idx_obs_room room TYPE bloom_filter(0.01) GRANULARITY 1
		)
		ENGINE = ReplacingMergeTree(updated_at)
		PRIMARY KEY (project, id)
		ORDER BY (project, id)
		SETTINGS index_granularity = 8192`,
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
			updated_at   Int64 DEFAULT 0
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
		`CREATE VIEW IF NOT EXISTS weak_observations AS
		SELECT id, project, type, strength, access_count, last_accessed, archived_at
		FROM observations FINAL
		WHERE deleted_at = 0 AND archived_at = 0 AND strength < 0.5`,
	}
	for _, level := range []string{"root", "wing", "room", "drawer"} {
		// No ANN index by default: dims vary by embedder (256 hash, 768 TEI)
		// and vector_similarity needs CH >= 25.8. Exact cosineDistance scans
		// are correct and version-portable; enable the ANN index out of band
		// (see migrations/other-engines/001_init_ch.sql) on deployments that
		// want it.
		statements = append(statements,
			fmt.Sprintf(`CREATE TABLE IF NOT EXISTS vectors_%s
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
			SETTINGS index_granularity = 512`, level),
			fmt.Sprintf("ALTER TABLE vectors_%s DROP INDEX IF EXISTS ann_idx", level),
		)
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
		"ALTER TABLE sessions ADD COLUMN IF NOT EXISTS last_activity Int64 DEFAULT 0",
		"ALTER TABLE sessions ADD COLUMN IF NOT EXISTS beliefs_formed String DEFAULT '[]'",
		"ALTER TABLE sessions ADD COLUMN IF NOT EXISTS episode_id String DEFAULT ''",
		"ALTER TABLE sessions ADD COLUMN IF NOT EXISTS updated_at Int64 DEFAULT 0",
		"ALTER TABLE relations ADD COLUMN IF NOT EXISTS updated_at Int64 DEFAULT 0",
		"ALTER TABLE relations DROP INDEX IF EXISTS idx_source", // prefix of ORDER BY
		"ALTER TABLE observations ADD CONSTRAINT IF NOT EXISTS chk_type CHECK type IN ('bugfix','architecture','decision','pattern','config','discovery','learning','rationale')",
		"ALTER TABLE observations ADD CONSTRAINT IF NOT EXISTS chk_scope CHECK scope IN ('project','personal')",
		"ALTER TABLE observations ADD CONSTRAINT IF NOT EXISTS chk_privacy CHECK privacy IN ('public','local','session','redacted')",
		// Lookup columns absent from ORDER BY (project, id): without these,
		// GetByID / FindByHash / FindByTopicKey / Timeline / GetObsByRoom are
		// full scans on top of a FINAL dedup merge.
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_created created_at TYPE minmax GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_session session_id TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_hash content_hash TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_topic topic_key TYPE bloom_filter(0.01) GRANULARITY 1",
		"ALTER TABLE observations ADD INDEX IF NOT EXISTS idx_obs_room room TYPE bloom_filter(0.01) GRANULARITY 1",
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
	)
	for _, statement := range statements {
		if err := s.exec(statement, nil); err != nil {
			return fmt.Errorf("clickhouse schema: %w", err)
		}
	}
	return nil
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

// ── HTTP plumbing ────────────────────────────────────────────────

func (s *Store) endpointIn(database string, params map[string]string) string {
	values := url.Values{}
	values.Set("database", database)
	for k, v := range params {
		values.Set(k, v)
	}
	return s.baseURL + "/?" + values.Encode()
}

// do sends a statement in the body, or data for a query passed as the `query`
// parameter (INSERT ... FORMAT JSONEachRow).
func (s *Store) do(ctx context.Context, query string, params map[string]string, data string) (string, error) {
	return s.doIn(ctx, s.database, query, params, data)
}

func (s *Store) doIn(ctx context.Context, database, query string, params map[string]string, data string) (string, error) {
	values := map[string]string{}
	for k, v := range params {
		values["param_"+k] = v
	}
	var body io.Reader
	if data != "" {
		values["query"] = query
		body = strings.NewReader(data)
	} else {
		body = strings.NewReader(query)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpointIn(database, values), body)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-ClickHouse-User", s.user)
	if s.password != "" {
		req.Header.Set("X-ClickHouse-Key", s.password)
	}
	if data != "" {
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("clickhouse request: %w", err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("clickhouse %s: %s", resp.Status, strings.TrimSpace(string(payload)))
	}
	return string(payload), nil
}

func (s *Store) exec(query string, params map[string]string) error {
	_, err := s.do(context.Background(), query, params, "")
	return err
}

// execIn — run a statement against another database (used to create the
// target database itself).
func (s *Store) execIn(database, query string) error {
	_, err := s.doIn(context.Background(), database, query, nil, "")
	return err
}

func (s *Store) scalarIntIn(database, query string, params ...map[string]string) (int64, error) {
	var p map[string]string
	if len(params) > 0 {
		p = params[0]
	}
	rows, err := s.selectMapsIn(database, query, p)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	for _, v := range rows[0] {
		return toInt64(v), nil
	}
	return 0, nil
}

func (s *Store) selectMapsIn(database, query string, params map[string]string) ([]map[string]any, error) {
	if !strings.Contains(query, "FORMAT ") {
		query += " FORMAT JSONEachRow"
	}
	text, err := s.doIn(context.Background(), database, query, params, "")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	out := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("clickhouse: decode row: %w", err)
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *Store) selectMaps(query string, params map[string]string) ([]map[string]any, error) {
	if !strings.Contains(query, "FORMAT ") {
		query += " FORMAT JSONEachRow"
	}
	text, err := s.do(context.Background(), query, params, "")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	out := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("clickhouse: decode row: %w", err)
		}
		out = append(out, row)
	}
	return out, nil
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

func (s *Store) execData(query, data string) error {
	_, err := s.do(context.Background(), query, nil, data)
	return err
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

func floatLiteral(value float64) (string, error) {
	if value != value || value > 3.4028235e38 || value < -3.4028235e38 {
		return "", fmt.Errorf("clickhouse: non-finite or out-of-range vector value")
	}
	return strconv.FormatFloat(value, 'g', -1, 64), nil
}

func (s *Store) vectorLiteral(embedding []float64) (string, error) {
	var b strings.Builder
	b.WriteByte('[')
	for i, value := range embedding {
		literal, err := floatLiteral(value)
		if err != nil {
			return "", err
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(literal)
	}
	b.WriteByte(']')
	return b.String(), nil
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
