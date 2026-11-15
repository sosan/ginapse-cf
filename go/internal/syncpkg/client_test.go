// Client HTTP tests — push/pull against a fake cloud peer (httptest),
// verifying the wire contract: POST {url}/sync/push with bearer token,
// GET {url}/sync/pull?since=, SyncChunk/SyncResult JSON shapes.
package syncpkg

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"ginapse-go/internal/core"
	"ginapse-go/internal/store"
	"ginapse-go/internal/stub"
)

// fakeCloud — minimal TS-cloud stand-in: records the last push chunk and
// serves a pull chunk on demand.
type fakeCloud struct {
	server    *httptest.Server
	lastPush  core.SyncChunk
	pushCount atomic.Int64
	pullChunk atomic.Pointer[core.SyncChunk]
}

func newFakeCloud(t *testing.T) *fakeCloud {
	fc := &fakeCloud{}
	mux := http.NewServeMux()
	mux.HandleFunc("/sync/push", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var chunk core.SyncChunk
		if err := json.NewDecoder(r.Body).Decode(&chunk); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fc.lastPush = chunk
		fc.pushCount.Add(1)
		_ = json.NewEncoder(w).Encode(core.SyncResult{Imported: int64(len(chunk.Observations))})
	})
	mux.HandleFunc("/sync/pull", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if chunk := fc.pullChunk.Load(); chunk != nil {
			_ = json.NewEncoder(w).Encode(chunk)
			return
		}
		_ = json.NewEncoder(w).Encode(core.SyncChunk{
			Observations: []core.Observation{},
			Relations:    []core.Relation{},
			DecayState:   []core.DecayStateEntry{},
			Vectors:      []core.VectorSyncEntry{},
		})
	})
	fc.server = httptest.NewServer(mux)
	t.Cleanup(fc.server.Close)
	return fc
}

func newClientNode(t *testing.T, fc *fakeCloud) (*Syncable, *Client) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "cli.db"), store.SchemaSQL)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	sy, err := NewSyncable(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{})
	if err != nil {
		t.Fatal(err)
	}
	return sy, NewClient(fc.server.URL, "test-token", sy, core.VectorSyncReEmbed)
}

func TestClientPushRoundtrip(t *testing.T) {
	fc := newFakeCloud(t)
	sy, client := newClientNode(t, fc)

	saveObs(t, sy, "obs_p1", "title", "content", 1000)
	res, err := client.Push()
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 1 {
		t.Fatalf("push result: %+v", res)
	}
	if fc.lastPush.Manifest.NodeID != sy.nodeID {
		t.Fatalf("chunk manifest node_id: %q", fc.lastPush.Manifest.NodeID)
	}
	if len(fc.lastPush.Observations) != 1 || fc.lastPush.Observations[0].ID != "obs_p1" {
		t.Fatalf("pushed observations: %+v", fc.lastPush.Observations)
	}
	if fc.lastPush.Strategy != core.VectorSyncReEmbed {
		t.Fatalf("strategy on wire: %s", fc.lastPush.Strategy)
	}
}

func TestClientPullRoundtrip(t *testing.T) {
	fc := newFakeCloud(t)
	sy, client := newClientNode(t, fc)

	remote := core.Observation{
		ID: "obs_cloud", Title: "from cloud", Type: "learning", Content: "cloud content",
		Scope: "project", Project: "p", SessionID: "s", Privacy: "public",
		ContentHash: core.HashObservation("from cloud", "learning", "cloud content", "project"),
		Strength:    1.0, CreatedAt: 500, UpdatedAt: 500,
	}
	chunk := &core.SyncChunk{
		Manifest:     core.SyncManifest{NodeID: "cloud-node"},
		Observations: []core.Observation{remote},
		Relations:    []core.Relation{},
		DecayState:   []core.DecayStateEntry{},
		Vectors:      []core.VectorSyncEntry{},
		Strategy:     core.VectorSyncReEmbed,
	}
	fc.pullChunk.Store(chunk)

	res, err := client.Pull()
	if err != nil {
		t.Fatal(err)
	}
	if res.Imported != 1 {
		t.Fatalf("pull result: %+v", res)
	}
	got, ok, err := sy.store.GetByID("obs_cloud")
	if err != nil || !ok || got.Title != "from cloud" {
		t.Fatalf("pulled obs: ok=%v err=%v", ok, err)
	}
}

func TestClientBidirectional(t *testing.T) {
	fc := newFakeCloud(t)
	sy, client := newClientNode(t, fc)
	saveObs(t, sy, "obs_bi", "t", "c", 1000)

	pushed, pulled, err := client.Bidirectional()
	if err != nil {
		t.Fatal(err)
	}
	if pushed.Imported != 1 || pulled.Imported != 0 {
		t.Fatalf("bidirectional: push=%+v pull=%+v", pushed, pulled)
	}
	if fc.pushCount.Load() != 1 {
		t.Fatalf("push count: %d", fc.pushCount.Load())
	}
}

func TestClientUnauthorized(t *testing.T) {
	fc := newFakeCloud(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "cli2.db"), store.SchemaSQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sy, err := NewSyncable(st, stub.NewStubVectorStore(), stub.DeterministicEmbedder{})
	if err != nil {
		t.Fatal(err)
	}
	client := NewClient(fc.server.URL, "wrong-token", sy, core.VectorSyncReEmbed)
	if _, err := client.Push(); err == nil {
		t.Fatal("wrong token must fail push")
	}
}

func TestClientStatus(t *testing.T) {
	fc := newFakeCloud(t)
	_, client := newClientNode(t, fc)
	// The fake cloud has no /sync/manifest → 404 → error (expected shape).
	if _, err := client.Status(); err == nil {
		t.Fatal("missing manifest endpoint must error")
	}
}
