//go:build unix

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// K2: real llama.cpp out-of-memory stderr makes tuning step down instead of
// aborting with "non-memory error".
func TestE2E_OutOfMemoryStepsDownDuringTuning(t *testing.T) {
	e := newEnv(t, setup{nlayers: 8})
	e.setCtl("oom_ngl_above", "3")
	code, body := e.chat()
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	launches, _ := os.ReadFile(filepath.Join(e.ctl, "launches"))
	last := strings.Split(strings.TrimSpace(string(launches)), "\n")
	final := last[len(last)-1]
	if !strings.Contains(final, "-ngl 3 ") {
		t.Fatalf("want the final launch to settle on -ngl 3, got %q", final)
	}
	if len(e.alivePids()) != 1 {
		t.Fatalf("want one live instance, got %v", e.alivePids())
	}
}

func TestE2E_NonMemoryFailureIsNotTreatedAsOOM(t *testing.T) {
	e := newEnv(t, setup{nlayers: 8})
	e.setCtl("oom_ngl_above", "-1")
	e.setCtl("oom_msg", "main: error: couldn't bind HTTP server socket\n")
	code, body := e.chat()
	if code != http.StatusInternalServerError || !strings.Contains(body, "non-memory error") {
		t.Fatalf("want 500 non-memory error, got %d: %s", code, body)
	}
	if !strings.Contains(body, "couldn't bind") {
		t.Logf("note: stderr tail not in error: %s", body)
	}
}

func TestE2E_UnservableModelReportsOutOfMemory(t *testing.T) {
	e := newEnv(t, setup{nlayers: 4})
	e.setCtl("oom_ngl_above", "-1") // everything fails
	code, body := e.chat()
	if code != http.StatusInternalServerError || !strings.Contains(body, "exceeds available memory") {
		t.Fatalf("want 500 unservable, got %d: %s", code, body)
	}
}

func finalLaunch(t *testing.T, e *env) string {
	t.Helper()
	launches, _ := os.ReadFile(filepath.Join(e.ctl, "launches"))
	lines := strings.Split(strings.TrimSpace(string(launches)), "\n")
	return lines[len(lines)-1]
}

// Tuning must not accept a configuration that passes /health but dies on its
// first real request: it steps down to a smaller context instead.
func TestE2E_TuningProvesConfigWithARealRequest(t *testing.T) {
	e := newEnv(t, setup{nlayers: 4})
	e.setCtl("crash_ctx_above", "1500")
	code, body := e.chat()
	if code != http.StatusOK {
		t.Fatalf("first request after tuning: status %d: %s", code, body)
	}
	if final := finalLaunch(t, e); !strings.Contains(final, "-c 1024 ") {
		t.Fatalf("want tuning to settle on -c 1024, got %q", final)
	}
	if live := e.alivePids(); len(live) != 1 {
		t.Fatalf("want one live instance, got %v", live)
	}
}

func TestE2E_TuningProofUsesEmbeddingForEmbeddingModels(t *testing.T) {
	e := newEnv(t, setup{nlayers: 4, arch: "bert"})
	e.setCtl("crash_ctx_above", "1500")
	code, body := e.post("/v1/embeddings", map[string]any{"model": e.model, "input": "x"})
	if code != http.StatusOK || !strings.Contains(body, "0.25") {
		t.Fatalf("status %d: %s", code, body)
	}
	if final := finalLaunch(t, e); !strings.Contains(final, "-c 1024 ") {
		t.Fatalf("want -c 1024, got %q", final)
	}
}
