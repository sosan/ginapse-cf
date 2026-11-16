package syncpkg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"ginapse-go/internal/core"
)

// Client — TS SyncClient: push/pull against a cloud peer. Endpoints follow
// the TS contract verbatim: POST {url}/sync/push, GET {url}/sync/pull?since=
// (the base URL carries its own prefix, e.g. https://…/api).
type Client struct {
	ServerURL string
	Token     string
	Local     *Syncable
	Strategy  core.VectorSyncStrategy
	// HTTP — injectable for tests; http.Client{Timeout: 60s} by default
	// (TS fetch has no timeout; a hung sync must not hang the CLI forever).
	HTTP *http.Client
}

func NewClient(serverURL, token string, local *Syncable, strategy core.VectorSyncStrategy) *Client {
	return &Client{
		ServerURL: serverURL,
		Token:     token,
		Local:     local,
		Strategy:  strategy,
		HTTP:      &http.Client{Timeout: 60 * time.Second},
	}
}

// maxRespBody — bound on any peer response we decode (chunks can carry up
// to 5000 observations; 64MB is generous). Prevents a hostile/misbehaving
// peer from exhausting memory.
const maxRespBody = 64 << 20

func limitedBody(r io.Reader) io.Reader { return io.LimitReader(r, maxRespBody) }

// Push — local → cloud (TS SyncClient.push).
func (c *Client) Push() (core.SyncResult, error) {
	manifest, err := c.Local.Manifest()
	if err != nil {
		return core.SyncResult{}, err
	}
	chunk, err := c.Local.ExportChunk(manifest.LastSyncAt, c.Strategy)
	if err != nil {
		return core.SyncResult{}, err
	}
	body, err := json.Marshal(chunk)
	if err != nil {
		return core.SyncResult{}, err
	}
	resp, err := c.post("/sync/push", body)
	if err != nil {
		return core.SyncResult{}, err
	}
	defer resp.Body.Close()
	return decodeResult(resp)
}

// Pull — cloud → local (TS SyncClient.pull).
func (c *Client) Pull() (core.SyncResult, error) {
	manifest, err := c.Local.Manifest()
	if err != nil {
		return core.SyncResult{}, err
	}
	req, err := http.NewRequest(http.MethodGet, c.ServerURL+"/sync/pull?since="+strconv.FormatInt(manifest.LastSyncAt, 10), nil)
	if err != nil {
		return core.SyncResult{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return core.SyncResult{}, fmt.Errorf("sync pull: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return core.SyncResult{}, fmt.Errorf("sync pull failed: %s", resp.Status)
	}
	var chunk core.SyncChunk
	if err := json.NewDecoder(limitedBody(resp.Body)).Decode(&chunk); err != nil {
		return core.SyncResult{}, fmt.Errorf("sync pull decode: %w", err)
	}
	return c.Local.ImportChunk(&chunk)
}

// Bidirectional — TS bidirectional (TS runs push and pull concurrently with
// Promise.all; sequential here keeps ImportChunk/Push from racing on the
// same SQLite file — the results are order-independent).
func (c *Client) Bidirectional() (pushed, pulled core.SyncResult, err error) {
	pushed, err = c.Push()
	if err != nil {
		return pushed, core.SyncResult{}, err
	}
	pulled, err = c.Pull()
	return pushed, pulled, err
}

// Status — TS CLI status: fetch the remote manifest for comparison.
func (c *Client) Status() (core.SyncManifest, error) {
	u := c.ServerURL + "/sync/manifest"
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return core.SyncManifest{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return core.SyncManifest{}, fmt.Errorf("cloud unreachable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return core.SyncManifest{}, fmt.Errorf("cloud manifest fetch failed: %s", resp.Status)
	}
	var remote core.SyncManifest
	if err := json.NewDecoder(limitedBody(resp.Body)).Decode(&remote); err != nil {
		return core.SyncManifest{}, err
	}
	return remote, nil
}

// post — shared bearer POST helper. (http.NewRequest validates the URL.)
func (c *Client) post(path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, c.ServerURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("sync push: %w", err)
	}
	return resp, nil
}

func decodeResult(resp *http.Response) (core.SyncResult, error) {
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return core.SyncResult{}, fmt.Errorf("sync failed: %s (%s)", resp.Status, bytes.TrimSpace(b))
	}
	var res core.SyncResult
	if err := json.NewDecoder(limitedBody(resp.Body)).Decode(&res); err != nil {
		return core.SyncResult{}, fmt.Errorf("sync decode: %w", err)
	}
	return res, nil
}
