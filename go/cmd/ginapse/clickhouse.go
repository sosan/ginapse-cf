package main

import (
	"fmt"
	"os"
	"strconv"

	core "ginapse-go/internal/core"
	embedderpkg "ginapse-go/internal/embedder"
	"ginapse-go/internal/sched"
	"ginapse-go/internal/workingmem"

	chpkg "ginapse-go/internal/clickhouse"
)

// buildClickHouseRuntime — Fase 9: one ClickHouse instance serves both the
// relational/FTS port and the vector port.
//
//	CLICKHOUSE_URL=http://localhost:8123 CLICKHOUSE_DB=ginapse \
//	CLICKHOUSE_USER=ginapse CLICKHOUSE_PASSWORD=changeme \
//	TEI_URL=http://localhost:8091 TEI_MODEL=BAAI/bge-base-en-v1.5 TEI_DIMS=768 \
//	  ginapse serve --backend clickhouse-tei
//
// With forceTEI the TEI server is mandatory (health check fails fast, like the
// TS clickhouse-tei entrypoint). Without it, TEI is used when TEI_URL is set,
// otherwise the local embedder — whose dims must match the ClickHouse usearch
// index (schema default: 768).
func buildClickHouseRuntime(forceTEI bool) (*backendRuntime, error) {
	dims := 768
	if raw := os.Getenv("CLICKHOUSE_VECTOR_DIMS"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			return nil, fmt.Errorf("CLICKHOUSE_VECTOR_DIMS: %q is not a positive integer", raw)
		}
		dims = parsed
	}

	ch, err := chpkg.Open(chpkg.Config{
		URL:        os.Getenv("CLICKHOUSE_URL"),
		Database:   os.Getenv("CLICKHOUSE_DB"),
		User:       os.Getenv("CLICKHOUSE_USER"),
		Password:   os.Getenv("CLICKHOUSE_PASSWORD"),
		VectorDims: dims,
	})
	if err != nil {
		return nil, fmt.Errorf("%w (no ClickHouse server available? use the default chdb backend — embedded engine, no server needed: GINAPSE_BACKEND=chdb)", err)
	}

	var embedder core.Embedder
	if forceTEI || os.Getenv("TEI_URL") != "" || os.Getenv("GINAPSE_TEI_URL") != "" {
		tei := embedderpkg.NewTEI()
		if model, version, err := tei.HealthCheck(); err != nil {
			ch.Close()
			return nil, fmt.Errorf("tei not reachable at %s: %w (start docker/docker-compose.clickhouse-tei.yml)", tei.URL, err)
		} else {
			fmt.Fprintf(os.Stderr, "[ginapse-go] tei ready: %s v%s\n", model, version)
		}
		if int(tei.Dims()) != dims {
			ch.Close()
			return nil, fmt.Errorf("TEI_DIMS=%d does not match CLICKHOUSE_VECTOR_DIMS=%d", tei.Dims(), dims)
		}
		embedder = tei
	} else {
		local, err := pickEmbedder()
		if err != nil {
			ch.Close()
			return nil, err
		}
		if int(local.Dims()) != dims {
			ch.Close()
			return nil, fmt.Errorf("embedder %s emits %d dims but the ClickHouse index expects %d; set CLICKHOUSE_VECTOR_DIMS or use TEI", local.ModelID(), local.Dims(), dims)
		}
		fmt.Fprintf(os.Stderr, "[ginapse-go] no TEI configured; using local embedder %s\n", local.ModelID())
		embedder = local
	}

	// GINAPSE_SCHED=inline: embeds síncronos (bench eval-locomo: sin cola de
	// TEI pendiente, 100% de observaciones con vector antes del eval).
	var asched core.Scheduler = sched.NewAsync()
	if os.Getenv("GINAPSE_SCHED") == "inline" {
		asched = sched.InlineScheduler{}
	}
	wm := workingmem.New()
	c := core.NewGinapseCore(ch, ch.Vectors(), embedder, asched, wm)
	c.SetDecisionEngine(buildDecisionEngine(embedder))
	fmt.Fprintf(os.Stderr, "[ginapse-go] clickhouse backend: %s/%s (%dd, %s)\n",
		os.Getenv("CLICKHOUSE_URL"), os.Getenv("CLICKHOUSE_DB"), dims, embedder.ModelID())
	return &backendRuntime{
		core: c, sqlite: nil, sched: asched,
		close: func() { wm.Close(); _ = ch.Close() },
	}, nil
}
