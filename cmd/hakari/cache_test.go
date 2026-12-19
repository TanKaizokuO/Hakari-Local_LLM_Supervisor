package main

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultCachePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	xdg := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", xdg)
	if got, want := defaultCachePath(), filepath.Join(xdg, "hakari", "tuning.json"); got != want {
		t.Errorf("with XDG_CACHE_HOME: got %q, want %q", got, want)
	}

	t.Setenv("XDG_CACHE_HOME", "")
	if got, want := defaultCachePath(), filepath.Join(home, ".cache", "hakari", "tuning.json"); got != want {
		t.Errorf("without XDG_CACHE_HOME: got %q, want %q", got, want)
	}

	t.Setenv("XDG_CACHE_HOME", "relative/dir") // the XDG spec says to ignore relative paths
	if got, want := defaultCachePath(), filepath.Join(home, ".cache", "hakari", "tuning.json"); got != want {
		t.Errorf("relative XDG_CACHE_HOME: got %q, want %q", got, want)
	}
}

func TestPrepareCachePath_CreatesFolderAndHintsAtLegacyFile(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	cwd := t.TempDir()
	t.Chdir(cwd)
	if err := os.WriteFile(filepath.Join(cwd, "tuning.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(t.TempDir(), "a", "b", "tuning.json")
	prepareCachePath(cache)

	if st, err := os.Stat(filepath.Dir(cache)); err != nil || !st.IsDir() {
		t.Fatalf("cache folder not created: %v", err)
	}
	if out := logs.String(); !strings.Contains(out, "tuning.json in the working directory") || !strings.Contains(out, "-tuning-cache") {
		t.Errorf("no hint about the ignored working-directory file:\n%s", out)
	}

	logs.Reset()
	prepareCachePath(filepath.Join(cwd, "tuning.json")) // explicitly chosen: nothing to hint about
	if logs.Len() != 0 {
		t.Errorf("unexpected log when the working-directory file is the chosen cache:\n%s", logs.String())
	}
}

func TestRunServer_AddressInUseMentionsOllama(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	opts := defaultTestOpts(t.TempDir())
	opts.Addr = held.Addr().String()
	err = runServer(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), "Ollama") || !strings.Contains(err.Error(), "-addr") {
		t.Fatalf("want an address-in-use error that mentions Ollama and -addr, got %v", err)
	}
}
