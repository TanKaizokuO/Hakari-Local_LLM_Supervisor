// Command hakari runs the Supervisor daemon or utility subcommands.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/gguf"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/host"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/httpserve"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/supervisor"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// defaultAddr is Ollama's conventional address. Existing clients point here
// without being reconfigured, which is the whole reason the Ollama surface
// exists. It is loopback-only: this is a single-operator tool with no
// authentication, so exposing it beyond the machine has to be deliberate.
const defaultAddr = "127.0.0.1:11434"

// llamaServerEnv names the environment variable that sets the llama-server
// path; the -llama-server flag takes precedence over it.
const llamaServerEnv = "HAKARI_LLAMA_SERVER"

func main() {
	if err := runCLI(context.Background(), os.Args, os.Stdout); err != nil {
		slog.Error("command failed", "err", err)
		os.Exit(1)
	}
}

type serverOptions struct {
	Addr           string
	CachePath      string
	ConfigPath     string
	Budget         time.Duration
	IdleTTL        time.Duration
	RescanInterval time.Duration
	MaxInstances   int
	Slots          int
	Dirs           []string
	// LlamaServer is the llama-server binary; empty means "llama-server" on PATH.
	LlamaServer string
}

func runCLI(parentCtx context.Context, args []string, stdout io.Writer) error {
	if len(args) > 1 && args[1] == "inspect" {
		return runInspect(args[2:], stdout)
	}

	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	addr := fs.String("addr", defaultAddr, "address to serve the Ollama, OpenAI, and native surfaces on")
	cachePath := fs.String("tuning-cache", defaultCachePath(), "path to the tuning cache JSON file")
	configPath := fs.String("config", "", "path to an optional JSON configuration file overriding per-model argv, TTL, slots, and tuned values")
	budget := fs.Duration("tuning-budget", 2*time.Minute, "maximum duration allowed for a single tuning run")
	idleTTL := fs.Duration("idle-ttl", 5*time.Minute, "default idle TTL for resident instances")
	rescanInterval := fs.Duration("rescan-interval", 30*time.Second, "interval for periodic background directory rescans (0 disables)")
	maxInstances := fs.Int("max-instances", 0, "maximum number of resident instances allowed (0 = uncapped)")
	llamaServer := fs.String("llama-server", os.Getenv(llamaServerEnv), "path to the llama-server binary (default: $"+llamaServerEnv+", else llama-server on PATH)")
	slots := fs.Int("slots", 1, "number of concurrent slots per instance")
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	opts := serverOptions{
		Addr:           *addr,
		CachePath:      *cachePath,
		ConfigPath:     *configPath,
		Budget:         *budget,
		IdleTTL:        *idleTTL,
		RescanInterval: *rescanInterval,
		MaxInstances:   *maxInstances,
		Slots:          *slots,
		Dirs:           fs.Args(),
		LlamaServer:    *llamaServer,
	}
	return runServer(parentCtx, opts)
}

// defaultCachePath is $XDG_CACHE_HOME/hakari/tuning.json, falling back to
// ~/.cache/hakari/tuning.json. It never depends on the working directory.
func defaultCachePath() string {
	dir := os.Getenv("XDG_CACHE_HOME")
	if dir == "" || !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "tuning.json"
		}
		dir = filepath.Join(home, ".cache")
	}
	return filepath.Join(dir, "hakari", "tuning.json")
}

// prepareCachePath creates the cache folder and points out a tuning.json in
// the working directory, which earlier versions used by default and which is
// now ignored unless named with -tuning-cache.
func prepareCachePath(cachePath string) {
	if dir := filepath.Dir(cachePath); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			slog.Warn("cannot create tuning cache folder", "dir", dir, "err", err)
		}
	}
	legacy, err := filepath.Abs("tuning.json")
	if err != nil {
		return
	}
	chosen, err := filepath.Abs(cachePath)
	if err != nil || legacy == chosen {
		return
	}
	if _, err := os.Stat(legacy); err == nil {
		slog.Warn("found a tuning.json in the working directory that is not used; the tuning cache now defaults to the user cache folder",
			"ignored", legacy, "using", chosen,
			"hint", "pass -tuning-cache "+legacy+" to keep using it, or delete it")
	}
}

func runInspect(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output metadata as JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	if fs.NArg() < 1 {
		return errors.New("usage: hakari inspect [-json] <file.gguf>")
	}

	filePath := fs.Arg(0)
	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("opening GGUF file: %w", err)
	}
	defer f.Close()

	hdr, err := gguf.ReadHeader(bufio.NewReader(f))
	if err != nil {
		return fmt.Errorf("reading GGUF metadata: %w", err)
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(hdr.Metadata)
	}

	fmt.Fprintf(stdout, "Architecture:   %s\n", hdr.Metadata.Architecture)
	fmt.Fprintf(stdout, "Context Length: %d\n", hdr.Metadata.ContextLength)
	fmt.Fprintf(stdout, "Quantization:   %s\n", hdr.Metadata.Quantization)
	return nil
}

func resolveScanDirs(explicitDirs []string) []string {
	var scanDirs []string
	if len(explicitDirs) > 0 {
		scanDirs = append(scanDirs, explicitDirs...)
	} else {
		scanDirs = append(scanDirs, supervisor.ConventionalModelDirs()...)
	}
	return scanDirs
}

// checkLlamaServer reports which llama-server will be used. A binary the
// operator named explicitly but that is not there is a startup error; a
// missing default is only logged loudly, since it may be installed later and
// each launch looks it up again.
func checkLlamaServer(h *host.RealHost, explicit string) error {
	path, err := h.ResolveLlamaServer()
	if err != nil {
		if explicit != "" {
			return err
		}
		slog.Error("llama-server not found: model requests will fail until it is installed",
			"err", err)
		return nil
	}
	slog.Info("using llama-server", "path", path)
	return nil
}

func runServer(parentCtx context.Context, opts serverOptions) error {
	scanDirs := resolveScanDirs(opts.Dirs)
	prepareCachePath(opts.CachePath)
	h := host.New(host.WithLlamaServerPath(opts.LlamaServer))
	if err := checkLlamaServer(h, opts.LlamaServer); err != nil {
		return err
	}
	sup, err := supervisor.NewWithOpts(h, scanDirs,
		supervisor.WithCachePath(opts.CachePath),
		supervisor.WithConfigFile(opts.ConfigPath),
		supervisor.WithTuningBudget(opts.Budget),
		supervisor.WithDefaultTTL(opts.IdleTTL),
		supervisor.WithRescanInterval(opts.RescanInterval),
		supervisor.WithMaxInstances(opts.MaxInstances),
		supervisor.WithSlotsPerInstance(opts.Slots),
	)
	if err != nil {
		return fmt.Errorf("initialising supervisor: %w", err)
	}
	defer func() { _ = sup.Close() }()
	ctx, stop := signal.NotifyContext(parentCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv, err := httpserve.Listen(opts.Addr, sup.Handler())
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return fmt.Errorf("address %s is already in use; if Ollama is running it holds 127.0.0.1:11434 by default, "+
				"so stop it or choose another address with -addr: %w", opts.Addr, err)
		}
		return fmt.Errorf("initialising server: %w", err)
	}

	slog.Info("supervisor listening", "addr", srv.Addr())
	err = srv.Serve(ctx)

	// Unregister signal notify immediately after Serve finishes so a second
	// signal won't be swallowed if callers use run in a process wrapper.
	stop()

	if err != nil {
		return fmt.Errorf("serving: %w", err)
	}
	slog.Info("supervisor stopped gracefully")
	return nil
}
