//go:build unix

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// K4: an embedding GGUF is launched with --embeddings and serves all three
// embedding endpoints with no configuration.
func TestE2E_EmbeddingModelWorksWithoutConfig(t *testing.T) {
	e := newEnv(t, setup{arch: "nomic-bert"})
	for _, tc := range []struct {
		path string
		body map[string]any
		want string
	}{
		{"/v1/embeddings", map[string]any{"model": e.model, "input": "hello"}, "0.25"},
		{"/api/embed", map[string]any{"model": e.model, "input": "hello"}, "0.25"},
		{"/api/embeddings", map[string]any{"model": e.model, "prompt": "hello"}, "0.25"},
	} {
		code, body := e.post(tc.path, tc.body)
		if code != http.StatusOK || !strings.Contains(body, tc.want) {
			t.Fatalf("%s: status %d: %s", tc.path, code, body)
		}
	}
	launches, _ := os.ReadFile(filepath.Join(e.ctl, "launches"))
	for _, l := range strings.Split(strings.TrimSpace(string(launches)), "\n") {
		if !strings.Contains(l, "--embeddings") {
			t.Fatalf("launch without --embeddings: %q", l)
		}
	}
}

// A chat model is not launched with --embeddings and the embedding endpoints
// say how to enable them instead of passing a bare upstream 501 through.
func TestE2E_ChatModelEmbeddingsExplainHowToEnable(t *testing.T) {
	e := newEnv(t, setup{})
	for _, path := range []string{"/v1/embeddings", "/api/embed", "/api/embeddings"} {
		code, body := e.post(path, map[string]any{"model": e.model, "input": "x", "prompt": "x"})
		if code != http.StatusBadRequest || !strings.Contains(body, "--embeddings") {
			t.Fatalf("%s: want 400 with a hint, got %d: %s", path, code, body)
		}
	}
	e.mustChat()
	launches, _ := os.ReadFile(filepath.Join(e.ctl, "launches"))
	if strings.Contains(string(launches), "--embeddings") {
		t.Fatalf("chat model launched with --embeddings: %s", launches)
	}
}
