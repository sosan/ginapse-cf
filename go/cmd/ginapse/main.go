// ginapse-go — single binary version of ginapse-cf.
//
// Commands:
//
//	mcp      MCP stdio server (default)
//	serve    HTTP API + MCP-over-SSE (Fase 3)
//	version  print version
//
// Modes:
//
//	GINAPSE_FIXTURE=1  → parity-fixtures runtime: temp DB seeded byte-for-byte
//	                     from tests/parity/seed.ts + deterministic stub
//	                     embedder/vectors/scheduler. Used exclusively by the
//	                     parity harness; never touches ~/.ginapse.
//	otherwise          → production wiring per GINAPSE_BACKEND: chdb (default,
//	                     embedded ClickHouse in ~/.ginapse/chdb), local
//	                     (SQLite at $GINAPSE_DB), selfhosted, clickhouse.
//	                     Embedder: in-process FastEmbed (no external server;
//	                     GINAPSE_EMBEDDER=fastembed|ollama|hash) with
//	                     offline-hash degraded fallback, or TEI when TEI_URL
//	                     is set.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ginapse-go/internal/chdb"
	core "ginapse-go/internal/core"
	embedderpkg "ginapse-go/internal/embedder"
	"ginapse-go/internal/httpapi"
	mcpserver "ginapse-go/internal/mcp"
	schedpkg "ginapse-go/internal/sched"
	storepkg "ginapse-go/internal/store"
	stubpkg "ginapse-go/internal/stub"
	vectorpkg "ginapse-go/internal/vector"
	"ginapse-go/internal/workingmem"
)

const version = "0.1.0"

// pickEmbedder — GINAPSE_EMBEDDER selects the backend:
//
//	fastembed (default)  in-process ONNX BGE-small-en-v1.5, 384d
//	ollama               HTTP to a local Ollama (opt-in; unchanged behavior)
//	hash                 deterministic offline projection, 256d
//
// fastembed degrades to hash (with a stderr warning) when the ONNX runtime
// lib or the model files can't be prepared — local-first: the binary stays
// functional offline.
func pickEmbedder() (core.Embedder, error) {
	switch os.Getenv("GINAPSE_EMBEDDER") {
	case "ollama":
		return embedderpkg.NewOllama(), nil
	case "hash":
		return embedderpkg.NewHash(), nil
	default: // "fastembed" or empty
		fe, err := embedderpkg.NewFastEmbed()
		if err != nil {
			fmt.Fprintln(os.Stderr, "[ginapse-go] fastembed unavailable ("+err.Error()+"); degrading to offline hash embedder")
			return embedderpkg.NewHash(), nil
		}
		return fe, nil
	}
}

func main() {
	cmd := "mcp"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	switch cmd {
	case "mcp":
		if err := runMCP(); err != nil {
			fmt.Fprintln(os.Stderr, "[ginapse-go] mcp error:", err)
			os.Exit(1)
		}
	case "serve":
		if err := runServe(); err != nil {
			fmt.Fprintln(os.Stderr, "[ginapse-go] serve error:", err)
			os.Exit(1)
		}
	case "search", "stats", "decay", "doctor", "compact", "sync", "gitsync", "merge-project", "navigate", "enrich", "eval", "eval-locomo", "decide":
		rest := os.Args[2:]
		rt, err := buildRuntime()
		if err != nil {
			fmt.Fprintln(os.Stderr, "[ginapse-go]", err)
			os.Exit(1)
		}
		defer rt.close()
		c := rt.core
		if c.WorkingMemory() != nil {
			defer c.WorkingMemory().Close() // stop the workingmem sweeper
		}
		if w, ok := rt.sched.(interface{ Wait() }); ok {
			defer w.Wait() // drain pending embeds before exit
		}
		var cerr error
		switch cmd {
		case "search":
			cerr = runSearch(rest, c)
		case "stats":
			cerr = runStats(rest, c)
		case "decay":
			cerr = runDecay(rest, c)
		case "doctor":
			cerr = runDoctor(rest, c)
		case "compact":
			cerr = runCompact(rest, c)
		case "merge-project":
			cerr = runMergeProject(rest, c)
		case "gitsync":
			cerr = runGitSync(rest, c)
		case "sync":
			if rt.sqlite == nil {
				cerr = fmt.Errorf("sync requires the local backend (sync_manifest lives in SQLite)")
			} else {
				cerr = runSync(rest, rt.sqlite, c)
			}
		case "navigate":
			cerr = runNavigate(rest, c)
		case "enrich":
			cerr = runEnrich(rest, c)
		case "eval":
			cerr = runEval(rest, c)
		case "eval-locomo":
			cerr = runEvalLoCoMo(rest, c)
		case "decide":
			cerr = runDecide(rest, c)
		}
		if cerr != nil {
			fmt.Fprintln(os.Stderr, "[ginapse-go]", cmd, "error:", cerr)
			os.Exit(1)
		}
	case "version":
		fmt.Println("ginapse-go", version)
	default:
		fmt.Fprintln(os.Stderr, "[ginapse-go] unknown command:", cmd)
		fmt.Fprintln(os.Stderr, "usage: ginapse-go [mcp|serve|search|stats|decay|doctor|compact|sync|gitsync|merge-project|navigate|enrich|eval|eval-locomo|decide|version]")
		os.Exit(1)
	}
}

func runMCP() error {
	if os.Getenv("GINAPSE_FIXTURE") == "1" {
		return runFixtureMCP()
	}
	return runProdMCP()
}

// runFixtureMCP — parity harness runtime (temp DB, stub embedder/vectors).
func runFixtureMCP() error {
	dir, err := os.MkdirTemp("", "ginapse-fixture-")
	if err != nil {
		return fmt.Errorf("temp db: %w", err)
	}
	st, vectors, embedder, _, err := stubpkg.SeedDataset(filepath.Join(dir, "fixture.db"), storepkg.SchemaSQL)
	if err != nil {
		return fmt.Errorf("seed fixture: %w", err)
	}
	c := core.NewGinapseCore(st, vectors, embedder, stubpkg.StableScheduler{})
	srv, err := mcpserver.NewServer(c)
	if err != nil {
		return err
	}
	return srv.Run(context.Background(), mcpserver.StdioTransport())
}

// backendRuntime — the wired core plus the closers for its adapters.
// sqlite is nil for the self-hosted backend: the sync engine needs the
// SQLite sync_manifest helpers and is local-only.
type backendRuntime struct {
	core   *core.GinapseCore
	sqlite *storepkg.Store
	sched  core.Scheduler
	close  func()
}

// schedWait — drena tareas pendientes si el scheduler soporta Wait
// (*sched.AsyncScheduler); InlineScheduler no tiene nada pendiente.
func schedWait(s core.Scheduler) {
	if w, ok := s.(interface{ Wait() }); ok {
		w.Wait()
	}
}

// backendName — GINAPSE_BACKEND selects the storage backend:
//
//	duckdb (default)  embedded DuckDB single file (needs -tags duckdb), $DUCKDB_PATH;
//	                  TEI se usa si TEI_URL está puesto
//	duckdb-tei        embedded DuckDB + TEI obligatorio (fails fast si TEI no responde)
//	duckdb            embedded DuckDB single file (needs -tags duckdb), $DUCKDB_PATH
//	local             SQLite + HNSW-in-SQLite, in-process embedder
//	chdb              embedded ClickHouse (chDB) in-process, $CHDB_PATH (needs AVX2)
//	selfhosted        Postgres + Qdrant (DATABASE_URL / QDRANT_URL)
//	clickhouse        remote ClickHouse for store+vectors, TEI or local embedder
//	clickhouse-tei    remote ClickHouse + TEI (fails fast if TEI is unreachable)
//	chdb-tei          embedded chDB + TEI (fails fast if TEI is unreachable)
//	duckdb            embedded DuckDB single file (needs -tags duckdb), $DUCKDB_PATH
//	duckdb-tei        embedded DuckDB + TEI (fails fast if TEI is unreachable)
func backendName() string {
	return normalizeBackend(os.Getenv("GINAPSE_BACKEND"))
}

func normalizeBackend(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "":
		return "duckdb"
	case "chdb":
		return "chdb"
	case "local", "sqlite":
		return "local"
	case "selfhosted", "self-hosted", "postgres", "pg":
		return "selfhosted"
	case "clickhouse", "ch":
		return "clickhouse"
	case "clickhouse-tei", "ch-tei":
		return "clickhouse-tei"
	case "chdb-tei":
		return "chdb-tei"
	case "duckdb", "ddb":
		return "duckdb"
	case "duckdb-tei", "ddb-tei":
		return "duckdb-tei"
	default:
		return strings.ToLower(strings.TrimSpace(name))
	}
}

// cpuHasAVX2 — indirection so tests can simulate a CPU without AVX2.
var cpuHasAVX2 = chdb.CPUHasAVX2

// buildRuntime wires the core for the backend selected by GINAPSE_BACKEND.
func buildRuntime() (*backendRuntime, error) {
	b := backendName()
	// Embedded chdb needs AVX2; without it libchdb dies with SIGILL (not a
	// recoverable error). Default backend falls back to local sqlite with a
	// warning; an explicit GINAPSE_BACKEND=chdb* fails with a clear error.
	if (b == "chdb" || b == "chdb-tei") && !cpuHasAVX2() {
		return nil, fmt.Errorf("backend %q requiere AVX2 y esta CPU no la soporta (chdb embebido hace SIGILL); usa GINAPSE_BACKEND=duckdb-tei o local", b)
	}
	return buildRuntimeFor(b)
}

func buildRuntimeFor(backend string) (*backendRuntime, error) {
	switch backend {
	case "chdb", "chdb-tei":
		return buildChdbRuntime(backend == "chdb-tei")
	case "local":
		return buildLocalRuntime()
	case "selfhosted":
		return buildSelfHostedRuntime()
	case "clickhouse", "clickhouse-tei":
		return buildClickHouseRuntime(backend == "clickhouse-tei")
	case "duckdb", "duckdb-tei":
		return buildDuckDBRuntime(backend == "duckdb-tei")
	default:
		return nil, fmt.Errorf("unknown backend %q (use chdb, local, selfhosted, clickhouse, clickhouse-tei, chdb-tei, duckdb or duckdb-tei)", backend)
	}
}

// buildLocalRuntime — local production wiring (DB at $GINAPSE_DB or ~/.ginapse).
// Tasks run fire-and-forget in goroutines (TS AsyncScheduler parity);
// fixture-mode keeps its own inline stub scheduler.
func buildLocalRuntime() (*backendRuntime, error) {
	dbPath := os.Getenv("GINAPSE_DB")
	if dbPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("home dir: %w", err)
		}
		dbPath = filepath.Join(home, ".ginapse", "ginapse.db")
	}
	if dir := filepath.Dir(dbPath); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("db dir: %w", err)
		}
	}

	st, err := storepkg.Open(dbPath, storepkg.SchemaSQL)
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}

	// Prod-only schema extension (Fase 4): session_ext table + the repaired
	// archivable_observations view / pinned & saliency columns. Fixture-mode
	// never runs this, keeping the parity harness byte-identical to TS.
	if err := st.EnsureProdSchema(); err != nil {
		st.Close()
		return nil, err
	}
	if err := st.EnsureSessionExt(); err != nil {
		st.Close()
		return nil, err
	}

	// Vectors: SQLite table inside the main DB by default (Fase 2, with
	// in-memory HNSW). GINAPSE_VECTORS keeps the legacy JSON-file store.
	var vectors core.Vectors
	if vecPath := os.Getenv("GINAPSE_VECTORS"); vecPath != "" {
		fs, err := vectorpkg.OpenFile(vecPath)
		if err != nil {
			st.Close()
			return nil, fmt.Errorf("open vectors (legacy file): %w", err)
		}
		vectors = fs
	} else {
		sv, err := vectorpkg.OpenSQLite(dbPath)
		if err != nil {
			st.Close()
			return nil, fmt.Errorf("open vectors (sqlite): %w", err)
		}
		// One-time import from the legacy file if the table is empty.
		if sv.Len() == 0 {
			home, _ := os.UserHomeDir()
			if n, err := sv.ImportFromFile(filepath.Join(home, ".ginapse", "vectors.json")); err != nil {
				fmt.Fprintln(os.Stderr, "[ginapse-go] legacy vectors import failed:", err)
			} else if n > 0 {
				fmt.Fprintf(os.Stderr, "[ginapse-go] imported %d legacy vectors into SQLite\n", n)
			}
		}
		vectors = sv
	}

	embedder, err := pickEmbedder()
	if err != nil {
		st.Close()
		return nil, err
	}
	asched := schedpkg.NewAsync()
	// Working memory: TS local.ts injects InMemoryWorkingMemory as the 5th
	// constructor arg; prod wiring mirrors that (fixture mode passes none).
	wm := workingmem.New()
	c := core.NewGinapseCore(st, vectors, embedder, asched, wm)
	// Rerank cross-encoder en el hybrid (post-RRF, en Go): solo si el embedder
	// lo soporta (TEI /rerank) y GINAPSE_RERANK != "0".
	if r, ok := embedder.(core.Reranker); ok && os.Getenv("GINAPSE_RERANK") == "1" {
		c.SetReranker(r)
		fmt.Fprintf(os.Stderr, "[ginapse-go] reranker habilitado (%s)\n", embedder.ModelID())
	}
	// Fase 7: decision engine from env (default heuristic; jev only when
	// GINAPSE_DECISIONS=jev — guardrail 2).
	c.SetDecisionEngine(buildDecisionEngine(embedder))
	return &backendRuntime{
		core: c, sqlite: st, sched: asched,
		close: func() { _ = st.Close() },
	}, nil
}

// buildSelfHostedRuntime — Fase 8 self-hosted wiring: Postgres for the
// relational/FTS port and Qdrant for the four palace levels.
//
//	psql -v ON_ERROR_STOP=1 -1 $DATABASE_URL -f migrations/other-engines/postgres.sql
//	DATABASE_URL=postgres://... QDRANT_URL=http://localhost:6333 \
//	  ginapse serve --backend selfhosted
//
// Vector dims default to the active embedder's dims; override with
// GINAPSE_QDRANT_DIMS when an external embedder (Ollama/TEI) reports a
// different size than it actually emits.
func buildSelfHostedRuntime() (*backendRuntime, error) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("GINAPSE_DATABASE_URL")
	}
	if dsn == "" {
		return nil, fmt.Errorf("selfhosted backend requires DATABASE_URL (Postgres connection string)")
	}
	pg, err := storepkg.OpenPostgres(dsn)
	if err != nil {
		return nil, err
	}

	embedder, err := pickEmbedder()
	if err != nil {
		pg.Close()
		return nil, err
	}

	dims := int(embedder.Dims())
	if raw := os.Getenv("GINAPSE_QDRANT_DIMS"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			pg.Close()
			return nil, fmt.Errorf("GINAPSE_QDRANT_DIMS: %q is not a positive integer", raw)
		}
		dims = parsed
	}
	vec, err := vectorpkg.OpenQdrant(vectorpkg.QdrantConfig{
		URL:    os.Getenv("QDRANT_URL"),
		APIKey: os.Getenv("QDRANT_API_KEY"),
		Dims:   dims,
	})
	if err != nil {
		pg.Close()
		return nil, err
	}

	asched := schedpkg.NewAsync()
	wm := workingmem.New()
	c := core.NewGinapseCore(pg, vec, embedder, asched, wm)
	if r, ok := embedder.(core.Reranker); ok && os.Getenv("GINAPSE_RERANK") == "1" {
		c.SetReranker(r)
	}
	c.SetDecisionEngine(buildDecisionEngine(embedder))
	fmt.Fprintf(os.Stderr, "[ginapse-go] selfhosted backend: postgres + qdrant (%dd, %s)\n", dims, embedder.ModelID())
	// Keep every adapter's idempotent close: there is nothing to flush, but
	// the working-memory sweeper and the HTTP pools must stop.
	return &backendRuntime{
		core: c, sqlite: nil, sched: asched,
		close: func() { wm.Close(); _ = vec.Close(); _ = pg.Close() },
	}, nil
}

// runProdMCP — stdio MCP over the selected backend.
func runProdMCP() error {
	rt, err := buildRuntime()
	if err != nil {
		return err
	}
	defer rt.close()
	srv, err := mcpserver.NewServer(rt.core)
	if err != nil {
		return err
	}
	if w, ok := rt.sched.(interface{ Wait() }); ok {
		defer w.Wait() // drain pending embeds/consolidations on stdio close
	}
	return srv.Run(context.Background(), mcpserver.StdioTransport())
}

// runServe — HTTP API + MCP-over-SSE (Fase 3), production wiring.
// Port: --port/argv > $PORT > 7437. Backend: --backend > $GINAPSE_BACKEND.
func runServe() error {
	if os.Getenv("GINAPSE_FIXTURE") == "1" {
		return fmt.Errorf("serve: fixture mode is mcp-stdio only (parity harness)")
	}
	backend, port, err := serveOptions(os.Args[2:])
	if err != nil {
		return err
	}
	if backend == "" {
		backend = backendName()
	} else {
		backend = normalizeBackend(backend)
	}
	rt, err := buildRuntimeFor(backend)
	if err != nil {
		return err
	}
	defer rt.close()
	if rt.core.WorkingMemory() != nil {
		defer rt.core.WorkingMemory().Close()
	}
	var drain interface{ Wait() }
	if w, ok := rt.sched.(interface{ Wait() }); ok {
		drain = w
		defer w.Wait()
	}
	decay, _ := time.ParseDuration(os.Getenv("GINAPSE_DECAY_INTERVAL"))
	return httpapi.Start(rt.core, httpapi.Config{
		Port:          port,
		Token:         os.Getenv("GINAPSE_TOKEN"),
		DecayInterval: decay,
	}, drain)
}

func serveOptions(args []string) (backend string, port int, err error) {
	port = httpapi.DefaultPort
	if raw := os.Getenv("PORT"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil {
			port = parsed
		}
	}
	for i := 0; i < len(args); i++ {
		if value, ok := strings.CutPrefix(args[i], "--backend="); ok {
			if value == "" {
				return "", 0, fmt.Errorf("--backend needs a value")
			}
			backend = value
			continue
		}
		if value, ok := strings.CutPrefix(args[i], "--port="); ok {
			port, err = strconv.Atoi(value)
			if err != nil || port <= 0 {
				return "", 0, fmt.Errorf("invalid --port %q", value)
			}
			continue
		}
		switch args[i] {
		case "--backend", "-backend":
			if i+1 >= len(args) {
				return "", 0, fmt.Errorf("--backend needs a value")
			}
			i++
			backend = args[i]
		case "--port", "-port":
			if i+1 >= len(args) {
				return "", 0, fmt.Errorf("--port needs a value")
			}
			i++
			port, err = strconv.Atoi(args[i])
			if err != nil || port <= 0 {
				return "", 0, fmt.Errorf("invalid --port %q", args[i])
			}
		default:
			parsed, parseErr := strconv.Atoi(args[i])
			if parseErr != nil || parsed <= 0 {
				return "", 0, fmt.Errorf("unknown serve option %q", args[i])
			}
			port = parsed
		}
	}
	return backend, port, nil
}
