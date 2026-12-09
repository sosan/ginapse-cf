// jev.go — JevDecisionEngine: opt-in cloud adapter (TypeSafe AI).
//
// Guardrails (hard, not optional):
//  1. NEVER sends observations with privacy `session` or `redacted` outside
//     the binary — Decide rejects the whole call if any candidate carries
//     one of those tiers.
//  2. Selected only via GINAPSE_DECISIONS=jev (+ GINAPSE_JEV_URL); default is
//     always the local heuristic.
//  3. Early access: only reachable through the explicit `decide` surface,
//     never the critical path.
package decision

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// JevDecisionEngine — HTTP adapter for a /v1/decide-compatible decision
// endpoint (TypeSafe AI System One "jev" by default; any service exposing the
// same contract works via GINAPSE_DECISIONS=http + GINAPSE_DECIDE_URL).
type JevDecisionEngine struct {
	URL    string // e.g. https://api.typesafe.ai
	APIKey string
	Client *http.Client
	// Name overrides the reported engine name ("jev" default, "http" for the
	// generic endpoint); Path overrides the endpoint path ("/v1/decide").
	EngineName string
	Path       string
}

func (j *JevDecisionEngine) Name() string {
	if j.EngineName != "" {
		return j.EngineName
	}
	return "jev"
}

func (j *JevDecisionEngine) client() *http.Client {
	if j.Client != nil {
		return j.Client
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Decide — guardrail 1 first: reject session/redacted candidates before any
// network call. Then POST {url}/v1/decide with bearer auth.
func (j *JevDecisionEngine) Decide(in Input) (Decision, error) {
	for _, c := range in.Candidates {
		if c.Privacy == "session" || c.Privacy == "redacted" {
			return Decision{}, fmt.Errorf(
				"guardrail: refusing to send candidate %q with privacy %q outside the binary", c.ID, c.Privacy)
		}
	}
	if j.URL == "" {
		return Decision{}, fmt.Errorf("jev engine selected but GINAPSE_JEV_URL is empty")
	}

	body, err := json.Marshal(in)
	if err != nil {
		return Decision{}, err
	}
	path := j.Path
	if path == "" {
		path = "/v1/decide"
	}
	req, err := http.NewRequest(http.MethodPost, j.URL+path, bytes.NewReader(body))
	if err != nil {
		return Decision{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if j.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+j.APIKey)
	}
	resp, err := j.client().Do(req)
	if err != nil {
		return Decision{}, fmt.Errorf("jev call: %w", err)
	}
	defer resp.Body.Close()
	// Bound the response body (64MB, same policy as syncpkg).
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return Decision{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Decision{}, fmt.Errorf("jev HTTP %s: %s", resp.Status, string(raw[:min(len(raw), 256)]))
	}
	var d Decision
	if err := json.Unmarshal(raw, &d); err != nil {
		return Decision{}, fmt.Errorf("jev decode: %w", err)
	}
	d.Engine = j.Name()
	return d, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// NewFromEnv — build the engine selected by GINAPSE_DECISIONS (default
// heuristic). "jev" = TypeSafe AI (GINAPSE_JEV_URL, GINAPSE_JEV_KEY optional).
// "http" = any /v1/decide-compatible endpoint: GINAPSE_DECIDE_URL,
// GINAPSE_DECIDE_KEY optional, GINAPSE_DECIDE_PATH optional (default
// /v1/decide) — e.g. Jev reached through a gateway, or a self-hosted service
// exposing the same contract.
func NewFromEnv() Engine {
	switch getenv("GINAPSE_DECISIONS") {
	case "jev":
		return &JevDecisionEngine{URL: getenv("GINAPSE_JEV_URL"), APIKey: getenv("GINAPSE_JEV_KEY")}
	case "http":
		return &JevDecisionEngine{
			URL:        getenv("GINAPSE_DECIDE_URL"),
			APIKey:     getenv("GINAPSE_DECIDE_KEY"),
			EngineName: "http",
			Path:       getenv("GINAPSE_DECIDE_PATH"),
		}
	default:
		return HeuristicDecisionEngine{}
	}
}

// getenv — indirection so tests can stub the environment.
var getenv = func(key string) string { return envLookup(key) }

func envLookup(key string) string { return os.Getenv(key) }
