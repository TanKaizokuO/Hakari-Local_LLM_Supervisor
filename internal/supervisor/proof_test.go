package supervisor_test

import (
	"net/http"
	"sync"
	"testing"

	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/host"
	"github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/internal/supervisor"
)

// Tuning sends one minimal real request to the configuration it accepts: a
// completion for chat models, an embedding for embedding models.
func TestTuning_AcceptedConfigAnswersOneRealRequest(t *testing.T) {
	for _, tc := range []struct{ arch, model, wantPath string }{
		{"llama", "m1", "/v1/completions"},
		{"bert", "m2", "/v1/embeddings"},
	} {
		t.Run(tc.arch, func(t *testing.T) {
			dir := t.TempDir()
			writeTestGGUF(t, dir, tc.model+".gguf", tc.arch, "Q4_K_M")
			fh := host.NewFakeHost()
			var mu sync.Mutex
			var paths []string
			fh.SetOnLaunch(func(argv []string) (http.Handler, error) {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					paths = append(paths, r.URL.Path)
					mu.Unlock()
					host.DefaultMockHandler(w, r)
				}), nil
			})
			sup, err := supervisor.NewWithOpts(fh, []string{dir})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sup.Close() })
			// Loading the model runs tuning; any endpoint that loads it will do.
			body := `{"model":"` + tc.model + `","input":"x"}`
			path := "/v1/embeddings"
			if tc.arch == "llama" {
				path, body = "/v1/chat/completions", `{"model":"`+tc.model+`","messages":[{"role":"user","content":"x"}]}`
			}
			if rr := postJSON(sup, path, body); rr.Code != http.StatusOK {
				t.Fatalf("%d %s", rr.Code, rr.Body.String())
			}
			mu.Lock()
			defer mu.Unlock()
			for _, p := range paths {
				if p == tc.wantPath {
					return
				}
			}
			t.Fatalf("tuning never sent %s; saw %v", tc.wantPath, paths)
		})
	}
}
