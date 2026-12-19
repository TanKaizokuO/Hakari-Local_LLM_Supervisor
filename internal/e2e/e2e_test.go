//go:build unix

// Package e2e drives the real host.RealHost and supervisor.Supervisor against
// a small fake llama-server (see ./fakellama), so process-lifecycle bugs that
// FakeHost cannot express are caught in plain `go test ./...`.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/gguf"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/host"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/supervisor"
)

// binDir holds the fake llama-server built once for the whole package.
var binDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "hakari-e2e-bin")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binDir = dir
	for out, pkg := range map[string]string{"llama-server": "./fakellama", "hakari": "../../cmd/hakari"} {
		if b, err := exec.Command("go", "build", "-o", filepath.Join(dir, out), pkg).CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "building %s: %v\n%s", pkg, err, b)
			os.RemoveAll(dir)
			os.Exit(1)
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// env is one running hakari (real Host + Supervisor behind an HTTP server).
type env struct {
	t     *testing.T
	ctl   string
	sup   *supervisor.Supervisor
	srv   *httptest.Server // nil when driving a hakari subprocess
	base  string
	model string
}

type setup struct {
	pin     bool          // pin ctx/offload via config so tuning is skipped
	ttl     time.Duration // idle TTL (0 = default)
	nlayers uint32
	arch    string // GGUF architecture (default "llama")
}

func newEnv(t *testing.T, s setup) *env {
	t.Helper()
	root := t.TempDir()
	ctl := filepath.Join(root, "ctl")
	models := filepath.Join(root, "models")
	for _, d := range []string{ctl, models} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if s.nlayers == 0 {
		s.nlayers = 8
	}
	if s.arch == "" {
		s.arch = "llama"
	}
	data := gguf.CreateTestGGUF(gguf.FixtureParams{
		Architecture:  s.arch,
		ContextLength: 4096,
		ExtraKV:       map[string]any{s.arch + ".block_count": s.nlayers},
	})
	if err := os.WriteFile(filepath.Join(models, "tiny.gguf"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_LLAMA_CTL", ctl)

	opts := []supervisor.Option{
		supervisor.WithCachePath(filepath.Join(root, "tuning.json")),
		supervisor.WithRescanInterval(0),
		supervisor.WithTuningBudget(30 * time.Second),
	}
	if s.ttl > 0 {
		opts = append(opts, supervisor.WithDefaultTTL(s.ttl))
	}
	if s.pin {
		cfg := filepath.Join(root, "config.json")
		body := `{"models":{"tiny":{"tuned":{"ctx_len":2048,"offload":4}}}}`
		if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		opts = append(opts, supervisor.WithConfigFile(cfg))
	}
	sup, err := supervisor.NewWithOpts(host.New(), []string{models}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ctl: ctl, sup: sup, srv: httptest.NewServer(sup.Handler())}
	e.base = e.srv.URL
	t.Cleanup(func() {
		if e.srv != nil {
			e.srv.Close()
		}
		if e.sup != nil {
			_ = e.sup.Close()
		}
		// Whatever happens, never leave fake servers behind.
		for _, pid := range e.pids() {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	e.model = e.firstModelID()
	return e
}

func (e *env) firstModelID() string {
	resp, err := http.Get(e.base + "/v1/models")
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var v struct {
		Data []struct{ ID string } `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || len(v.Data) == 0 {
		e.t.Fatalf("listing models: %v %+v", err, v)
	}
	return v.Data[0].ID
}

// chat sends one OpenAI chat request and returns status and body.
func (e *env) chat() (int, string) {
	body, _ := json.Marshal(map[string]any{
		"model":    e.model,
		"messages": []map[string]string{{"role": "user", "content": "hi"}},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, e.base+"/v1/chat/completions", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (e *env) mustChat() {
	e.t.Helper()
	if code, body := e.chat(); code != http.StatusOK {
		e.t.Fatalf("chat: status %d: %s", code, body)
	}
}

// post sends a JSON body to path and returns status and body.
func (e *env) post(path string, body any) (int, string) {
	b, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, e.base+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// pids lists every fake llama-server pid ever started in this env.
func (e *env) pids() []int {
	b, _ := os.ReadFile(filepath.Join(e.ctl, "pids"))
	var out []int
	for _, f := range strings.Fields(string(b)) {
		if n, err := strconv.Atoi(f); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func (e *env) alivePids() []int {
	var out []int
	for _, p := range e.pids() {
		if alive(p) {
			out = append(out, p)
		}
	}
	return out
}

func eventually(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", d, what)
}

func (e *env) setCtl(name, val string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.ctl, name), []byte(val), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func TestE2E_CrashThenRelaunchOnNextRequest(t *testing.T) {
	e := newEnv(t, setup{pin: true})
	e.mustChat()
	first := e.alivePids()
	if len(first) != 1 {
		t.Fatalf("want 1 live llama-server, got %v", first)
	}
	if err := syscall.Kill(first[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "crashed instance to disappear", func() bool { return !alive(first[0]) })

	e.mustChat()
	live := e.alivePids()
	if len(live) != 1 || live[0] == first[0] {
		t.Fatalf("want one new llama-server after crash, got %v (old %d)", live, first[0])
	}
}

func TestE2E_IdleTTLUnloadsAndNextRequestReloads(t *testing.T) {
	e := newEnv(t, setup{pin: true, ttl: 300 * time.Millisecond})
	e.mustChat()
	first := e.alivePids()
	if len(first) != 1 {
		t.Fatalf("want 1 live llama-server, got %v", first)
	}
	eventually(t, 10*time.Second, "TTL unload", func() bool { return len(e.alivePids()) == 0 })

	e.mustChat()
	if live := e.alivePids(); len(live) != 1 || live[0] == first[0] {
		t.Fatalf("want a fresh llama-server after TTL unload, got %v", live)
	}
}

func TestE2E_CloseLeavesNoOrphans(t *testing.T) {
	e := newEnv(t, setup{pin: true})
	e.mustChat()
	if len(e.alivePids()) == 0 {
		t.Fatal("no llama-server running")
	}
	e.srv.Close()
	if err := e.sup.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	eventually(t, 5*time.Second, "all llama-servers to exit", func() bool { return len(e.alivePids()) == 0 })
}

// proc is a real hakari binary running as a child of the test.
type proc struct {
	*env
	cmd  *exec.Cmd
	addr string
	log  *syncBuffer
	done chan struct{}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// startHakari runs the built hakari binary against a fresh model directory,
// with extra flags, and waits for /health.
func startHakari(t *testing.T, extraArgs ...string) *proc {
	t.Helper()
	return startHakariEnv(t, nil, extraArgs...)
}

// startHakariEnv is startHakari with extra KEY=VALUE environment entries for
// the hakari process (later entries override the inherited environment).
func startHakariEnv(t *testing.T, extraEnv []string, extraArgs ...string) *proc {
	t.Helper()
	e := newEnv(t, setup{pin: true})
	// The in-process supervisor made by newEnv is only used for its layout.
	e.srv.Close()
	_ = e.sup.Close()
	e.srv, e.sup = nil, nil
	root := filepath.Dir(e.ctl)
	addr := freeAddr(t)
	args := append([]string{"-addr", addr, "-tuning-cache", filepath.Join(root, "tuning.json"),
		"-config", filepath.Join(root, "config.json"), "-rescan-interval", "0"}, extraArgs...)
	args = append(args, filepath.Join(root, "models"))
	cmd := exec.Command(filepath.Join(binDir, "hakari"), args...)
	cmd.Env = append(os.Environ(), extraEnv...)
	log := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &proc{env: e, cmd: cmd, addr: addr, log: log, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	eventually(t, 10*time.Second, "hakari /health", func() bool {
		resp, err := http.Get("http://" + addr + "/health")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == 200
	})
	e.base = "http://" + addr
	e.model = e.firstModelID()
	return p
}

func TestE2E_SIGTERMStopsHakariAndItsChildren(t *testing.T) {
	p := startHakari(t)
	p.mustChat()
	if len(p.alivePids()) != 1 {
		t.Fatalf("want 1 live llama-server, got %v", p.alivePids())
	}
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	case <-time.After(15 * time.Second):
		t.Fatalf("hakari did not exit after SIGTERM\n%s", p.log)
	}
	if !p.cmd.ProcessState.Success() {
		t.Fatalf("hakari exit: %v\n%s", p.cmd.ProcessState, p.log)
	}
	eventually(t, 5*time.Second, "no orphan llama-server", func() bool { return len(p.alivePids()) == 0 })
}

// syncBuffer is a bytes.Buffer safe for use as a process's output while the
// test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// K12: a hard kill of hakari must not leave llama-server running.
func TestE2E_SIGKILLOfHakariLeavesNoOrphans(t *testing.T) {
	p := startHakari(t)
	p.mustChat()
	live := p.alivePids()
	if len(live) != 1 {
		t.Fatalf("want 1 live llama-server, got %v", live)
	}
	if err := p.cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	<-p.done
	eventually(t, 5*time.Second, "llama-server to die with hakari", func() bool { return !alive(live[0]) })
}

// K13: requests that arrive just after an instance died are retried
// transparently, so none of them sees a 503.
func TestE2E_ConcurrentRequestsRightAfterCrashAllSucceed(t *testing.T) {
	e := newEnv(t, setup{pin: true})
	e.mustChat()
	first := e.alivePids()
	if len(first) != 1 {
		t.Fatalf("want 1 live llama-server, got %v", first)
	}
	if err := syscall.Kill(first[0], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}

	const n = 4
	codes := make([]int, n)
	bodies := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i], bodies[i] = e.chat() // straight away, no wait for the crash to be noticed
		}(i)
	}
	wg.Wait()
	for i := range codes {
		if codes[i] != http.StatusOK {
			t.Errorf("request %d: status %d: %s", i, codes[i], bodies[i])
		}
	}
}
