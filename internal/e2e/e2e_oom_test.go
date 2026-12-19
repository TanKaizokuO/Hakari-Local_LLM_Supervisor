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
