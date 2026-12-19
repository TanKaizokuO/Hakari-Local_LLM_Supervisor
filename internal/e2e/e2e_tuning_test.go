//go:build unix

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// K1: the very first request on an untuned model must succeed. The final
// instance used to be killed as tune() returned.
func TestE2E_FirstRequestWithTuning(t *testing.T) {
	e := newEnv(t, setup{})
	code, body := e.chat()
	if code != http.StatusOK {
		t.Fatalf("first request after tuning: status %d: %s", code, body)
	}
	if live := e.alivePids(); len(live) != 1 {
		t.Fatalf("want exactly one live llama-server after tuning, got %v (all %v)", live, e.pids())
	}
	cache, err := os.ReadFile(filepath.Join(filepath.Dir(e.ctl), "tuning.json"))
	if err != nil || !strings.Contains(string(cache), e.model) {
		t.Fatalf("tuning cache not written: %v %q", err, cache)
	}
	// A second request reuses the same instance.
	e.mustChat()
	if len(e.pids()) != 1 {
		t.Fatalf("second request relaunched: pids %v", e.pids())
	}
}
