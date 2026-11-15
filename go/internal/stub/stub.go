// Package stub — deterministic parity fixtures (tests/parity/stubs.ts + seed.ts).
//
// CONTRACT: these algorithms must match stubs.ts byte-for-byte in float64.
package stub

import (
	"crypto/sha256"
	"encoding/binary"
	"strconv"
	"sync"

	"ginapse-go/internal/core"
	"ginapse-go/internal/store"
)

const (
	StubEmbedderID = "deterministic-stub@v1"
	StubDims       = 64
	// seed.ts constants
	T0     = 1_700_000_000_000
	StepMS = 3 * 60 * 1000
)

func SeedTS(index int64) int64 { return T0 + index*StepMS }

// StubVec — deterministic vector from text.
//  1. k = first 4 bytes of sha256(text), big-endian uint32
//  2. for i in 0..63: d = sha256("<k>:<i>"); a = first 4 bytes big-endian
//     v[i] = (a / 4294967296) * 2 - 1
//  3. no normalization
func StubVec(text string) []float64 {
	h := sha256.Sum256([]byte(text))
	k := binary.BigEndian.Uint32(h[0:4])
	vec := make([]float64, StubDims)
	for i := 0; i < StubDims; i++ {
		d := sha256.Sum256([]byte(strconv.FormatUint(uint64(k), 10) + ":" + strconv.Itoa(i)))
		a := binary.BigEndian.Uint32(d[0:4])
		vec[i] = (float64(a)/4294967296.0)*2 - 1
	}
	return vec
}

// ── Text builders — copied 1:1 from src/adapters/local/OllamaEmbedder.ts ──

func BuildRootText(obs *core.Observation) string {
	parts := []string{obs.Title, obs.Type, obs.Project, deref(obs.TopicKey), obs.Content, deref(obs.Verbatim)}
	return joinNonEmpty(parts, " | ")
}

func BuildWingText(obs *core.Observation) string {
	parts := []string{"project:" + obs.Project, "type:" + obs.Type, "scope:" + obs.Scope}
	return joinNonEmpty(parts, " ")
}

func BuildRoomText(obs *core.Observation) string {
	var room string
	if obs.Room != nil {
		room = "room:" + *obs.Room
	}
	return joinNonEmpty([]string{room, deref(obs.TopicKey), obs.Type, obs.Title}, " ")
}

func BuildDrawerText(obs *core.Observation) string {
	return joinNonEmpty([]string{obs.Content, deref(obs.Verbatim)}, "\n\n")
}

func joinNonEmpty(parts []string, sep string) string {
	out := ""
	first := true
	for _, p := range parts {
		if p == "" {
			continue
		}
		if !first {
			out += sep
		}
		out += p
		first = false
	}
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ─────────────────────────────────────────────
// Embedder
// ─────────────────────────────────────────────

type DeterministicEmbedder struct{}

func (DeterministicEmbedder) Embed(obs *core.Observation) (core.EmbeddingMap, error) {
	return core.EmbeddingMap{
		Root:   StubVec(BuildRootText(obs)),
		Wing:   StubVec(BuildWingText(obs)),
		Room:   StubVec(BuildRoomText(obs)),
		Drawer: StubVec(BuildDrawerText(obs)),
	}, nil
}

func (DeterministicEmbedder) EmbedQuery(text string, _ map[string]any) ([]float64, error) {
	return StubVec(text), nil
}

func (DeterministicEmbedder) ModelID() string { return StubEmbedderID }
func (DeterministicEmbedder) Dims() int64     { return StubDims }

// ─────────────────────────────────────────────
// VectorStore — stub, insertion-ordered, cosine + threshold + topK.
// Tie-break: score desc, then id ascending (matches TS).
// ─────────────────────────────────────────────

type StubVectorStore struct {
	mu    sync.Mutex
	order []string
	embs  map[string]core.EmbeddingMap
}

func NewStubVectorStore() *StubVectorStore {
	return &StubVectorStore{embs: map[string]core.EmbeddingMap{}}
}

func (v *StubVectorStore) Insert(id string, e core.EmbeddingMap) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, ok := v.embs[id]; !ok {
		v.order = append(v.order, id)
	}
	v.embs[id] = e
	return nil
}

func (v *StubVectorStore) Query(embedding []float64, level string, topK int, threshold float64, hasThreshold bool) ([]core.VectorMatch, error) {
	switch level {
	case "root", "wing", "room", "drawer":
	default:
		return nil, &core.TSCompatError{Msg: "Error: StubVectorStore: unknown level " + level}
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	type pair struct {
		id    string
		score float64
	}
	var out []pair
	for _, id := range v.order { // insertion order (JS Map iteration)
		e, ok := v.embs[id]
		if !ok {
			continue
		}
		var vec []float64
		switch level {
		case "root":
			vec = e.Root
		case "wing":
			vec = e.Wing
		case "room":
			vec = e.Room
		case "drawer":
			vec = e.Drawer
		}
		if len(vec) == 0 {
			continue
		}
		score := core.CosineSim(embedding, vec)
		if hasThreshold && score < threshold {
			continue
		}
		out = append(out, pair{id, score})
	}
	// stable sort: score desc; ties → id ascending (TS comparator)
	// (comparator (a,b) => (b.score - a.score) || (a.id < b.id ? -1 : 1))
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, b := out[j], out[j-1]
			less := false
			if b.score-a.score != 0 {
				less = b.score > a.score
			} else {
				less = a.id < b.id
			}
			if less {
				out[j], out[j-1] = out[j-1], out[j]
			} else {
				break
			}
		}
	}
	if len(out) > topK {
		out = out[:topK]
	}
	res := make([]core.VectorMatch, 0, len(out))
	for _, p := range out {
		res = append(res, core.VectorMatch{ID: p.id, Score: p.score})
	}
	return res, nil
}

func (v *StubVectorStore) Delete(ids []string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, id := range ids {
		delete(v.embs, id)
	}
	nz := v.order[:0]
	for _, id := range v.order {
		if _, ok := v.embs[id]; ok {
			nz = append(nz, id)
		}
	}
	v.order = nz
	return nil
}

func (v *StubVectorStore) EmbedderVersion() (string, error) { return StubEmbedderID, nil }

// ─────────────────────────────────────────────
// Scheduler — inline synchronous (see stubs.ts semantics: tasks must complete
// before the next MCP call is dispatched; quietMs + drain guarantee).
// ─────────────────────────────────────────────

type StableScheduler struct{}

func (StableScheduler) Schedule(fn func() error) {
	if err := fn(); err != nil {
		// TS logs fire-and-forget errors to stderr; keep stdout clean.
		println("[ginapse/scheduler]", err.Error())
	}
}

// ─────────────────────────────────────────────
// Seeding (seed.ts)
// ─────────────────────────────────────────────

type RowSpec struct {
	ID                 string
	Project            string
	Session            string
	Type               string
	Title              string
	Content            string
	Verbatim           string
	TopicKey           string
	Privacy            string
	Scope              string
	Agent              string
	PromptCtx          string
	Strength           float64
	HasStrength        bool
	AccessCount        int64
	LastAccessedOffset int64
	HasLastOffset      bool
	ArchivedAt         int64
	HasArchived        bool
	DeletedAt          int64
	HasDeleted         bool
	SupersededBy       string
	RevisionCount      int64
}

type SessionSpec struct {
	ID           string
	Project      string
	Agent        string
	StartedAt    int64
	EndedAt      int64
	HasEnded     bool
	Goal         string
	Summary      string
	Discoveries  string
	Accomplished string
	NextSteps    string
	Files        string
}

func seedRows() []RowSpec {
	return []RowSpec{
		{ID: "obs-gin-001", Project: "ginapse-cf", Session: "sess-gin-001", Type: "architecture",
			Title:    "Auth uses RS256 JWT with 15 min TTL",
			Content:  "Checked: /login flow, refresh token handling, cookie flags.",
			TopicKey: "architecture/auth-model", Agent: "claude-code"},
		{ID: "obs-gin-002", Project: "ginapse-cf", Session: "sess-gin-001", Type: "decision",
			Title:    "Refresh tokens in httpOnly cookie",
			Content:  "Why: XSS surface reduction. Refresh token never exposed to JS.",
			Verbatim: "res.cookie('refresh', token, { httpOnly: true, sameSite: 'strict' })",
			TopicKey: "architecture/refresh-token", Agent: "claude-code", PromptCtx: "how should we store refresh tokens securely"},
		{ID: "obs-gin-003", Project: "ginapse-cf", Session: "sess-gin-001", Type: "pattern",
			Title:    "Middleware chain for route guards",
			Content:  "Middleware chain pattern: guard → session → rate limit → handler.",
			Strength: 0.8, HasStrength: true, AccessCount: 2, HasLastOffset: true, LastAccessedOffset: 200},
		{ID: "obs-gin-004", Project: "ginapse-cf", Session: "sess-gin-001", Type: "config",
			Title:    "CORS allowlist for staging",
			Content:  "CORS allowlist: only *.example.net and localhost dev ports.",
			Verbatim: "CORS_ALLOWED_ORIGINS=https://staging.example.net,http://localhost:5173"},
		{ID: "obs-gin-005", Project: "ginapse-cf", Session: "sess-gin-001", Type: "discovery",
			Title:   "Upstream lib leaks stack traces",
			Content: "Upstream lib leaks stack traces in 500 responses when debug flag is on.",
			Privacy: "local"},
		{ID: "obs-gin-006", Project: "ginapse-cf", Session: "sess-gin-002", Type: "bugfix",
			Title:    "Race condition in session refresh",
			Content:  "Race condition in session refresh under concurrent tab load.",
			Verbatim: "if (!lock.tryAcquire(sessionid)) return; // was missing",
			Strength: 0.65, HasStrength: true, AccessCount: 1, HasLastOffset: true, LastAccessedOffset: 150},
		{ID: "obs-gin-007", Project: "ginapse-cf", Session: "sess-gin-002", Type: "decision",
			Title:        "Move session storage to Redis",
			Content:      "Move session storage to Redis to support horizontal scale.",
			SupersededBy: "belief-gin-1", RevisionCount: 2},
		{ID: "obs-gin-008", Project: "ginapse-cf", Session: "sess-gin-002", Type: "learning",
			Title:    "Redis key expiry vs sliding sessions",
			Content:  "Redis key expiry interacts badly with sliding sessions; prefer explicit renew.",
			Strength: 0.42, HasStrength: true, AccessCount: 0},
		{ID: "obs-gin-009", Project: "ginapse-cf", Session: "sess-gin-002", Type: "architecture",
			Title:    "Rate limiting at edge",
			Content:  "Rate limiting at edge with sliding window; token bucket per IP.",
			Strength: 0.2, HasStrength: true, AccessCount: 0},
		{ID: "obs-gin-010", Project: "ginapse-cf", Session: "sess-gin-002", Type: "bugfix",
			Title:    "Retry loop on 429 exhausted budget",
			Content:  "Retry loop on 429 exhausted the request budget in tests.",
			Strength: 0.15, HasStrength: true, AccessCount: 0},
		{ID: "obs-gin-011", Project: "ginapse-cf", Session: "sess-gin-002", Type: "rationale",
			Title:   "Redis migration rationale",
			Content: "Redis migration rationale: single-node SQLite cannot scale writes.",
			Scope:   "personal"},
		{ID: "obs-gin-012", Project: "ginapse-cf", Session: "sess-gin-003", Type: "discovery",
			Title:   "Dashboard crash after cache warmup",
			Content: "Dashboard crash after cache warmup with empty payload."},
		{ID: "obs-gin-013", Project: "ginapse-cf", Session: "sess-gin-003", Type: "bugfix",
			Title:   "Null-safe metrics collector",
			Content: "Null-safe metrics collector guards empty payload buckets."},
		{ID: "obs-gin-014", Project: "ginapse-cf", Session: "sess-gin-003", Type: "learning",
			Title:   "K8s upgrade checklist for stateful sets",
			Content: "K8s upgrade checklist for stateful sets: drain, backup, staggered rollout."},
		{ID: "obs-gin-015", Project: "ginapse-cf", Session: "sess-gin-003", Type: "config",
			Title:    "Postgres connection pool sizing",
			Content:  "Postgres connection pool sizing: 20 per pod, max 200 cluster.",
			Strength: 0.35, HasStrength: true},
		{ID: "obs-gin-016", Project: "ginapse-cf", Session: "sess-gin-003", Type: "decision",
			Title:   "Deprecate JSON logging in favor of OTLP",
			Content: "Deprecate JSON logging in favor of OTLP collectors next quarter."},
		{ID: "obs-gin-017", Project: "ginapse-cf", Session: "sess-gin-003", Type: "architecture",
			Title:   "Internal RPC keep-alive design",
			Content: "Internal RPC keep-alive: heartbeat ping every 30s, reconnect with jitter.",
			Agent:   "cursor"},
		{ID: "obs-gin-018", Project: "ginapse-cf", Session: "sess-gin-003", Type: "discovery",
			Title:   "Semantic dedup threshold analysis",
			Content: "Semantic dedup threshold: 0.86 cosine downgraded after eval run."},
		{ID: "obs-gin-019", Project: "ginapse-cf", Session: "sess-gin-003", Type: "pattern",
			Title:   "Retry with jitter helper",
			Content: "Retry with jitter helper lives in src/utils/backoff.ts."},
		{ID: "obs-gin-020", Project: "ginapse-cf", Session: "sess-gin-003", Type: "discovery",
			Title:   "Private audit notes",
			Content: "Internal audit discussion — restricted.",
			Privacy: "redacted"},
		{ID: "obs-gin-021", Project: "ginapse-cf", Session: "sess-gin-002", Type: "decision",
			Title:    "Use SQLite for local storage",
			Content:  "Use SQLite for local storage — superseded by Redis decision.",
			TopicKey: "architecture/local-store", SupersededBy: "belief-gin-1",
			Strength: 0.24, HasStrength: true},
		{ID: "obs-gin-022", Project: "ginapse-cf", Session: "sess-gin-001", Type: "learning",
			Title:    "Old refresh token rotation",
			Content:  "Old refresh token rotation scheme, replaced by httpOnly cookie.",
			TopicKey: "architecture/refresh-token", DeletedAt: 1, HasDeleted: true,
			RevisionCount: 3},
		{ID: "obs-gin-023", Project: "ginapse-cf", Session: "sess-gin-001", Type: "bugfix",
			Title:    "Cookie expires drift on slow clocks",
			Content:  "Cookie expires drift on slow clocks caused forced re-login.",
			Strength: 0.28, HasStrength: true},
		{ID: "obs-gin-024", Project: "ginapse-cf", Session: "sess-gin-002", Type: "discovery",
			Title:    "Session lock contention metrics",
			Content:  "Session lock contention metrics show spikes at 9am wall time.",
			Strength: 0.3, HasStrength: true},
		{ID: "obs-gin-025", Project: "ginapse-cf", Session: "sess-gin-002", Type: "config",
			Title:   "Session cookie sameSite config",
			Content: "Session cookie sameSite: strict; secure: true in prod.",
			Privacy: "session"},
		{ID: "obs-side-001", Project: "side-project-x", Session: "sess-side-001", Type: "architecture",
			Title:   "Side project uses Postgres only",
			Content: "Side project uses Postgres only, no CF Workers."},
		{ID: "obs-side-002", Project: "side-project-x", Session: "sess-side-001", Type: "decision",
			Title:   "Server-side rendering via Vite",
			Content: "Server-side rendering via Vite SSR plugin."},
		{ID: "obs-side-003", Project: "side-project-x", Session: "sess-side-001", Type: "learning",
			Title:   "Edge caching warm-up strategy",
			Content: "Edge caching warm-up strategy differs per region."},
		{ID: "obs-side-004", Project: "side-project-x", Session: "sess-side-001", Type: "bugfix",
			Title:   "SSR hydration mismatch fix",
			Content: "SSR hydration mismatch fixed by server-rendered footer."},
		{ID: "obs-side-005", Project: "side-project-x", Session: "sess-side-001", Type: "pattern",
			Title:   "Graceful shutdown pattern",
			Content: "Graceful shutdown pattern: SIGTERM drain then pool close."},
		{ID: "obs-personal-001", Project: "ginapse-cf", Session: "sess-gin-001", Type: "learning",
			Title:   "User prefers short PRs",
			Content: "User prefers short PRs with single-topic commits.",
			Scope:   "personal"},
		{ID: "obs-personal-002", Project: "ginapse-cf", Session: "sess-gin-001", Type: "pattern",
			Title:   "Commit message convention",
			Content: "Commit message convention: conventional commits with scope.",
			Scope:   "personal", Strength: 0.9, HasStrength: true, AccessCount: 3, HasLastOffset: true, LastAccessedOffset: 100},
		{ID: "obs-personal-003", Project: "ginapse-cf", Session: "sess-gin-002", Type: "decision",
			Title:   "Local-first memory storage",
			Content: "Local-first memory storage: memory stays on the machine by default.",
			Scope:   "personal"},
	}
}

func seededSessions() []SessionSpec {
	return []SessionSpec{
		{ID: "sess-gin-001", Project: "ginapse-cf", Agent: "claude-code",
			StartedAt: SeedTS(0), EndedAt: SeedTS(20), HasEnded: true,
			Goal:         "Design auth and refresh token flow",
			Summary:      "Auth loop designed; refresh stored httpOnly; CORS pinned.",
			Discoveries:  "Upstream lib leaks stack traces with debug flag on.",
			Accomplished: "Auth middleware chain drafted; rate limit decision.",
			NextSteps:    "Rollout cookies to staging; verify TTL in prod.",
			Files:        "src/auth/middleware.ts, src/auth/cookies.ts"},
		{ID: "sess-gin-002", Project: "ginapse-cf", Agent: "claude-code",
			StartedAt: SeedTS(30), EndedAt: SeedTS(50), HasEnded: true,
			Goal:         "Fix session refresh race",
			Discoveries:  "Redis expiry interacts badly with sliding sessions.",
			Accomplished: "Race fixed with tryAcquire lock.",
			Files:        "src/services/session.ts"},
		{ID: "sess-gin-003", Project: "ginapse-cf", Agent: "cursor",
			StartedAt: SeedTS(60)}, // intentionally open — keep-alive target
		{ID: "sess-side-001", Project: "side-project-x",
			StartedAt: SeedTS(35), EndedAt: SeedTS(45), HasEnded: true,
			Summary: "SSR pipeline wired; hydration fixed."},
	}
}

func seededRelations(relProvSet map[int][2]bool) []struct {
	R    core.Relation
	Prov bool
	Conf bool
} {
	mk := func(src, tgt, typ string, strength float64, evidence string, createdAt int64, prov string, confidence float64) struct {
		R    core.Relation
		Prov bool
		Conf bool
	} {
		r := core.Relation{SourceID: src, TargetID: tgt, Type: typ, Strength: strength,
			Evidence: evidence, CreatedAt: createdAt, Provenance: prov, Confidence: confidence}
		// TS seed: provenance/confidence are optional keys; absence → null →
		// saveRelation normalizes (provenance ?? "EXTRACTED",
		// confidence ?? strength). ConfSet only when the key was present.
		pv := prov != ""
		cf := confidence != 0
		return struct {
			R    core.Relation
			Prov bool
			Conf bool
		}{r, pv, cf}
	}
	return []struct {
		R    core.Relation
		Prov bool
		Conf bool
	}{
		mk("obs-gin-003", "obs-gin-001", "extends", 0.8, "shared auth model flow", SeedTS(20), "", 0),
		mk("obs-gin-007", "obs-gin-001", "contradicts", 0.7, "SQLite vs Redis storage decision", SeedTS(40), "INFERRED", 0.70),
		mk("obs-gin-012", "obs-gin-005", "caused_by", 0.6, "debug flag + slow clock", SeedTS(60), "EXTRACTED", 0.90),
		mk("obs-gin-015", "obs-gin-002", "related", 0.5, "cookie + redis expire interplay", SeedTS(60), "", 0),
		mk("obs-gin-010", "obs-gin-009", "related", 0.12, "rate limit vs retry budget", SeedTS(40), "AMBIGUOUS", 0.40),
		mk("obs-side-001", "obs-side-002", "related", 0.55, "revision on server framework", SeedTS(45), "", 0),
		mk("obs-personal-002", "obs-personal-001", "related", 0.6, "short PRs to scoped commits", SeedTS(20), "", 0),
		mk("obs-gin-014", "obs-gin-019", "related", 0.4, "upgrade checklist references backoff docs", SeedTS(60), "", 0),
	}
}

type seedBelief struct {
	ID          string
	Project     string
	Statement   string
	Confidence  float64
	EvidenceIDs []string
	ContrBy     []string
	Pinned      bool
	CreatedAt   int64
	UpdatedAt   int64
}

func seededBeliefs() []seedBelief {
	return []seedBelief{
		{ID: "belief-gin-1", Project: "ginapse-cf",
			Statement:  "Session storage moves to Redis under task lock",
			Confidence: 0.9, EvidenceIDs: []string{"obs-gin-007"}, ContrBy: []string{},
			CreatedAt: SeedTS(50), UpdatedAt: SeedTS(50)},
		{ID: "belief-gin-2", Project: "ginapse-cf",
			Statement:  "Refresh tokens never leave httpOnly cookies",
			Confidence: 0.75, EvidenceIDs: []string{"obs-gin-002"}, ContrBy: []string{},
			Pinned: true, CreatedAt: SeedTS(22), UpdatedAt: SeedTS(22)},
		{ID: "belief-side-1", Project: "side-project-x",
			Statement:  "SSR through Vite plugin is the canonical path",
			Confidence: 0.6, EvidenceIDs: []string{"obs-side-002"}, ContrBy: []string{},
			CreatedAt: SeedTS(45), UpdatedAt: SeedTS(45)},
	}
}

type seedSearchLog struct {
	ID          string
	Query       string
	Project     string
	ResultTypes []string
	CreatedAt   int64
}

func seededSearchLog() []seedSearchLog {
	return []seedSearchLog{
		{ID: "sl-1", Query: "auth token", Project: "ginapse-cf", ResultTypes: []string{"architecture", "decision"}, CreatedAt: SeedTS(15)},
		{ID: "sl-2", Query: "jwt ttl", Project: "ginapse-cf", ResultTypes: []string{"architecture"}, CreatedAt: SeedTS(18)},
		{ID: "sl-3", Query: "crash retry", Project: "ginapse-cf", ResultTypes: []string{"bugfix", "learning"}, CreatedAt: SeedTS(44)},
		{ID: "sl-4", Query: "cache", Project: "side-project-x", ResultTypes: []string{"discovery"}, CreatedAt: SeedTS(46)},
		{ID: "sl-5", Query: "k8s upgrade", Project: "side-project-x", ResultTypes: []string{"learning"}, CreatedAt: SeedTS(48)},
	}
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func i64Ptr(v int64, has bool) *int64 {
	if !has {
		return nil
	}
	return &v
}

func buildObservation(row RowSpec, index int, hash string) core.Observation {
	createdAt := SeedTS(int64(index) + 1)
	lastAccessed := createdAt
	if row.HasLastOffset {
		lastAccessed = createdAt + row.LastAccessedOffset*60_000
	}
	room := ""
	if row.TopicKey != "" {
		room = core.BuildRoom(row.TopicKey)
	}
	return core.Observation{
		ID: row.ID, Title: row.Title, Type: row.Type, Content: row.Content,
		Verbatim: strPtr(row.Verbatim),
		TopicKey: strPtr(row.TopicKey),
		Scope:    orDefaultScope(row.Scope), Project: row.Project,
		Room:          strPtr(room),
		SessionID:     row.Session,
		Agent:         strPtr(row.Agent),
		PromptContext: strPtr(row.PromptCtx),
		Privacy:       orDefaultPrivacy(row.Privacy),
		ContentHash:   hash,
		Strength:      orDefaultFloat(row.Strength, row.HasStrength, 1.0),
		AccessCount:   row.AccessCount,
		LastAccessed:  lastAccessed,
		ArchivedAt:    i64Ptr(row.ArchivedAt, row.HasArchived),
		SupersededBy:  strPtr(row.SupersededBy),
		DuplicateCnt:  0, RevisionCnt: row.RevisionCount,
		LastSeenAt: nil,
		DeletedAt:  i64Ptr(row.DeletedAt, row.HasDeleted),
		CreatedAt:  createdAt, UpdatedAt: createdAt,
	}
}

func orDefaultScope(s string) string {
	if s == "" {
		return "project"
	}
	return s
}

func orDefaultPrivacy(p string) string {
	if p == "" {
		return "public"
	}
	return p
}

func orDefaultFloat(v float64, has bool, def float64) float64 {
	if has {
		return v
	}
	return def
}

// EmbeddedSchema is set at build time by the fixture wiring (STUB_SCHEMA).
// Fixture-mode seeding uses the migrations/001_init.sql content.
var EmbeddedSchema string

// SeedDataset mirrors seed.ts seedDataset(dbPath): fresh DB with ONLY
// 001_init.sql, sessions, observations (deterministic hash over
// title|type|content|scope), relations, beliefs, raw hygiene stamps, live
// stub vector index for every non-deleted observation, raw search_log.
func SeedDataset(dbPath, schema string) (*store.Store, *StubVectorStore, DeterministicEmbedder, int, error) {
	embedder := DeterministicEmbedder{}
	vectors := NewStubVectorStore()

	st, err := store.Open(dbPath, schema)
	if err != nil {
		return nil, nil, embedder, 0, err
	}

	for _, s := range seededSessions() {
		sess := core.Session{
			ID: s.ID, Project: s.Project, Agent: strPtr(s.Agent),
			Summary: strPtr(s.Summary), Goal: strPtr(s.Goal),
			Discoveries: strPtr(s.Discoveries), Accomplished: strPtr(s.Accomplished),
			NextSteps: strPtr(s.NextSteps), Files: strPtr(s.Files),
			StartedAt: s.StartedAt, EndedAt: i64Ptr(s.EndedAt, s.HasEnded),
			BeliefsFormed: "[]", EpisodeID: nil,
		}
		if err := st.SaveSession(sess); err != nil {
			return nil, nil, embedder, 0, err
		}
	}

	rows := seedRows()
	observations := make([]core.Observation, 0, len(rows))
	for i, row := range rows {
		hash := core.HashObservation(row.Title, row.Type, row.Content, orDefaultScope(row.Scope))
		obs := buildObservation(row, i, hash)
		observations = append(observations, obs)
		if _, err := st.Save(obs); err != nil {
			return nil, nil, embedder, 0, err
		}
	}

	for _, rel := range seededRelations(nil) {
		r := rel.R
		r.ProvSet = rel.Prov
		r.ConfSet = rel.Conf
		if err := st.SaveRelation(r); err != nil {
			return nil, nil, embedder, 0, err
		}
	}

	for _, b := range seededBeliefs() {
		bel := core.Belief{
			ID: b.ID, Project: b.Project, Statement: b.Statement,
			Confidence: b.Confidence, EvidenceIDs: b.EvidenceIDs,
			ContradictedBy: b.ContrBy, Pinned: b.Pinned,
			CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt, DeletedAt: nil,
		}
		if err := st.SaveBelief(bel); err != nil {
			return nil, nil, embedder, 0, err
		}
	}

	// Freeze hygiene stamp: obs-gin-022 deleted_at = ts(25)
	if err := st.ExecRaw("UPDATE observations SET deleted_at = ? WHERE id = ?", SeedTS(25), "obs-gin-022"); err != nil {
		return nil, nil, embedder, 0, err
	}

	// Live stub vector index for every non-deleted observation
	for _, obs := range observations {
		if obs.DeletedAt != nil {
			continue
		}
		e, err := embedder.Embed(&obs)
		if err != nil {
			return nil, nil, embedder, 0, err
		}
		if err := vectors.Insert(obs.ID, e); err != nil {
			return nil, nil, embedder, 0, err
		}
	}

	for _, entry := range seededSearchLog() {
		typesJSON := "[" + quoteJoin(entry.ResultTypes) + "]"
		if err := st.ExecRaw("INSERT INTO search_log (id, query, project, result_types, result_count, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			entry.ID, entry.Query, entry.Project, typesJSON, int64(len(entry.ResultTypes)), entry.CreatedAt); err != nil {
			return nil, nil, embedder, 0, err
		}
	}

	return st, vectors, embedder, len(rows), nil
}

func quoteJoin(items []string) string {
	out := ""
	for i, s := range items {
		if i > 0 {
			out += ","
		}
		out += "\"" + s + "\""
	}
	return out
}
