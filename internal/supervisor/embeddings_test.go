package supervisor_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/host"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/supervisor"
)

func postJSON(sup *supervisor.Supervisor, path, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	sup.Handler().ServeHTTP(rr, httptest.NewRequest("POST", path, bytes.NewReader([]byte(body))))
	return rr
}

func TestEmbeddings_EmbeddingModelLaunchedWithFlag(t *testing.T) {
	dir := t.TempDir()
	writeTestGGUF(t, dir, "mini.gguf", "bert", "Q4_K_M")
	fh := host.NewFakeHost()
	sup, err := supervisor.NewWithOpts(fh, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Close() })

	for _, p := range []string{"/v1/embeddings", "/api/embed", "/api/embeddings"} {
		if rr := postJSON(sup, p, `{"model":"mini","input":"hi","prompt":"hi"}`); rr.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", p, rr.Code, rr.Body.String())
		}
	}
	for _, argv := range fh.Launches() {
		if !slices.Contains(argv, "--embeddings") {
			t.Fatalf("launch without --embeddings: %v", argv)
		}
	}
}

func TestEmbeddings_UserArgvWinsAndIsNotDuplicated(t *testing.T) {
	dir := t.TempDir()
	writeTestGGUF(t, dir, "mini.gguf", "bert", "Q4_K_M")
	cfg := writeTestConfig(t, dir, "config.json", `{"models":{"mini:q4_k_m":{"argv":["--embeddings","--pooling","cls"]}}}`)
	fh := host.NewFakeHost()
	sup, err := supervisor.NewWithOpts(fh, []string{dir}, supervisor.WithConfigFile(cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Close() })
	if rr := postJSON(sup, "/v1/embeddings", `{"model":"mini","input":"hi"}`); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	for _, argv := range fh.Launches() {
		n := 0
		for _, a := range argv {
			if a == "--embeddings" {
				n++
			}
		}
		if n != 1 || !slices.Contains(argv, "cls") {
			t.Fatalf("want exactly the user's --embeddings and pooling, got %v", argv)
		}
	}
}

func TestEmbeddings_ChatModelRefusedWithHintAndNotLaunched(t *testing.T) {
	dir := t.TempDir()
	writeTestGGUF(t, dir, "chat.gguf", "llama", "Q4_K_M")
	fh := host.NewFakeHost()
	sup, err := supervisor.NewWithOpts(fh, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Close() })
	for _, p := range []string{"/v1/embeddings", "/api/embed", "/api/embeddings"} {
		rr := postJSON(sup, p, `{"model":"chat","input":"hi","prompt":"hi"}`)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "--embeddings") {
			t.Fatalf("%s: want 400 with hint, got %d %s", p, rr.Code, rr.Body.String())
		}
	}
	if n := len(fh.Launches()); n != 0 {
		t.Fatalf("a refused request launched %d instances", n)
	}
}

func TestEmbeddings_ChatModelWithArgvOptInIsAllowed(t *testing.T) {
	dir := t.TempDir()
	writeTestGGUF(t, dir, "chat.gguf", "llama", "Q4_K_M")
	cfg := writeTestConfig(t, dir, "config.json", `{"models":{"chat:q4_k_m":{"argv":["--embeddings"]}}}`)
	sup, err := supervisor.NewWithOpts(host.NewFakeHost(), []string{dir}, supervisor.WithConfigFile(cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Close() })
	if rr := postJSON(sup, "/v1/embeddings", `{"model":"chat","input":"hi"}`); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
}
