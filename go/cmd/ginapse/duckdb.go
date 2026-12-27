package main

import (
	"fmt"
	"os"

	core "ginapse-go/internal/core"
	embedderpkg "ginapse-go/internal/embedder"
	"ginapse-go/internal/sched"
	storepkg "ginapse-go/internal/store"
	"ginapse-go/internal/workingmem"
)

// buildDuckDBRuntime — embedded DuckDB backend (build the binary with
// -tags duckdb): one file serves both the relational/FTS port and the vector
// port (vectors as DOUBLE[] + list_cosine_similarity, any embedder dims).
//
//	DUCKDB_PATH=/path/ginapse.duckdb   (default: <dir-of-binary>/data/ginapse.duckdb)
//	TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
//	  ginapse serve --backend duckdb-tei
//
// With forceTEI the TEI server is mandatory (health check fails fast). Without
// it, TEI is used when TEI_URL is set, otherwise the local embedder.
func buildDuckDBRuntime(forceTEI bool) (*backendRuntime, error) {
	var embedder core.Embedder
	if forceTEI || os.Getenv("TEI_URL") != "" || os.Getenv("GINAPSE_TEI_URL") != "" {
		tei := embedderpkg.NewTEI()
		model, version, err := tei.HealthCheck()
		if err != nil {
			return nil, fmt.Errorf("tei not reachable at %s: %w (start a TEI server, e.g. docker/docker-compose.clickhouse-tei.yml)", tei.URL, err)
		}
		fmt.Fprintf(os.Stderr, "[ginapse-go] tei ready: %s v%s\n", model, version)
		embedder = tei
	} else {
		local, err := pickEmbedder()
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(os.Stderr, "[ginapse-go] no TEI configured; using local embedder %s\n", local.ModelID())
		embedder = local
	}

	backend, err := storepkg.OpenDuckDB(storepkg.DuckDBConfig{
		Path:   os.Getenv("DUCKDB_PATH"),
		Dims:   int64(embedder.Dims()),
		DuckIR: os.Getenv("GINAPSE_DUCKDB_DUCKIR") == "1",
	})
	if err != nil {
		return nil, err
	}

	var asched core.Scheduler = sched.NewAsync()
	// GINAPSE_SCHED=inline: embeds síncronos (bench eval-locomo: sin cola de
	// TEI pendiente, 100% de observaciones con vector antes del eval).
	if os.Getenv("GINAPSE_SCHED") == "inline" {
		asched = sched.InlineScheduler{}
	}
	wm := workingmem.New()
	c := core.NewGinapseCore(backend, backend.Vectors(), embedder, asched, wm)
	c.SetDecisionEngine(buildDecisionEngine(embedder))
	fmt.Fprintf(os.Stderr, "[ginapse-go] duckdb backend (embedded DuckDB): %s (%dd, %s)\n",
		storepkg.DefaultDuckDBPath(), embedder.Dims(), embedder.ModelID())
	return &backendRuntime{
		core: c, sqlite: nil, sched: asched,
		close: func() { wm.Close(); _ = backend.Close() },
	}, nil
}
