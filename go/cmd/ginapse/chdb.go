package main

import (
	"fmt"
	"os"
	"strconv"

	"ginapse-go/internal/chdb"
	core "ginapse-go/internal/core"
	embedderpkg "ginapse-go/internal/embedder"
	"ginapse-go/internal/sched"
	"ginapse-go/internal/workingmem"
)

// buildChdbRuntime — default backend: embedded ClickHouse (chDB) in-process,
// no external server. Data lives in $CHDB_PATH (default ~/.ginapse/chdb).
//
//	CHDB_PATH=~/.ginapse/chdb CHDB_DB=default CHDB_VECTOR_DIMS=256 \
//	  ginapse serve
//
// Embedder: TEI when TEI_URL/GINAPSE_TEI_URL is set (chdb-tei fails fast if
// unreachable), otherwise the local embedder. CHDB_VECTOR_DIMS overrides the
// dims check (default: the active embedder's dims).
func buildChdbRuntime(forceTEI bool) (*backendRuntime, error) {
	var embedder core.Embedder
	if forceTEI || os.Getenv("TEI_URL") != "" || os.Getenv("GINAPSE_TEI_URL") != "" {
		tei := embedderpkg.NewTEI()
		model, version, err := tei.HealthCheck()
		if err != nil {
			return nil, fmt.Errorf("tei not reachable at %s: %w", tei.URL, err)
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

	dims := int(embedder.Dims())
	if raw := os.Getenv("CHDB_VECTOR_DIMS"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("CHDB_VECTOR_DIMS: %q is not a positive integer", raw)
		}
		if parsed != dims {
			return nil, fmt.Errorf("embedder %s emits %d dims but CHDB_VECTOR_DIMS=%d", embedder.ModelID(), dims, parsed)
		}
		dims = parsed
	}

	st, err := chdb.Open(chdb.Config{
		Path:       os.Getenv("CHDB_PATH"),
		Database:   os.Getenv("CHDB_DB"),
		VectorDims: dims,
	})
	if err != nil {
		return nil, err
	}

	// GINAPSE_SCHED=inline: embeds síncronos (bench eval-locomo: sin cola de
	// TEI pendiente, 100% de observaciones con vector antes del eval).
	var asched core.Scheduler = sched.NewAsync()
	if os.Getenv("GINAPSE_SCHED") == "inline" {
		asched = sched.InlineScheduler{}
	}
	wm := workingmem.New()
	c := core.NewGinapseCore(st, st.Vectors(), embedder, asched, wm)
	c.SetDecisionEngine(buildDecisionEngine(embedder))
	fmt.Fprintf(os.Stderr, "[ginapse-go] chdb backend (embedded ClickHouse): %s db=%s (%dd, %s)\n",
		chdb.DefaultPath(), os.Getenv("CHDB_DB"), dims, embedder.ModelID())
	return &backendRuntime{
		core: c, sqlite: nil, sched: asched,
		close: func() { wm.Close(); _ = st.Close() },
	}, nil
}
