package vector

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"ginapse-go/internal/core"
)

// Reference values produced by src/adapters/self-hosted/QdrantStore.ts hashId.
func TestQdrantPointIDMatchesTS(t *testing.T) {
	cases := map[string]uint64{
		"obs_abc123":                           1531280721,
		"a":                                    97,
		"0f9c2d7e-1b2a-4c3d-8e9f-0a1b2c3d4e5f": 428391284,
		"":                                     0,
		"ñandú-emoji-🚀":                        1581526019,
	}
	for id, want := range cases {
		if got := qdrantPointID(id); got != want {
			t.Errorf("qdrantPointID(%q) = %d, want %d", id, got, want)
		}
	}
}

type qdrantRecorder struct {
	mu          sync.Mutex
	collections map[string]bool
	created     map[string]map[string]any
	upserts     map[string][]map[string]any
	deletes     map[string][]any
	searches    []map[string]any
	failUpsert  bool
}

func newQdrantServer(t *testing.T, rec *qdrantRecorder) *httptest.Server {
	t.Helper()
	if rec.collections == nil {
		rec.collections = map[string]bool{}
		rec.created = map[string]map[string]any{}
		rec.upserts = map[string][]map[string]any{}
		rec.deletes = map[string][]any{}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		path := strings.TrimPrefix(r.URL.Path, "/")
		parts := strings.Split(path, "/")

		switch {
		case len(parts) == 1 && parts[0] == "collections" && r.Method == http.MethodGet:
			writeJSON(w, map[string]any{"result": map[string]any{"collections": []any{}}})
		case len(parts) == 2 && parts[0] == "collections":
			name := parts[1]
			switch r.Method {
			case http.MethodGet:
				if !rec.collections[name] {
					w.WriteHeader(http.StatusNotFound)
					writeJSON(w, map[string]any{"status": map[string]any{"error": "not found"}})
					return
				}
				writeJSON(w, map[string]any{"result": map[string]any{}})
			case http.MethodPut:
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				rec.collections[name] = true
				rec.created[name] = body
				writeJSON(w, map[string]any{"result": true})
			}
		case len(parts) == 3 && parts[0] == "collections" && parts[2] == "points" && r.Method == http.MethodPut:
			if rec.failUpsert {
				w.WriteHeader(http.StatusBadRequest)
				writeJSON(w, map[string]any{"status": map[string]any{"error": "bad request"}})
				return
			}
			var body struct {
				Points []map[string]any `json:"points"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			rec.upserts[parts[1]] = append(rec.upserts[parts[1]], body.Points...)
			writeJSON(w, map[string]any{"result": map[string]any{"status": "completed"}})
		case len(parts) == 4 && parts[0] == "collections" && parts[3] == "search":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			rec.searches = append(rec.searches, body)
			writeJSON(w, map[string]any{"result": []any{
				map[string]any{"id": 1, "score": 0.91, "payload": map[string]any{"obs_id": "obs-a", "level": "root"}},
				map[string]any{"id": 2, "score": 0.72, "payload": map[string]any{"obs_id": "obs-b", "level": "root"}},
				map[string]any{"id": 3, "score": 0.5, "payload": map[string]any{"level": "root"}},
			}})
		case len(parts) == 4 && parts[0] == "collections" && parts[3] == "delete":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			rec.deletes[parts[1]] = append(rec.deletes[parts[1]], body["points"].([]any)...)
			writeJSON(w, map[string]any{"result": map[string]any{"status": "completed"}})
		default:
			w.WriteHeader(http.StatusNotFound)
			writeJSON(w, map[string]any{"status": map[string]any{"error": "unexpected " + r.Method + " " + path}})
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func writeJSON(w http.ResponseWriter, payload any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

func TestQdrantInsertCreatesCollectionsAndUpsertsLevels(t *testing.T) {
	rec := &qdrantRecorder{}
	server := newQdrantServer(t, rec)
	q, err := OpenQdrant(QdrantConfig{URL: server.URL, Dims: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	embeddings := core.EmbeddingMap{
		Root: []float64{0.1, 0.2, 0.3}, Wing: []float64{0.4, 0.5, 0.6},
		Room: []float64{0.7, 0.8, 0.9}, Drawer: nil,
	}
	if err := q.Insert("obs_abc123", embeddings); err != nil {
		t.Fatal(err)
	}
	for _, level := range qdrantLevels {
		collection := "ginapse_" + level
		intent, ok := rec.created[collection]
		if !ok {
			t.Fatalf("collection %s was not created", collection)
		}
		vectors := intent["vectors"].(map[string]any)
		if vectors["size"] != float64(3) || vectors["distance"] != "Cosine" {
			t.Fatalf("collection %s created with %#v", collection, vectors)
		}
	}
	if len(rec.upserts["ginapse_drawer"]) != 0 {
		t.Fatalf("empty drawer vector should be skipped, got %d points", len(rec.upserts["ginapse_drawer"]))
	}
	for _, level := range []string{"root", "wing", "room"} {
		points := rec.upserts["ginapse_"+level]
		if len(points) != 1 {
			t.Fatalf("%s upserts = %d, want 1", level, len(points))
		}
		payload := points[0]["payload"].(map[string]any)
		if payload["obs_id"] != "obs_abc123" || payload["level"] != level {
			t.Fatalf("%s payload = %#v", level, payload)
		}
		if points[0]["id"] != float64(1531280721) {
			t.Fatalf("%s point id = %#v", level, points[0]["id"])
		}
	}
}

func TestQdrantInsertRejectsWrongDims(t *testing.T) {
	rec := &qdrantRecorder{}
	server := newQdrantServer(t, rec)
	q, err := OpenQdrant(QdrantConfig{URL: server.URL, Dims: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	err = q.Insert("obs-1", core.EmbeddingMap{Root: []float64{1, 2, 3}})
	if err == nil || !strings.Contains(err.Error(), "dimensions") {
		t.Fatalf("Insert error = %v, want dimensions mismatch", err)
	}
}

func TestQdrantQueryMapsPayloadAndThreshold(t *testing.T) {
	rec := &qdrantRecorder{}
	server := newQdrantServer(t, rec)
	q, err := OpenQdrant(QdrantConfig{URL: server.URL, Dims: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	matches, err := q.Query([]float64{0.1, 0.2, 0.3}, "root", 2, 0.6, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 || matches[0].ID != "obs-a" || matches[0].Score != 0.91 || matches[1].ID != "obs-b" {
		t.Fatalf("matches = %+v", matches)
	}
	body := rec.searches[0]
	if body["limit"] != float64(2) || body["score_threshold"] != 0.6 || body["with_payload"] != true || body["with_vector"] != false {
		t.Fatalf("search body = %#v", body)
	}
}

func TestQdrantQuerySkipsDimsMismatchAndUnknownLevel(t *testing.T) {
	rec := &qdrantRecorder{}
	server := newQdrantServer(t, rec)
	q, err := OpenQdrant(QdrantConfig{URL: server.URL, Dims: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	if matches, err := q.Query([]float64{1, 2}, "root", 5, 0, false); err != nil || len(matches) != 0 {
		t.Fatalf("dims mismatch = %+v, %v", matches, err)
	}
	if matches, err := q.Query([]float64{1, 2, 3}, "attic", 5, 0, false); err != nil || len(matches) != 0 {
		t.Fatalf("unknown level = %+v, %v", matches, err)
	}
	if len(rec.searches) != 0 {
		t.Fatalf("no search request should reach qdrant, got %d", len(rec.searches))
	}
}

func TestQdrantDeleteHashesIDsAcrossLevels(t *testing.T) {
	rec := &qdrantRecorder{}
	server := newQdrantServer(t, rec)
	q, err := OpenQdrant(QdrantConfig{URL: server.URL, Dims: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	if err := q.Delete([]string{"a", "obs_abc123"}); err != nil {
		t.Fatal(err)
	}
	for _, level := range qdrantLevels {
		points := rec.deletes["ginapse_"+level]
		if len(points) != 2 || points[0] != float64(97) || points[1] != float64(1531280721) {
			t.Fatalf("%s delete points = %#v", level, points)
		}
	}
}

func TestQdrantUpsertErrorIsPropagated(t *testing.T) {
	rec := &qdrantRecorder{failUpsert: true}
	server := newQdrantServer(t, rec)
	q, err := OpenQdrant(QdrantConfig{URL: server.URL, Dims: 3})
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	err = q.Insert("obs-1", core.EmbeddingMap{Root: []float64{1, 2, 3}})
	if err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("Insert error = %v, want HTTP 400", err)
	}
}

func TestOpenQdrantRequiresDimsAndReachableServer(t *testing.T) {
	if _, err := OpenQdrant(QdrantConfig{URL: "http://127.0.0.1:6333", Dims: 0}); err == nil {
		t.Fatal("OpenQdrant accepted dims=0")
	}
	if _, err := OpenQdrant(QdrantConfig{URL: "ftp://example.com", Dims: 3}); err == nil {
		t.Fatal("OpenQdrant accepted non-http URL")
	}
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"status":{"error":"boom"}}`)
	}))
	defer dead.Close()
	if _, err := OpenQdrant(QdrantConfig{URL: dead.URL, Dims: 3}); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("OpenQdrant error = %v, want HTTP 500", err)
	}
}
