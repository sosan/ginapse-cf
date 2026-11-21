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
//	otherwise          → local production wiring: ~/.ginapse/ginapse.db (or
//	                     $GINAPSE_DB), JSON-file vector store, in-process
//	                     FastEmbed embedder (no external server; GINAPSE_EMBEDDER
//	                     =fastembed|ollama|hash) with offline-hash degraded
//	                     fallback.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	core "ginapse-go/internal/core"
	"ginapse-go/internal/decision"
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
	case "search", "stats", "decay", "doctor", "compact", "sync", "navigate", "enrich", "eval", "decide":
		rest := os.Args[2:]
		c, st, asched, err := buildProdCore()
		if err != nil {
			fmt.Fprintln(os.Stderr, "[ginapse-go]", err)
			os.Exit(1)
		}
		if c.WorkingMemory() != nil {
			defer c.WorkingMemory().Close() // stop the workingmem sweeper
		}
		defer asched.Wait() // drain pending embeds before exit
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
		case "sync":
			cerr = runSync(rest, st, c)
		case "navigate":
			cerr = runNavigate(rest, c)
		case "enrich":
			cerr = runEnrich(rest, c)
		case "eval":
			cerr = runEval(rest, c)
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
		fmt.Fprintln(os.Stderr, "usage: ginapse-go [mcp|serve|search|stats|decay|doctor|compact|sync|navigate|enrich|eval|decide|version]")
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
	srv := mcpserver.NewServer(c)
	return srv.Run(context.Background(), mcpserver.StdioTransport())
}

// runProdMCP — local production wiring (DB at $GINAPSE_DB or ~/.ginapse).
// Returns the core + the async scheduler so callers can drain on exit.
// Tasks run fire-and-forget in goroutines (TS AsyncScheduler parity);
// fixture-mode keeps its own inline stub scheduler.
func buildProdCore() (*core.GinapseCore, *storepkg.Store, *schedpkg.AsyncScheduler, error) {
	dbPath := os.Getenv("GINAPSE_DB")
	if dbPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, nil, nil, fmt.Errorf("home dir: %w", err)
		}
		dbPath = filepath.Join(home, ".ginapse", "ginapse.db")
	}
	if dir := filepath.Dir(dbPath); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, nil, nil, fmt.Errorf("db dir: %w", err)
		}
	}

	st, err := storepkg.Open(dbPath, storepkg.SchemaSQL)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("open db: %w", err)
	}

	// Prod-only schema extension (Fase 4): session_ext table + the repaired
	// archivable_observations view / pinned & saliency columns. Fixture-mode
	// never runs this, keeping the parity harness byte-identical to TS.
	if err := st.EnsureProdSchema(); err != nil {
		return nil, nil, nil, err
	}
	if err := st.EnsureSessionExt(); err != nil {
		return nil, nil, nil, err
	}

	// Vectors: SQLite table inside the main DB by default (Fase 2, with
	// in-memory HNSW). GINAPSE_VECTORS keeps the legacy JSON-file store.
	var vectors core.Vectors
	if vecPath := os.Getenv("GINAPSE_VECTORS"); vecPath != "" {
		fs, err := vectorpkg.OpenFile(vecPath)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("open vectors (legacy file): %w", err)
		}
		vectors = fs
	} else {
		sv, err := vectorpkg.OpenSQLite(dbPath)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("open vectors (sqlite): %w", err)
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
		return nil, nil, nil, err
	}
	asched := schedpkg.NewAsync()
	// Working memory: TS local.ts injects InMemoryWorkingMemory as the 5th
	// constructor arg; prod wiring mirrors that (fixture mode passes none).
	wm := workingmem.New()
	c := core.NewGinapseCore(st, vectors, embedder, asched, wm)
	// Fase 7: decision engine from env (default heuristic; jev only when
	// GINAPSE_DECISIONS=jev — guardrail 2).
	c.SetDecisionEngine(decision.NewFromEnv())
	return c, st, asched, nil
}

// runProdMCP — stdio MCP over the production wiring.
func runProdMCP() error {
	c, _, asched, err := buildProdCore()
	if err != nil {
		return err
	}
	srv := mcpserver.NewServer(c)
	defer asched.Wait() // drain pending embeds/consolidations on stdio close
	return srv.Run(context.Background(), mcpserver.StdioTransport())
}

// runServe — HTTP API + MCP-over-SSE (Fase 3), production wiring.
// Port: argv[2] > $PORT > 7437 (TS original). Auth: $GINAPSE_TOKEN
// (empty → dev mode, /api/* open).
func runServe() error {
	if os.Getenv("GINAPSE_FIXTURE") == "1" {
		return fmt.Errorf("serve: fixture mode is mcp-stdio only (parity harness)")
	}
	c, _, asched, err := buildProdCore()
	if err != nil {
		return err
	}
	port := httpapi.DefaultPort
	if len(os.Args) > 2 {
		if p, err := strconv.Atoi(os.Args[2]); err == nil {
			port = p
		}
	} else if p := os.Getenv("PORT"); p != "" {
		if n, err := strconv.Atoi(p); err == nil {
			port = n
		}
	}
	decay, _ := time.ParseDuration(os.Getenv("GINAPSE_DECAY_INTERVAL"))
	return httpapi.Start(c, httpapi.Config{
		Port:          port,
		Token:         os.Getenv("GINAPSE_TOKEN"),
		DecayInterval: decay,
	}, asched)
}
