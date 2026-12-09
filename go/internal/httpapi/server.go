// Package httpapi — port of src/entrypoints/http-server.ts + auth.ts (the
// parts `serve` uses). net/http stdlib only.
//
// Two surfaces on one port, like the TS original:
//
//	REST: /api/*   — mirrors the Ginapse original HTTP API (port 7437)
//	MCP:  /mcp     — SSE stream for remote agents (GET creates the session;
//	                 POST to the endpoint event's URL delivers messages)
//	GET  /health   — liveness + observation count
//
// Auth (auth.ts semantics):
//   - Bearer token on /api/*; unset token = dev mode (no auth). Constant-time
//     compare via SHA-256 digests + subtle.ConstantTimeCompare, mirroring the
//     TS sha256 + timingSafeEqual pair.
//   - /mcp and /health carry no auth in the TS local server either.
package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	core "ginapse-go/internal/core"
	mcpserver "ginapse-go/internal/mcp"
)

// scheduler — drain interface (satisfied by *sched.AsyncScheduler; kept
// local to avoid importing sched here).
type scheduler interface {
	Wait()
}

type Config struct {
	Port  int
	Token string // GINAPSE_TOKEN; empty → dev mode, /api/* unauthenticated
	// DecayInterval — optional background decay job (Go extension; TS runs
	// runDecayJob via the Worker cron trigger). "24h"/"6h"/"30m"…; unset →
	// no automatic decay (the REST POST /api/decay stays available).
	DecayInterval time.Duration
	// ShutdownTimeout — graceful drain budget. Default 10s.
	ShutdownTimeout time.Duration
}

// DefaultPort — TS original: 7437.
const DefaultPort = 7437

// Start runs the HTTP server until SIGINT/SIGTERM. On signal: stop the
// decay ticker → graceful server shutdown → scheduler drain.
func Start(c *core.GinapseCore, cfg Config, sched scheduler) error {
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 10 * time.Second
	}

	// Each SSE session gets its own MCP server instance (TS: createMcpServer
	// inside the /mcp GET handler).
	sse := mcpsdk.NewSSEHandler(func(*http.Request) *mcpsdk.Server {
		srv, err := mcpserver.NewServer(c)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[ginapse/httpapi] mcp schema: %v\n", err)
			return mcpsdk.NewServer(&mcpsdk.Implementation{Name: "ginapse", Version: "err"}, nil)
		}
		return srv
	}, nil)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		stats, err := c.MemStats(nil)
		if err != nil {
			(&authError{"internal", err.Error(), http.StatusInternalServerError}).write(w)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":       "ok",
			"observations": stats.TotalObservations,
			"ts":           time.Now().UnixMilli(),
		})
	})
	mux.Handle("/mcp", sse)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if err := tokenAuth(cfg.Token)(r); err != nil {
			err.write(w)
			return
		}
		handleRest(w, r, c)
	})

	// SSE: WriteTimeout must stay 0 (long-lived streams); body-read budgets
	// via ReadHeaderTimeout/IdleTimeout.
	srv := &http.Server{
		Addr:              ":" + strconv.Itoa(cfg.Port),
		Handler:           cors(mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// Optional background decay job (TS: Worker cron trigger equivalent).
	var decayStop chan struct{}
	if cfg.DecayInterval > 0 {
		decayStop = make(chan struct{})
		go func() {
			t := time.NewTicker(cfg.DecayInterval)
			defer t.Stop()
			for {
				select {
				case <-t.C:
					// Panic containment: this goroutine has no supervisor —
					// a panic in RunDecayJob would kill the whole server.
					runDecaySafely(c)
				case <-decayStop:
					return
				}
			}
		}()
	}

	addr := "http://localhost:" + strconv.Itoa(cfg.Port)
	fmt.Fprintln(os.Stderr, "[ginapse] HTTP server listening on "+addr)
	fmt.Fprintln(os.Stderr, "[ginapse] MCP endpoint: "+addr+"/mcp")
	fmt.Fprintln(os.Stderr, "[ginapse] REST API:     "+addr+"/api/")

	// Graceful shutdown on SIGINT/SIGTERM.
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()

	var err error
	select {
	case err = <-errCh: // listen failure or non-graceful server error
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
	case <-sigCtx.Done():
		fmt.Fprintln(os.Stderr, "[ginapse] shutting down…")
		ctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		err = srv.Shutdown(ctx)
		cancel()
	}
	if decayStop != nil {
		close(decayStop)
	}
	if sched != nil {
		sched.Wait() // drain pending embeds/consolidations
	}
	return err
}

// ─────────────────────────────────────────────
// Middleware — CORS (agents may be on different origins)
// ─────────────────────────────────────────────

// runDecaySafely — one decay tick with panic + error containment (logged
// to stderr; the ticker keeps ticking).
func runDecaySafely(c *core.GinapseCore) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "[ginapse/decay] panic recovered: %v\n%s", r, debug.Stack())
		}
	}()
	res, err := c.RunDecayJob()
	if err != nil {
		fmt.Fprintln(os.Stderr, "[ginapse/decay]", err)
		return
	}
	fmt.Fprintf(os.Stderr, "[ginapse/decay] updated=%d archived=%d skipped=%d\n",
		res.Updated, res.Archived, res.Skipped)
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Panic containment: an unexpected panic in any handler (REST, SSE,
		// MCP SDK) answers a 500 error envelope instead of crashing the
		// whole server process (TS: an uncaught throw is per-request too).
		// If headers were already streamed, the write is a no-op.
		defer func() {
			if rec := recover(); rec != nil {
				fmt.Fprintf(os.Stderr, "[ginapse/http] panic recovered: %v\n%s", rec, debug.Stack())
				(&authError{"internal", fmt.Sprintf("internal error: %v", rec), http.StatusInternalServerError}).write(w)
			}
		}()
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Session-Id, X-Mcp-Session-Id")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ─────────────────────────────────────────────
// auth.ts port — bearer token, error envelope
// ─────────────────────────────────────────────

// authError — the TS jsonError Response, as a value the handler writes.
type authError struct {
	code    string
	message string
	status  int
}

func (e *authError) write(w http.ResponseWriter) {
	writeJSON(w, e.status, map[string]any{
		"error": map[string]any{
			"code":      e.code,
			"message":   e.message,
			"requestId": core.GenerateID(),
			"ts":        time.Now().UnixMilli(),
		},
	})
}

// tokenAuth — bearer-token auth for /api/*; no-op when token is empty
// (dev mode). Constant-time: both sides are SHA-256'd before the subtle
// compare, exactly like auth.ts's timingSafeEqual(provided, token).
func tokenAuth(token string) func(*http.Request) *authError {
	return func(r *http.Request) *authError {
		if token == "" {
			return nil
		}
		provided := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if !timingSafeEqualStrings(provided, token) {
			return &authError{"unauthorized", "Invalid or missing token", http.StatusUnauthorized}
		}
		return nil
	}
}

// timingSafeEqualStrings — constant-time equality of two strings via their
// SHA-256 digests (equal length always → no length leak).
func timingSafeEqualStrings(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// ─────────────────────────────────────────────
// REST API — mirrors http-server.ts handleRest
// ─────────────────────────────────────────────

func handleRest(w http.ResponseWriter, r *http.Request, c *core.GinapseCore) {
	path := strings.TrimPrefix(r.URL.Path, "/api/")

	var body map[string]any
	if r.Method != http.MethodGet {
		b, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
		if err != nil {
			(&authError{"bad_request", err.Error(), http.StatusBadRequest}).write(w)
			return
		}
		if len(b) > 0 {
			if err := json.Unmarshal(b, &body); err != nil {
				// TS: JSON.parse throws → caught → 500 {error: String(err)}
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		}
	}

	// Route table — same shapes as the TS switch. mcp.Dispatch provides the
	// identical snake_case → core mapping used by the MCP surface.
	call := func(name string, args map[string]any) {
		res, err := mcpserver.Dispatch(c, name, args)
		if err != nil {
			// TS: `await core.mem_save(body)` throws → catch → 500.
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSONAny(w, http.StatusOK, res)
	}

	switch {
	// POST /api/save
	case r.Method == http.MethodPost && path == "save":
		call("mem_save", body)

	// POST /api/search
	case r.Method == http.MethodPost && path == "search":
		call("mem_search", body)

	// POST /api/update
	case r.Method == http.MethodPost && path == "update":
		call("mem_update", body)

	// GET /api/observations/:id
	case r.Method == http.MethodGet && strings.HasPrefix(path, "observations/"):
		res, err := c.MemGetObservation(strings.TrimPrefix(path, "observations/"))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if res == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Not found"})
			return
		}
		writeJSONAny(w, http.StatusOK, res)

	// DELETE /api/observations/:id?hard=true
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "observations/"):
		if err := c.MemDelete(strings.TrimPrefix(path, "observations/"), r.URL.Query().Get("hard") == "true"); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})

	// GET /api/timeline/:obsId
	case r.Method == http.MethodGet && strings.HasPrefix(path, "timeline/"):
		call("mem_timeline", map[string]any{"observation_id": strings.TrimPrefix(path, "timeline/")})

	// GET /api/context/:project
	case r.Method == http.MethodGet && strings.HasPrefix(path, "context/"):
		// TS REST: core.mem_context(project) — core default limit 20.
		res, err := c.MemContext(strings.TrimPrefix(path, "context/"), 20, true)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSONAny(w, http.StatusOK, res)

	// GET /api/related/:id
	case r.Method == http.MethodGet && strings.HasPrefix(path, "related/"):
		// TS REST: core.mem_related(id) — graph defaults (depth 2, strength 0.2).
		res, err := c.MemRelated(strings.TrimPrefix(path, "related/"), core.GraphRelatedOpts{MaxDepth: 2, MinStrength: 0.2})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSONAny(w, http.StatusOK, res)

	// POST /api/sessions/start
	case r.Method == http.MethodPost && path == "sessions/start":
		call("mem_session_start", body)

	// POST /api/sessions/:id/end
	case r.Method == http.MethodPost && sessionsEndRe(path):
		if err := c.MemSessionEnd(strings.Split(path, "/")[1]); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})

	// POST /api/sessions/summary
	case r.Method == http.MethodPost && path == "sessions/summary":
		call("mem_session_summary", body)

	// POST /api/decay — Go extension (TS runs runDecayJob via CF cron trigger
	// or `npx ginapse-cf decay`); exposed for external schedulers.
	case r.Method == http.MethodPost && path == "decay":
		res, err := c.RunDecayJob()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSONAny(w, http.StatusOK, res)

	// POST /api/sessions/keep-alive — Go extension (TS exposes the same core
	// call only via the hono internal RPC on Workers). Body: {session_id}.
	case r.Method == http.MethodPost && path == "sessions/keep-alive":
		res, err := c.MemSessionKeepAlive(str(body, "session_id"))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSONAny(w, http.StatusOK, res)

	// POST /api/judge
	case r.Method == http.MethodPost && path == "judge":
		call("mem_judge", body)

	// POST /api/compare
	case r.Method == http.MethodPost && path == "compare":
		call("mem_compare", body)

	// POST /api/suggest-topic-key — {topic_key} (hono/rest.ts:125; the
	// dispatch already returns the exact TS shape).
	case r.Method == http.MethodPost && path == "suggest-topic-key":
		call("mem_suggest_topic_key", body)

	// POST /api/compact — Go extension (same class as decay/keep-alive):
	// runs the compaction pipeline for a project. TS never exposes a
	// caller for ProjectCompaction; scripts use this or the CLI.
	case r.Method == http.MethodPost && path == "compact":
		res, err := c.MaybeCompactProject(str(body, "project"), compactionOptsFrom(body))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSONAny(w, http.StatusOK, res)

	// GET /api/stats?project=
	case r.Method == http.MethodGet && path == "stats":
		res, err := c.MemStats(strPtr(r.URL.Query().Get("project")))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSONAny(w, http.StatusOK, res)

	// GET /api/doctor/:project
	case r.Method == http.MethodGet && strings.HasPrefix(path, "doctor/"):
		call("mem_doctor", map[string]any{"project": strings.TrimPrefix(path, "doctor/")})

	// GET /api/project?cwd=...
	case r.Method == http.MethodGet && path == "project":
		cwd := r.URL.Query().Get("cwd")
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		res, err := c.MemCurrentProject(cwd)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSONAny(w, http.StatusOK, res)

	// POST /api/merge-projects
	case r.Method == http.MethodPost && path == "merge-projects":
		call("mem_merge_projects", body)

	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": fmt.Sprintf("Unknown endpoint: %s /api/%s", r.Method, path)})
	}
}

// sessionsEndRe — TS: path.match(/^sessions\/.+\/end$/) (split part[1] is the id).
func sessionsEndRe(path string) bool {
	p := strings.Split(path, "/")
	return len(p) == 3 && p[0] == "sessions" && p[2] == "end" && p[1] != ""
}

// compactionOptsFrom — CompactionOptions from a REST body (threshold only
// for now; age_days/max_archive keep their defaults).
func compactionOptsFrom(body map[string]any) core.CompactionOptions {
	opts := core.CompactionOptions{}
	if v, ok := body["threshold"]; ok {
		if f, ok := v.(float64); ok {
			opts.Threshold = &[]int64{int64(f)}[0]
		}
	}
	return opts
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func str(a map[string]any, key string) string {
	if v, ok := a[key].(string); ok {
		return v
	}
	return ""
}

// ─────────────────────────────────────────────
// JSON helpers — JS-shaped output (NaN→null etc.) via mcp.JSJSON
// ─────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, v map[string]any) {
	writeJSONAny(w, status, v)
}

func writeJSONAny(w http.ResponseWriter, status int, v any) {
	s, err := mcpserver.JSJSON(v)
	if err != nil {
		s = fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write([]byte(s)); err != nil {
		_ = err // client gone
	}
}
