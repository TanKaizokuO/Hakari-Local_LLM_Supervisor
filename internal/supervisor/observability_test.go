package supervisor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/host"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/supervisor"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func captureLogs(t *testing.T) *lockedBuf {
	t.Helper()
	buf := &lockedBuf{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf
}

func getPS(t *testing.T, sup *supervisor.Supervisor) []map[string]any {
	t.Helper()
	rr := httptest.NewRecorder()
	sup.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "/api/ps", nil))
	var v struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v.Models
}

func TestObservability_LifecycleIsLoggedWithoutPromptContent(t *testing.T) {
	logs := captureLogs(t)
	dir := t.TempDir()
	writeTestGGUF(t, dir, "obs.gguf", "llama", "Q4_K_M")
	fh := host.NewFakeHost()
	sup, err := supervisor.NewWithOpts(fh, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	const secret = "TOP-SECRET-PROMPT-TEXT"
	if rr := postJSON(sup, "/v1/chat/completions", `{"model":"obs","messages":[{"role":"user","content":"`+secret+`"}]}`); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	ps := getPS(t, sup)
	if len(ps) != 1 || ps[0]["context_length"] == nil || ps[0]["context_length"].(float64) <= 0 {
		t.Fatalf("ps = %v", ps)
	}

	// Crash it: the next request must relaunch, and /api/ps must not list the corpse.
	_ = fh.Instances()[0].Stop(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for len(getPS(t, sup)) != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if ps := getPS(t, sup); len(ps) != 0 {
		t.Fatalf("/api/ps lists a crashed instance: %v", ps)
	}
	if rr := postJSON(sup, "/v1/chat/completions", `{"model":"obs","messages":[{"role":"user","content":"`+secret+`"}]}`); rr.Code != http.StatusOK {
		t.Fatalf("after crash: %d %s", rr.Code, rr.Body.String())
	}
	_ = sup.Close()

	out := logs.String()
	for _, want := range []string{"launching instance", "instance ready", "tuning started", "tuning step",
		"tuning result", "instance crashed", "relaunching instance after crash", "stopping instances"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, secret) {
		t.Errorf("log contains prompt content:\n%s", out)
	}
}

func TestObservability_PsReportsContextActuallyInUse(t *testing.T) {
	dir := t.TempDir()
	writeTestGGUF(t, dir, "obs.gguf", "llama", "Q4_K_M")
	cfg := writeTestConfig(t, dir, "config.json", `{"models":{"obs:q4_k_m":{"tuned":{"ctx_len":1536,"offload":3}}}}`)
	sup, err := supervisor.NewWithOpts(host.NewFakeHost(), []string{dir}, supervisor.WithConfigFile(cfg))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Close() })
	if rr := postJSON(sup, "/v1/chat/completions", `{"model":"obs","messages":[{"role":"user","content":"x"}]}`); rr.Code != http.StatusOK {
		t.Fatalf("%d", rr.Code)
	}
	ps := getPS(t, sup)
	if len(ps) != 1 || ps[0]["context_length"].(float64) != 1536 {
		t.Fatalf("want context_length 1536 (the pinned -c), got %v", ps)
	}
}

func TestObservability_OpenAIServerErrorsHaveServerErrorType(t *testing.T) {
	dir := t.TempDir()
	writeTestGGUF(t, dir, "obs.gguf", "llama", "Q4_K_M")
	fh := host.NewFakeHost()
	fh.SetOnLaunch(func(argv []string) (http.Handler, error) { return nil, context.DeadlineExceeded })
	sup, err := supervisor.NewWithOpts(fh, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Close() })
	rr := postJSON(sup, "/v1/chat/completions", `{"model":"obs","messages":[]}`)
	var e struct{ Error struct{ Type string } }
	_ = json.Unmarshal(rr.Body.Bytes(), &e)
	if rr.Code < 500 || e.Error.Type != "server_error" {
		t.Fatalf("want a 5xx server_error, got %d %s", rr.Code, rr.Body.String())
	}
	rr = postJSON(sup, "/v1/chat/completions", `{"model":"nope"}`)
	_ = json.Unmarshal(rr.Body.Bytes(), &e)
	if rr.Code != 404 || e.Error.Type != "invalid_request_error" {
		t.Fatalf("4xx must stay invalid_request_error, got %d %s", rr.Code, rr.Body.String())
	}
}
