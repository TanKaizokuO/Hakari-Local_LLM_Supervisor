package supervisor_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/host"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/supervisor"
)

func liveInstances(h *host.FakeHost) int {
	n := 0
	for _, inst := range h.Instances() {
		select {
		case <-inst.Done():
		default:
			n++
		}
	}
	return n
}

// The Host kills an Instance whose launch context is cancelled (as RealHost
// does through exec.CommandContext, and FakeHost models). The Instance that
// tuning hands back must therefore not be tied to the tuning budget or to the
// request that triggered tuning.
func TestTuning_ResidentInstanceOutlivesTuneAndRequest(t *testing.T) {
	tmpDir := t.TempDir()
	writeTestGGUF(t, tmpDir, "life-model.gguf", "llama", "Q4_K_M")

	h := host.NewFakeHost()
	h.SetOnLaunch(func(argv []string) (http.Handler, error) {
		for i, arg := range argv {
			if arg == "-ngl" && i+1 < len(argv) {
				if ngl, _ := strconv.Atoi(argv[i+1]); ngl > 5 {
					return nil, &host.ProcessError{OOM: true}
				}
			}
		}
		return http.HandlerFunc(host.DefaultMockHandler), nil
	})
	sup, err := supervisor.New(h, tmpDir)
	if err != nil {
		t.Fatal(err)
	}
	defer sup.Close()

	reqCtx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"life-model:q4_k_m"}`))).WithContext(reqCtx)
	rr := httptest.NewRecorder()
	sup.Handler().ServeHTTP(rr, req)
	cancel() // the request is over; the instance must stay
	if rr.Code != http.StatusOK {
		t.Fatalf("first request after tuning: %d %s", rr.Code, rr.Body.String())
	}
	if n := liveInstances(h); n != 1 {
		t.Fatalf("want exactly 1 live instance after tuning (probes cleaned up, final kept), got %d of %d", n, len(h.Instances()))
	}

	// A second request reuses it rather than relaunching.
	before := len(h.Launches())
	rr = httptest.NewRecorder()
	sup.Handler().ServeHTTP(rr, httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader([]byte(`{"model":"life-model:q4_k_m"}`))))
	if rr.Code != http.StatusOK || len(h.Launches()) != before {
		t.Fatalf("second request: %d, launches %d -> %d", rr.Code, before, len(h.Launches()))
	}
}

func TestFakeHost_LaunchContextCancellationKillsInstance(t *testing.T) {
	h := host.NewFakeHost()
	ctx, cancel := context.WithCancel(context.Background())
	inst, err := h.Launch(ctx, []string{"llama-server"})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	<-inst.Done()
	if inst.Err() == nil {
		t.Fatal("want an exit error for an instance killed by its launch context")
	}
	if _, err := h.Launch(ctx, []string{"llama-server"}); err == nil {
		t.Fatal("Launch with a cancelled context must fail")
	}
}
