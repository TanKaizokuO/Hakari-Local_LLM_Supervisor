package supervisor_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/host"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/supervisor"
)

// dieOnChat answers every request but /v1/chat/completions normally; on chat
// it drops the connection without a response and kills the whole instance,
// like a llama-server that crashed as the request arrived.
func dieOnChat(h *host.FakeHost, hits *atomic.Int32, partial bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			host.DefaultMockHandler(w, r)
			return
		}
		hits.Add(1)
		if partial {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n"))
			w.(http.Flusher).Flush()
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		// This handler belongs to the first launch, i.e. the first instance.
		go h.Instances()[0].Stop(context.Background())
	})
}

func setupDying(t *testing.T, partial bool) (*host.FakeHost, *httptest.Server, *atomic.Int32) {
	t.Helper()
	dir := t.TempDir()
	writeTestGGUF(t, dir, "retry-model.gguf", "llama", "Q4_K_M")
	h := host.NewFakeHost()
	var launches, chatHits atomic.Int32
	h.SetOnLaunch(func(argv []string) (http.Handler, error) {
		if launches.Add(1) == 1 {
			return dieOnChat(h, &chatHits, partial), nil
		}
		return http.HandlerFunc(host.DefaultMockHandler), nil
	})
	sup, err := supervisor.New(h, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Close() })
	srv := httptest.NewServer(sup.Handler())
	t.Cleanup(srv.Close)
	return h, srv, &chatHits
}

func post(t *testing.T, url, body string) (int, string, error) {
	t.Helper()
	resp, err := http.Post(url, "application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), err
}

func TestProxy_RetriesOnceWhenInstanceDiesBeforeAnyOutput(t *testing.T) {
	cases := []struct{ name, path, body string }{
		{"openai", "/v1/chat/completions", `{"model":"retry-model:q4_k_m"}`},
		{"ollama chat", "/api/chat", `{"model":"retry-model:q4_k_m","stream":false,"messages":[{"role":"user","content":"hi"}]}`},
		{"ollama generate", "/api/generate", `{"model":"retry-model:q4_k_m","stream":false,"prompt":"hi"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, srv, hits := setupDying(t, false)
			code, body, err := post(t, srv.URL+tc.path, tc.body)
			if err != nil || code != http.StatusOK {
				t.Fatalf("want a transparent retry, got %d %v: %s", code, err, body)
			}
			if got := hits.Load(); got != 1 {
				t.Fatalf("the dying instance should have been tried exactly once, got %d", got)
			}
			if live := liveInstances(h); live != 1 {
				t.Fatalf("want one live replacement instance, got %d", live)
			}
		})
	}
}

// Once bytes have been sent to the client the request must never be replayed.
func TestProxy_DoesNotReplayAfterOutputStarted(t *testing.T) {
	h, srv, hits := setupDying(t, true)
	_, body, _ := post(t, srv.URL+"/v1/chat/completions", `{"model":"retry-model:q4_k_m"}`)
	if hits.Load() != 1 {
		t.Fatalf("request was replayed after partial output (hits=%d)", hits.Load())
	}
	if !bytes.Contains([]byte(body), []byte("Hel")) {
		t.Fatalf("client should have seen the partial output, got %q", body)
	}
	if got := len(h.Launches()); got != 1 {
		t.Fatalf("no replacement should be launched for the failed request: launches = %d", got)
	}
}
