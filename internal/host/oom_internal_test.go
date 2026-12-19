package host

import (
	"errors"
	"testing"
)

func TestIsOOMFailure_RealLlamaCppMessages(t *testing.T) {
	oom := []string{
		// Captured from llama.cpp b13465 under `ulimit -v`.
		"ggml_backend_cpu_buffer_type_alloc_buffer: failed to allocate buffer of size 1073741824",
		"llama_init_from_model: failed to allocate compute pp buffers",
		"llama_context: failed to allocate compute tg buffers",
		"main: error: insufficient memory",
		"terminate called after throwing an instance of 'vk::OutOfDeviceMemoryError'\n  what():  vk::Queue::submit: ErrorOutOfDeviceMemory",
		"vk::Device::allocateMemory: ErrorOutOfHostMemory",
		"CUDA error: out of memory",
		"terminate called after throwing an instance of 'std::bad_alloc'",
		"warning: not enough memory",
		"mmap: Cannot allocate memory",
		"/home/runner/work/llama.cpp/llama.cpp/ggml/src/ggml-backend.cpp:2518: GGML_ASSERT(sched->context_buffer != NULL) failed",
		// llama-server under `ulimit -v`: pthread_create fails, then abort.
		"terminate called after throwing an instance of 'std::system_error'\n  what():  Resource temporarily unavailable",
	}
	for _, msg := range oom {
		if !isOOMFailure(errors.New("exit status 1"), "info\n"+msg+"\nmore") {
			t.Errorf("not classified as OOM: %q", msg)
		}
	}

	notOOM := []string{
		"main: error: failed to load model '/x.gguf'",
		"couldn't bind HTTP server socket, hostname: 127.0.0.1, port: 8080",
		"failed to allocate a slot for the request",
		"srv  log_server_r: request: POST /v1/chat/completions 127.0.0.1 200",
		"error: unknown argument: --foo",
		"ggml-backend.cpp:100: GGML_ASSERT(buffer != NULL) failed",
		"what():  Resource temporarily unavailable",
		"terminate called after throwing an instance of 'std::runtime_error'\n  what():  bad thing",
		"",
	}
	for _, msg := range notOOM {
		if isOOMFailure(errors.New("exit status 1"), msg) {
			t.Errorf("wrongly classified as OOM: %q", msg)
		}
	}
}
