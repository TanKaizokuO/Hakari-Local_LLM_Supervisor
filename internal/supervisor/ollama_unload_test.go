package supervisor_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/host"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/supervisor"
)

// newUnloadFixture returns a supervisor whose instances count the generations
// they are asked to do.
func newUnloadFixture(t *testing.T) (*supervisor.Supervisor, *host.FakeHost, *atomic.Int64) {
	t.Helper()
	dir := t.TempDir()
	writeTestGGUF(t, dir, "llama-3-8b.q4_k_m.gguf", "llama", "Q4_K_M")
	fh := host.NewFakeHost()
	var generations atomic.Int64
	fh.SetOnLaunch(func(argv []string) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/chat/completions" {
				generations.Add(1)
			}
			host.DefaultMockHandler(w, r)
		}), nil
	})
	sup, err := supervisor.NewWithOpts(fh, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sup.Close() })
	return sup, fh, &generations
}

func decode(t *testing.T, rr *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	var m map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		t.Fatalf("not one JSON object: %v: %s", err, rr.Body.String())
	}
	return m
}

func TestOllama_UnloadIdiomUnloadsWithoutGenerating(t *testing.T) {
	for _, tc := range []struct{ name, path, body string }{
		{"generate", "/api/generate", `{"model":"llama-3-8b","keep_alive":0}`},
		{"generate string zero", "/api/generate", `{"model":"llama-3-8b","keep_alive":"0"}`},
		{"chat", "/api/chat", `{"model":"llama-3-8b","messages":[],"keep_alive":0}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sup, fh, gens := newUnloadFixture(t)
			if rr := postJSON(sup, "/api/generate", `{"model":"llama-3-8b","prompt":"hi","stream":false}`); rr.Code != http.StatusOK {
				t.Fatalf("warm-up: %d %s", rr.Code, rr.Body.String())
			}
			before := gens.Load()
			got := decode(t, postJSON(sup, tc.path, tc.body))
			if got["done"] != true || got["done_reason"] != "unload" {
				t.Fatalf("want done=true done_reason=unload, got %v", got)
			}
			if gens.Load() != before {
				t.Fatal("unload generated tokens")
			}
			insts := fh.Instances()
			select {
			case <-insts[len(insts)-1].Done():
			case <-time.After(2 * time.Second):
				t.Fatal("instance still running after unload")
			}
		})
	}
}

func TestOllama_UnloadOfNonResidentModelDoesNotLaunch(t *testing.T) {
	sup, fh, _ := newUnloadFixture(t)
	got := decode(t, postJSON(sup, "/api/generate", `{"model":"llama-3-8b","keep_alive":0}`))
	if got["done_reason"] != "unload" {
		t.Fatalf("got %v", got)
	}
	if n := len(fh.Launches()); n != 0 {
		t.Fatalf("unloading a model that is not loaded launched %d instances", n)
	}
}

func TestOllama_EmptyPromptLoadsTheModel(t *testing.T) {
	for _, tc := range []struct{ path, body string }{
		{"/api/generate", `{"model":"llama-3-8b"}`},
		{"/api/chat", `{"model":"llama-3-8b","messages":[]}`},
	} {
		sup, fh, gens := newUnloadFixture(t)
		got := decode(t, postJSON(sup, tc.path, tc.body))
		if got["done"] != true || got["done_reason"] != "load" {
			t.Fatalf("%s: want done_reason=load, got %v", tc.path, got)
		}
		if gens.Load() != 0 || len(fh.Launches()) == 0 {
			t.Fatalf("%s: want a load without generation, generations=%d launches=%d", tc.path, gens.Load(), len(fh.Launches()))
		}
		ps := decode(t, func() *httptest.ResponseRecorder {
			rr := httptest.NewRecorder()
			sup.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "/api/ps", nil))
			return rr
		}())
		if !strings.Contains(toJSON(ps), "llama-3-8b") {
			t.Fatalf("%s: model not resident after load: %v", tc.path, ps)
		}
	}
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
