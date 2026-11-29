package embedder

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ginapse-go/internal/core"
)

// teiServer emulates the TEI HTTP API used by the embedder.
func teiServer(t *testing.T, dims int, failEmbed bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/info":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"model_id": "BAAI/bge-base-en-v1.5",
				"version":  "1.5.0",
			})
		case "/embed":
			if failEmbed {
				http.Error(w, "boom", http.StatusInternalServerError)
				return
			}
			var body struct {
				Inputs    []string `json:"inputs"`
				Normalize bool     `json:"normalize"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Normalize {
				http.Error(w, "normalize must be true", http.StatusBadRequest)
				return
			}
			out := make([][]float64, len(body.Inputs))
			for i := range out {
				vec := make([]float64, dims)
				for j := range vec {
					vec[j] = float64(i+1) / float64(dims)
				}
				out[i] = vec
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestTEIEmbedBatchesFourLevels(t *testing.T) {
	server := teiServer(t, 4, false)
	defer server.Close()
	t.Setenv("TEI_URL", server.URL)
	t.Setenv("GINAPSE_TEI_URL", "")
	t.Setenv("TEI_MODEL", "BAAI/bge-small-en-v1.5")
	t.Setenv("TEI_DIMS", "4")

	tei := NewTEI()
	if tei.ModelID() != "tei/BAAI/bge-small-en-v1.5" || tei.Dims() != 4 {
		t.Fatalf("model=%s dims=%d", tei.ModelID(), tei.Dims())
	}
	room, verbatim := "auth", "raw"
	emb, err := tei.Embed(&core.Observation{
		Title: "JWT refresh", Type: "architecture", Project: "demo",
		Scope: "project", Content: "Rotate tokens", Room: &room, TopicKey: &room,
		Verbatim: &verbatim,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(emb.Root) != 4 || len(emb.Wing) != 4 || len(emb.Room) != 4 || len(emb.Drawer) != 4 {
		t.Fatalf("embedding dims: %#v", emb)
	}
	// One batched request: each level gets its own vector index (i+1)/dims.
	if emb.Root[0] == emb.Wing[0] {
		t.Fatalf("all levels share the same vector: %#v", emb)
	}
}

func TestTEIEmbedQuery(t *testing.T) {
	server := teiServer(t, 3, false)
	defer server.Close()
	t.Setenv("TEI_URL", server.URL)
	t.Setenv("TEI_DIMS", "3")

	tei := NewTEI()
	vector, err := tei.EmbedQuery("hello", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(vector) != 3 {
		t.Fatalf("dims = %d", len(vector))
	}
}

func TestTEIHealthCheck(t *testing.T) {
	server := teiServer(t, 3, false)
	defer server.Close()
	t.Setenv("TEI_URL", server.URL)
	t.Setenv("TEI_DIMS", "3")

	tei := NewTEI()
	model, version, err := tei.HealthCheck()
	if err != nil {
		t.Fatal(err)
	}
	if model != "BAAI/bge-base-en-v1.5" || version != "1.5.0" {
		t.Fatalf("model=%s version=%s", model, version)
	}
}

func TestTEIErrorsArePropagated(t *testing.T) {
	server := teiServer(t, 3, true)
	defer server.Close()
	t.Setenv("TEI_URL", server.URL)
	t.Setenv("TEI_DIMS", "3")

	tei := NewTEI()
	if _, err := tei.EmbedQuery("x", nil); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("embed error = %v", err)
	}
}

func TestTEIDimsMismatchIsReported(t *testing.T) {
	server := teiServer(t, 4, false)
	defer server.Close()
	t.Setenv("TEI_URL", server.URL)
	t.Setenv("TEI_DIMS", "8") // server returns 4

	tei := NewTEI()
	_, err := tei.EmbedQuery("x", nil)
	if err == nil || !strings.Contains(err.Error(), "expected 8") {
		t.Fatalf("error = %v", err)
	}
}

func TestTEITextBuilders(t *testing.T) {
	room, topic := "auth", "login"
	obs := &core.Observation{
		Title: "JWT refresh", Type: "architecture", Project: "demo",
		Scope: "project", Content: "Rotate tokens", Room: &room, TopicKey: &topic,
	}
	if root := teiRootText(obs); !strings.Contains(root, "JWT refresh | architecture | demo") {
		t.Fatalf("root = %q", root)
	}
	if wing := teiWingText(obs); wing != "project:demo type:architecture scope:project" {
		t.Fatalf("wing = %q", wing)
	}
	if r := teiRoomText(obs); !strings.HasPrefix(r, "room:auth") {
		t.Fatalf("room = %q", r)
	}
	if drawer := teiDrawerText(obs); drawer != "Rotate tokens" {
		t.Fatalf("drawer = %q", drawer)
	}
}

func TestTEIDefaultsFromEnvironment(t *testing.T) {
	t.Setenv("TEI_URL", "")
	t.Setenv("GINAPSE_TEI_URL", "")
	t.Setenv("TEI_DIMS", "")
	tei := NewTEI()
	if tei.URL != "http://localhost:8080" || tei.Dims() != 768 || tei.ModelID() != "tei/BAAI/bge-base-en-v1.5" {
		t.Fatalf("defaults: url=%s dims=%d model=%s", tei.URL, tei.Dims(), tei.ModelID())
	}
}
