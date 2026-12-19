//go:build unix

package host_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/host"
)

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestResolveLlamaServer(t *testing.T) {
	dir := t.TempDir()
	bin := writeScript(t, dir, "my-llama", "echo hi")

	got, err := host.New(host.WithLlamaServerPath(bin)).ResolveLlamaServer()
	if err != nil || got != bin {
		t.Fatalf("explicit path: got %q, %v", got, err)
	}

	_, err = host.New(host.WithLlamaServerPath(filepath.Join(dir, "nope"))).ResolveLlamaServer()
	if !errors.Is(err, host.ErrLlamaServerNotFound) || !strings.Contains(err.Error(), "HAKARI_LLAMA_SERVER") {
		t.Fatalf("missing explicit path: %v", err)
	}

	t.Setenv("PATH", dir)
	writeScript(t, dir, "llama-server", "echo hi")
	if got, err := host.New().ResolveLlamaServer(); err != nil || got != filepath.Join(dir, "llama-server") {
		t.Fatalf("PATH default: got %q, %v", got, err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := host.New().ResolveLlamaServer(); !errors.Is(err, host.ErrLlamaServerNotFound) {
		t.Fatalf("no binary anywhere: %v", err)
	}
}

// Both Launch and the build fingerprint must run the configured binary.
func TestRealHost_ConfiguredBinaryUsedForLaunchAndFingerprint(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // nothing on PATH
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	bin := writeScript(t, dir, "custom", `if [ "$1" = "--version" ]; then echo "version: custom-1"; exit 0; fi
echo "$0" > `+marker+`
exit 3`)

	h := host.New(
		host.WithLlamaServerPath(bin),
		host.WithAcceleratorDetector(func() ([]host.Accelerator, error) { return nil, nil }),
		host.WithSystemMemoryReader(func() (int64, error) { return 1 << 30, nil }),
	)
	other := host.New(
		host.WithAcceleratorDetector(func() ([]host.Accelerator, error) { return nil, nil }),
		host.WithSystemMemoryReader(func() (int64, error) { return 1 << 30, nil }),
	)
	if h.Fingerprint() == other.Fingerprint() {
		t.Fatal("fingerprint ignored the configured llama-server (--version)")
	}

	inst, err := h.Launch(context.Background(), []string{"llama-server", "-m", "x.gguf"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-inst.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("configured binary did not run and exit")
	}
	if b, _ := os.ReadFile(marker); strings.TrimSpace(string(b)) != bin {
		t.Fatalf("configured binary was not the one executed: marker %q", b)
	}
}

func TestRealHost_LaunchWithoutBinaryFailsClearly(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := host.New().Launch(context.Background(), []string{"llama-server"})
	if !errors.Is(err, host.ErrLlamaServerNotFound) {
		t.Fatalf("got %v", err)
	}
}

// The --version answer is cached per binary (path, size, modification time):
// repeated fingerprints do not re-run it, and a changed binary is re-read.
func TestRealHost_BuildIDIsCachedPerBinaryVersion(t *testing.T) {
	dir := t.TempDir()
	counter := filepath.Join(dir, "runs")
	script := func(version string) string {
		return `if [ "$1" = "--version" ]; then echo run >> ` + counter + `; echo "version: ` + version + `"; exit 0; fi`
	}
	bin := writeScript(t, dir, "llama", script("one"))
	h := host.New(
		host.WithLlamaServerPath(bin),
		host.WithAcceleratorDetector(func() ([]host.Accelerator, error) { return nil, nil }),
		host.WithSystemMemoryReader(func() (int64, error) { return 1 << 30, nil }),
	)
	runs := func() int {
		b, _ := os.ReadFile(counter)
		return strings.Count(string(b), "run")
	}

	first := h.Fingerprint()
	for i := 0; i < 5; i++ {
		if h.Fingerprint() != first {
			t.Fatal("fingerprint changed without the binary changing")
		}
	}
	if n := runs(); n != 1 {
		t.Fatalf("--version ran %d times for 6 fingerprints, want 1", n)
	}

	writeScript(t, dir, "llama", script("two-longer"))
	if h.Fingerprint() == first {
		t.Fatal("fingerprint did not change after the binary changed")
	}
	if n := runs(); n != 2 {
		t.Fatalf("--version ran %d times after the binary changed, want 2", n)
	}
}
