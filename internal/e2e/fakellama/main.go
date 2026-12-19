// Command fakellama is a tiny stand-in for llama-server used by the end-to-end
// tests. It speaks just enough HTTP for hakari (/health, /v1/chat/completions,
// /v1/completions, /v1/embeddings, /v1/models), exits cleanly on SIGTERM/SIGINT, and can be told to crash or to
// fail with llama.cpp style out-of-memory messages through files in the
// directory named by FAKE_LLAMA_CTL:
//
//	oom_ngl_above  integer N: exit with an out-of-memory error when -ngl > N
//	oom_msg        stderr text to print for that error (default: a real one)
//	crash_ctx_above integer N: start and pass /health when -c > N, but die with
//	               an out-of-memory error on the first completion/embedding request
//	slow_ms        integer: delay every chat completion by this many ms
//
// Every start appends its pid to $FAKE_LLAMA_CTL/pids and its argv to
// $FAKE_LLAMA_CTL/launches. POST /_crash makes the process exit abruptly.
package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const defaultOOM = "llama_kv_cache: failed to allocate buffer of size 17179869184\n" +
	"llama_init_from_model: failed to allocate compute pp buffers\n" +
	"common_init_from_params: failed to create context with model\n"

func main() {
	args := os.Args[1:]
	ctl := os.Getenv("FAKE_LLAMA_CTL")
	for _, a := range args {
		if a == "--version" {
			fmt.Println("version: 1 (fakellama)")
			return
		}
	}

	port, ngl, ctxSize := 0, 0, 0
	embeddings := false
	for _, a := range args {
		if a == "--embeddings" || a == "--embedding" {
			embeddings = true
		}
	}
	for i := 0; i < len(args)-1; i++ {
		switch args[i] {
		case "--port":
			port, _ = strconv.Atoi(args[i+1])
		case "-c":
			ctxSize, _ = strconv.Atoi(args[i+1])
		case "-ngl":
			ngl, _ = strconv.Atoi(args[i+1])
		}
	}
	if port == 0 {
		fmt.Fprintln(os.Stderr, "fakellama: --port is required")
		os.Exit(2)
	}

	if ctl != "" {
		appendLine(ctl+"/pids", strconv.Itoa(os.Getpid()))
		appendLine(ctl+"/launches", strings.Join(args, " "))
		if n, ok := readInt(ctl + "/oom_ngl_above"); ok && ngl > n {
			msg := defaultOOM
			if b, err := os.ReadFile(ctl + "/oom_msg"); err == nil {
				msg = string(b)
			}
			fmt.Fprint(os.Stderr, msg)
			os.Exit(1)
		}
	}

	// crashOnFirstRequest makes a configuration that is too big look healthy
	// until a real request forces llama.cpp to allocate its compute buffers.
	crashOnFirstRequest := func() {
		if n, ok := readInt(ctl + "/crash_ctx_above"); ok && ctxSize > n {
			fmt.Fprint(os.Stderr, defaultOOM)
			os.Exit(1)
		}
	}

	var served atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		crashOnFirstRequest()
		if n, ok := readInt(ctl + "/slow_ms"); ok {
			time.Sleep(time.Duration(n) * time.Millisecond)
		}
		fmt.Fprintf(os.Stderr, "request %d served\n", served.Add(1))
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"object":"chat.completion","pid":%d,"choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}]}`, os.Getpid())
	})
	mux.HandleFunc("/v1/completions", func(w http.ResponseWriter, r *http.Request) {
		crashOnFirstRequest()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"text_completion","choices":[{"index":0,"text":"hi","finish_reason":"length"}]}`))
	})
	mux.HandleFunc("/v1/embeddings", func(w http.ResponseWriter, r *http.Request) {
		crashOnFirstRequest()
		w.Header().Set("Content-Type", "application/json")
		if !embeddings {
			w.WriteHeader(http.StatusNotImplemented)
			_, _ = w.Write([]byte(`{"error":{"code":501,"message":"This server does not support embeddings. Start it with --embeddings","type":"not_supported_error"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.25,-0.5,0.75]}]}`))
	})
	mux.HandleFunc("/_crash", func(w http.ResponseWriter, r *http.Request) {
		os.Exit(137)
	})

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fakellama:", err)
		os.Exit(1)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
	<-sig
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}

func readInt(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return n, err == nil
}
