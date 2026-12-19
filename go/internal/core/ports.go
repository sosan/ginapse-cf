// Package core — interface ports (src/core/interfaces.ts).
package core

// LexicalRanker is an optional port for backends that can score a query against
// an inverted index with BM25 (ClickHouse implementation lives in adapters).
// Returns results sorted descending by BM25 score.
type LexicalRanker interface {
	RankBM25(project, query string, limit int) ([]SearchResult, error)
}

// Store — IStore (relational + FTS). Mirrors the TS adapter surface.
type Store interface {
	Save(obs Observation) (SaveResult, error)
	Update(id string, patch map[string]any) error
	Delete(id string, hard bool) error
	GetByID(id string) (Observation, bool, error)
	GetAll(project string, limit int64) ([]Observation, error)
	Search(query string, opts SearchOpts) ([]SearchResult, error)
	SaveSession(sess Session) error
	UpdateSession(id string, patch map[string]any) error
	GetSession(id string) (Session, bool, error)
	TouchSession(id string, lastActivity int64) (bool, error)
	Context(project string, limit int64) ([]Observation, error)
	Timeline(sessionID string) ([]Observation, error)
	SaveRelation(r Relation) error
	GetRelations(obsID string) ([]Relation, error)
	UpdateRelationStrength(sourceID, targetID string, strength float64) error
	FindRelation(sourceID, targetID, typ string) (Relation, bool, error)
	DeleteRelation(sourceID, targetID, typ string) error
	FindRelationsBetween(sourceID, targetID string) ([]Relation, error)
	UpdateDecay(id string, strength float64, accessCount int64, lastAccessed int64) error
	Archive(id string) error
	GetWeak(threshold float64) ([]Observation, error)
	Reinforce(id string) error
	FindByHash(hash string, project string, since int64) (Observation, bool, error)
	FindByTopicKey(topicKey, project, scope string) (Observation, bool, error)
	Stats(project *string) (StoreStats, error)
	LogSearch(query, project string, resultTypes []string) error
	GetPreferences(project string, since int64) ([]PreferencePattern, error)
	SaveBelief(b Belief) error
	UpdateBelief(id string, patch map[string]any) error
	GetBelief(id string) (Belief, bool, error)
	ListBeliefs(project string, minConfidence float64) ([]Belief, error)
	DeleteBelief(id string) error
	GetObsByRoom(room, project string, limit int64) ([]Observation, error)
	MarkSuperseded(obsID, beliefID string) error
	GetByTimeRange(project string, from, to int64) ([]Observation, error)
	ExecRaw(query string, args ...any) error
}

// Vectors — IVectorStore.
type Vectors interface {
	Insert(id string, e EmbeddingMap) error
	Query(embedding []float64, level string, topK int, threshold float64, hasThreshold bool) ([]VectorMatch, error)
	Delete(ids []string) error
}

// Embedder — IEmbedder.
type Embedder interface {
	Embed(obs *Observation) (EmbeddingMap, error)
	EmbedQuery(text string, opts map[string]any) ([]float64, error)
	ModelID() string
	Dims() int64
}

// RerankDoc — candidato a re-rankear (cross-encoder lee el texto, no el ID).
type RerankDoc struct {
	ID   string
	Text string
}

// Reranker — cross-encoder opcional (p. ej. TEI /rerank). Devuelve un score
// por documento, en el mismo orden que docs. El rerank ocurre en Go, después
// del RRF del hybrid; ClickHouse no participa.
type Reranker interface {
	Rerank(query string, docs []RerankDoc) ([]float64, error)
}

// VectorMeta — optional capability of a durable vector store: embedder
// version stamping for drift detection (TS LanceDBStore.embedderVersion;
// enrichment re_embed only acts when the stored version ≠ current).
type VectorMeta interface {
	EmbedderVersion() (string, error)
	SetEmbedderVersion(version string) error
}

// StaleDimsProbe — optional capability: list observation ids whose stored
// vectors use dims ≠ currentDims (legacy 256d hash vectors under a 384d
// FastEmbed). Doctor uses it to surface and repair degraded recall.
type StaleDimsProbe interface {
	StaleDimsIDs(currentDims int64) ([]string, error)
}

// Scheduler — IScheduler (inline synchronous in this port).
type Scheduler interface {
	Schedule(fn func() error)
}
