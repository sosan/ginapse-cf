// httpapi tests (previously smoke-only): auth, CORS, error envelope, 404,
// health, and the Fase 4 extension routes — against a prod-wired store.
package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ginapse-go/internal/core"
	"ginapse-go/internal/sched"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

func newTestCore(t *testing.T) *core.GinapseCore {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"), store.SchemaSQL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.EnsureProdSchema(); err != nil {
		t.Fatalf("EnsureProdSchema: %v", err)
	}
	if err := st.EnsureSessionExt(); err != nil {
		t.Fatalf("EnsureSessionExt: %v", err)
	}
	return core.NewGinapseCore(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{}, sched.NewAsync())
}

// newServer — core with a prod-wired store; token auth is applied per-request
// in do() (no listener/signals in tests).
func newServer(t *testing.T) *core.GinapseCore {
	return newTestCore(t)
}

// do — runs a request through auth + handleRest. serverToken guards the
// handler (server side); reqToken is the Authorization header sent by the
// client ("" → no header).
func do(t *testing.T, c *core.GinapseCore, serverToken, reqToken, method, path, body string) (*http.Response, string) {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := tokenAuth(serverToken)(r); err != nil {
			err.write(w)
			return
		}
		handleRest(w, r, c)
	})
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if reqToken != "" {
		req.Header.Set("Authorization", "Bearer "+reqToken)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	res := rec.Result()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func TestTokenAuthEnforced(t *testing.T) {
	c := newServer(t)
	// Missing token (no Authorization header at all) → 401 + envelope.
	req := httptest.NewRequest(http.MethodPost, "/api/save", strings.NewReader(`{"title":"x"}`))
	rec := httptest.NewRecorder()
	http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := tokenAuth("secret")(r); err != nil {
			err.write(w)
			return
		}
		handleRest(w, r, c)
	}).ServeHTTP(rec, req)
	res := rec.Result()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	var env map[string]any
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("envelope not JSON: %s", body)
	}
	e, ok := env["error"].(map[string]any)
	if !ok {
		t.Fatalf("envelope shape: %s", body)
	}
	if e["code"] != "unauthorized" || e["message"] != "Invalid or missing token" {
		t.Fatalf("envelope fields: %v", e)
	}
	if _, ok := e["requestId"].(string); !ok {
		t.Fatalf("requestId missing: %v", e)
	}
	if _, ok := e["ts"].(float64); !ok {
		t.Fatalf("ts missing: %v", e)
	}
	// Wrong token → 401.
	res, _ = do(t, c, "secret", "wrong-token", "POST", "/api/save", `{"title":"x"}`)
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status %d", res.StatusCode)
	}
	// Dev mode (empty token) → open.
	c2 := newTestCore(t)
	res, _ = do(t, c2, "", "", "GET", "/api/stats", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("dev mode status %d", res.StatusCode)
	}
}

// Constant-time compare must accept tokens of any content (SHA-256 digest
// comparison has no length leak).
func TestTokenAuthDigestEquality(t *testing.T) {
	c := newServer(t)
	res, _ := do(t, c, "a-very-long-secret-token-42", "a-very-long-secret-token-42", "GET", "/api/stats", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("valid token rejected: %d", res.StatusCode)
	}
	res, _ = do(t, c, "a-very-long-secret-token-42", "short", "GET", "/api/stats", "")
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("short wrong token accepted: %d", res.StatusCode)
	}
}

func TestMalformedBody500(t *testing.T) {
	c := newServer(t)
	res, body := do(t, c, "", "", "POST", "/api/save", `{not-json`)
	if res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	if !strings.Contains(body, `"error"`) {
		t.Fatalf("body %s", body)
	}
}

func TestUnknownEndpoint404(t *testing.T) {
	c := newServer(t)
	res, body := do(t, c, "", "", "POST", "/api/frobnicate", `{}`)
	if res.StatusCode != http.StatusNotFound || !strings.Contains(body, "Unknown endpoint") {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
}

func TestSaveSearchRoundtrip(t *testing.T) {
	c := newServer(t)
	res, body := do(t, c, "", "", "POST", "/api/save",
		`{"title":"cookies","type":"decision","content":"cookies rotate 24h","project":"p","session_id":"s"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("save status %d body %s", res.StatusCode, body)
	}
	var saved struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil || saved.Status != "saved" {
		t.Fatalf("save body %s err %v", body, err)
	}
	// expand_episode default true → Episode object with an anchor (TS shape).
	res, body = do(t, c, "", "", "POST", "/api/search", `{"query":"cookies","project":"p"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("search status %d", res.StatusCode)
	}
	var ep map[string]any
	if err := json.Unmarshal([]byte(body), &ep); err != nil {
		t.Fatalf("search body: %s", body)
	}
	anchor, ok := ep["anchor"].(map[string]any)
	if !ok || anchor["content"] != "cookies rotate 24h" {
		t.Fatalf("episode anchor: %s", body)
	}
}

func TestObservationsNotFound(t *testing.T) {
	c := newServer(t)
	res, _ := do(t, c, "", "", "GET", "/api/observations/nope", "")
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", res.StatusCode)
	}
}

func TestKeepAliveExtensionRoute(t *testing.T) {
	c := newServer(t)
	// Unknown → null.
	_, body := do(t, c, "", "", "POST", "/api/sessions/keep-alive", `{"session_id":"ghost"}`)
	if body != "null" {
		t.Fatalf("unknown session body %s", body)
	}
	// Real session via the public route → {expires_at ≈ now+30min}.
	_, sbody := do(t, c, "", "", "POST", "/api/sessions/start", `{"project":"p"}`)
	var started struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(sbody), &started); err != nil || started.SessionID == "" {
		t.Fatalf("session start: %s", sbody)
	}
	before := time.Now().UnixMilli()
	_, body = do(t, c, "", "", "POST", "/api/sessions/keep-alive", `{"session_id":"`+started.SessionID+`"}`)
	var res struct {
		ExpiresAt int64 `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("body %s", body)
	}
	after := time.Now().UnixMilli()
	if res.ExpiresAt < before+core.SessionKeepAliveTTL || res.ExpiresAt > after+core.SessionKeepAliveTTL {
		t.Fatalf("expires_at %d not in range", res.ExpiresAt)
	}
}

// POST /api/suggest-topic-key — {topic_key} (hono/rest.ts:125).
func TestSuggestTopicKeyRoute(t *testing.T) {
	c := newServer(t)
	res, body := do(t, c, "", "", "POST", "/api/suggest-topic-key",
		`{"type":"learning","title":"Redis eviction policy"}`)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	var out struct {
		TopicKey string `json:"topic_key"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.TopicKey == "" {
		t.Fatalf("body %s err %v", body, err)
	}
}

// POST /api/compact — Go extension: nil (JSON null) when below threshold.
func TestCompactExtensionRoute(t *testing.T) {
	c := newServer(t)
	// Below threshold → null (TS maybeCompact returns null too).
	res, body := do(t, c, "", "", "POST", "/api/compact", `{"project":"empty-proj"}`)
	if res.StatusCode != http.StatusOK || body != "null" {
		t.Fatalf("below-threshold must be null: %d %s", res.StatusCode, body)
	}
}

func TestDecayExtensionRoute(t *testing.T) {
	c := newServer(t)
	res, body := do(t, c, "", "", "POST", "/api/decay", "")
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", res.StatusCode, body)
	}
	var out struct {
		Updated  int64 `json:"updated"`
		Archived int64 `json:"archived"`
		Skipped  int64 `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("body %s", body)
	}
}

func TestCORSPreflight(t *testing.T) {
	// cors() wraps the mux — exercise it directly.
	h := cors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	req := httptest.NewRequest(http.MethodOptions, "/api/save", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status %d", rec.Code)
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("cors headers: %v", rec.Header())
	}
}

// A panic inside a handler must become a 500 error envelope, not a crashed
// process (TS parity: an uncaught throw is per-request).
func TestCorsRecoversPanic(t *testing.T) {
	h := cors(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("kaboom")
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/stats", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}
	var env map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("not JSON: %s", rec.Body.String())
	}
	e, ok := env["error"].(map[string]any)
	if !ok || e["code"] != "internal" {
		t.Fatalf("envelope: %v", env)
	}
}
