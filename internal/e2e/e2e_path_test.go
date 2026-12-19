//go:build unix

package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// K3: with llama-server absent from PATH, -llama-server (or the environment
// variable) selects the binary, and the startup log says which one is used.
func TestE2E_LlamaServerPathFlagAndEnv(t *testing.T) {
	bin := filepath.Join(binDir, "llama-server")
	noPath := "PATH=/usr/bin:/bin"

	p := startHakariEnv(t, []string{noPath}, "-llama-server", bin)
	p.mustChat()
	if !strings.Contains(p.log.String(), "using llama-server") {
		t.Fatalf("startup log does not name the binary:\n%s", p.log)
	}

	q := startHakariEnv(t, []string{noPath, "HAKARI_LLAMA_SERVER=" + bin})
	q.mustChat()
}

func TestE2E_MissingLlamaServerIsReportedAtStartup(t *testing.T) {
	p := startHakariEnv(t, []string{"PATH=/usr/bin:/bin"})
	if !strings.Contains(p.log.String(), "llama-server not found") {
		t.Fatalf("no clear startup message:\n%s", p.log)
	}
	code, body := p.chat()
	if code == 200 || !strings.Contains(body, "llama-server not found") {
		t.Fatalf("want a clear request error, got %d: %s", code, body)
	}
}
