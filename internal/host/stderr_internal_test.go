package host

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestScanStderr_BoundedTailAndOverlongLine(t *testing.T) {
	pr, pw := io.Pipe()
	ri := &realInstance{}
	done := make(chan struct{})
	go func() { ri.scanStderr(pr); close(done) }()

	go func() {
		defer pw.Close()
		for i := 0; i < 5000; i++ { // ~300 KB of request logs
			fmt.Fprintf(pw, "srv log_server_r: request %d POST /v1/chat/completions 200\n", i)
		}
		// One 1 MB line with no newline until the end: bufio.Scanner would
		// stop here and the pipe would stop being drained.
		_, _ = io.WriteString(pw, strings.Repeat("x", 1<<20)+"\n")
		_, _ = io.WriteString(pw, "llama_init_from_model: failed to allocate compute pp buffers\n")
		_, _ = io.WriteString(pw, "LAST LINE\n")
	}()

	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("scanStderr did not drain the pipe to EOF")
	}

	ri.mu.Lock()
	defer ri.mu.Unlock()
	if n := len(ri.stderrBuf.b); n > 2*maxStderrTail {
		t.Fatalf("stderr buffer unbounded: %d bytes", n)
	}
	got := ri.stderrBuf.String()
	if len(got) > maxStderrTail {
		t.Fatalf("String() returned %d bytes, cap %d", len(got), maxStderrTail)
	}
	if !strings.HasSuffix(got, "LAST LINE\n") || !strings.Contains(got, "failed to allocate compute pp buffers") {
		t.Fatalf("tail lost the final lines: %q", got[max(0, len(got)-200):])
	}
	if !ri.oomSeen {
		t.Fatal("out-of-memory line after an over-long line was not noticed")
	}
}
