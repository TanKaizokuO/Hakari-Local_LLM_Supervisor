package host

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// RealHost implements Host using actual system subprocesses and physical hardware.
type RealHost struct {
	acceleratorDetector func() ([]Accelerator, error)
	systemMemoryReader  func() (int64, error)
	llamaBuildIDReader  func() (string, error)
	llamaServerPath     string

	buildMu    sync.Mutex
	buildCache map[buildKey]string
}

// buildKey identifies one version of a llama-server binary on disk.
type buildKey struct {
	path    string
	size    int64
	modTime time.Time
}

// DefaultLlamaServer is the llama-server command looked up on PATH when no
// explicit location is configured.
const DefaultLlamaServer = "llama-server"

// ErrLlamaServerNotFound is returned when no llama-server binary can be found.
var ErrLlamaServerNotFound = errors.New("llama-server not found")

// WithLlamaServerPath sets the llama-server binary to run: an absolute or
// relative path, or a command name looked up on PATH. Empty means the default,
// "llama-server" on PATH. Every place that runs the binary (launching
// Instances and the build fingerprint) uses it.
func WithLlamaServerPath(path string) Option {
	return func(r *RealHost) {
		r.llamaServerPath = path
	}
}

// ResolveLlamaServer returns the absolute path of the llama-server binary that
// will be run, or an error wrapping ErrLlamaServerNotFound that tells the
// operator how to fix it.
func (r *RealHost) ResolveLlamaServer() (string, error) {
	name := r.llamaServerPath
	configured := name != ""
	if !configured {
		name = DefaultLlamaServer
	}
	path, err := exec.LookPath(name)
	if err != nil {
		hint := "put llama-server on PATH, or set -llama-server / HAKARI_LLAMA_SERVER to its path"
		if configured {
			return "", fmt.Errorf("%w: %q is not an executable file (%v); %s", ErrLlamaServerNotFound, name, err, hint)
		}
		return "", fmt.Errorf("%w on PATH; %s", ErrLlamaServerNotFound, hint)
	}
	if abs, absErr := filepath.Abs(path); absErr == nil {
		path = abs
	}
	return path, nil
}

// Option configures a RealHost.
type Option func(*RealHost)

// WithAcceleratorDetector sets a custom accelerator detector.
func WithAcceleratorDetector(fn func() ([]Accelerator, error)) Option {
	return func(r *RealHost) {
		r.acceleratorDetector = fn
	}
}

// WithSystemMemoryReader sets a custom system memory reader.
func WithSystemMemoryReader(fn func() (int64, error)) Option {
	return func(r *RealHost) {
		r.systemMemoryReader = fn
	}
}

// WithLlamaBuildIDReader sets a custom llama-server build identifier reader.
func WithLlamaBuildIDReader(fn func() (string, error)) Option {
	return func(r *RealHost) {
		r.llamaBuildIDReader = fn
	}
}

// New constructs a RealHost process supervisor.
func New(opts ...Option) *RealHost {
	r := &RealHost{}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// NewRealHost is an explicit constructor for RealHost.
func NewRealHost(opts ...Option) *RealHost {
	return New(opts...)
}

// Accelerators returns the ordered list of visible compute devices on the host.
func (r *RealHost) Accelerators() []Accelerator {
	if r.acceleratorDetector != nil {
		accs, _ := r.acceleratorDetector()
		if accs != nil {
			return accs
		}
	}
	accs, _ := detectAccelerators()
	if accs == nil {
		return []Accelerator{}
	}
	return accs
}

func (r *RealHost) systemMemory() int64 {
	if r.systemMemoryReader != nil {
		mem, err := r.systemMemoryReader()
		if err == nil {
			return mem
		}
	}
	mem, _ := detectSystemMemory()
	return mem
}

func (r *RealHost) llamaBuildID() string {
	if r.llamaBuildIDReader != nil {
		id, err := r.llamaBuildIDReader()
		if err == nil && id != "" {
			return id
		}
	}
	path, err := r.ResolveLlamaServer()
	if err != nil {
		return "unknown"
	}
	info, err := os.Stat(path)
	if err != nil {
		return detectLlamaServerBuildID(path)
	}
	// Running "llama-server --version" costs tens of milliseconds and the
	// answer only changes when the binary does, so remember it per file version.
	key := buildKey{path: path, size: info.Size(), modTime: info.ModTime()}
	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	if id, ok := r.buildCache[key]; ok {
		return id
	}
	id := detectLlamaServerBuildID(path)
	if r.buildCache == nil {
		r.buildCache = make(map[buildKey]string)
	}
	r.buildCache[key] = id
	return id
}

// Fingerprint returns a stable identifier for the host hardware.
func (r *RealHost) Fingerprint() string {
	accs := r.Accelerators()
	var accParts []string
	for _, a := range accs {
		accParts = append(accParts, fmt.Sprintf("id=%s,name=%s,mem=%d", a.ID, a.Name, a.TotalMemory))
	}
	accSummary := strings.Join(accParts, ";")
	if accSummary == "" {
		accSummary = "none"
	}
	sysMem := r.systemMemory()
	buildID := r.llamaBuildID()

	raw := fmt.Sprintf("accelerators:%s\nsystem_ram:%d\nllama_build:%s", accSummary, sysMem, buildID)
	sum := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%x", sum)
}

// Launch starts a llama-server Instance using os/exec.
func (r *RealHost) Launch(ctx context.Context, argv []string) (Instance, error) {
	finalArgv, port, err := prepareArgv(argv)
	if err != nil {
		return nil, fmt.Errorf("preparing argv: %w", err)
	}

	// The logical command "llama-server" runs the configured binary. Any
	// other argv[0] is an explicit executable and is used as given.
	if finalArgv[0] == DefaultLlamaServer {
		bin, err := r.ResolveLlamaServer()
		if err != nil {
			return nil, err
		}
		finalArgv[0] = bin
	}

	cmd := exec.CommandContext(ctx, finalArgv[0], finalArgv[1:]...)

	// Own the pipe instead of using cmd.StderrPipe: that contract says all
	// reads must finish before Wait, which a concurrent Wait goroutine cannot
	// honour, so the final (most useful) stderr lines could be lost.
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("creating stderr pipe: %w", err)
	}
	cmd.Stderr = pw
	configureChild(cmd)

	if err := startCmd(cmd); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, fmt.Errorf("starting subprocess %s: %w", finalArgv[0], err)
	}
	// The child holds its own copy; closing ours lets the reader see EOF when
	// the child (and anything that inherited stderr) is gone.
	_ = pw.Close()

	targetURL, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = pr.Close()
		return nil, fmt.Errorf("parsing instance target url: %w", err)
	}

	done := make(chan struct{})
	inst := &realInstance{
		cmd:  cmd,
		port: port,
		url:  targetURL,
		done: done,
	}

	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		inst.scanStderr(pr)
	}()

	go func() {
		waitErr := cmd.Wait()
		// Let the reader drain what the child wrote before it died. A
		// grandchild that inherited stderr could keep the pipe open, so bound
		// the wait and then cut the pipe.
		select {
		case <-scanDone:
		case <-time.After(stderrDrainTimeout):
			_ = pr.Close()
			<-scanDone
		}
		_ = pr.Close()

		inst.mu.Lock()
		defer inst.mu.Unlock()
		if inst.stopped {
			inst.exitErr = nil
		} else if waitErr != nil {
			stderrStr := inst.stderrBuf.String()
			exitCode := -1
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				exitCode = exitErr.ExitCode()
			}
			isOOM := inst.oomSeen || isOOMFailure(waitErr, stderrStr)
			inst.exitErr = &ProcessError{
				ExitCode: exitCode,
				OOM:      isOOM,
				Stderr:   stderrStr,
				Err:      waitErr,
			}
		} else {
			inst.exitErr = nil
		}
		close(done)
	}()

	return inst, nil
}

// stderrDrainTimeout bounds how long, after the child exits, we wait for its
// stderr to reach EOF.
const stderrDrainTimeout = 2 * time.Second

func detectAccelerators() ([]Accelerator, error) {
	if path, err := exec.LookPath("nvidia-smi"); err == nil && path != "" {
		cmd := exec.Command(path, "--query-gpu=index,name,memory.total", "--format=csv,noheader,nounits")
		out, err := cmd.Output()
		if err == nil {
			var accs []Accelerator
			scanner := bufio.NewScanner(bytes.NewReader(out))
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line == "" {
					continue
				}
				parts := strings.Split(line, ",")
				if len(parts) >= 3 {
					idx := strings.TrimSpace(parts[0])
					name := strings.TrimSpace(parts[1])
					memMiBStr := strings.TrimSpace(parts[2])
					memMiB, parseErr := strconv.ParseInt(memMiBStr, 10, 64)
					if parseErr == nil && memMiB > 0 {
						accs = append(accs, Accelerator{
							ID:          fmt.Sprintf("cuda:%s", idx),
							Name:        name,
							TotalMemory: memMiB * 1024 * 1024,
						})
					}
				}
			}
			if len(accs) > 0 {
				return accs, nil
			}
		}
	}

	if runtime.GOOS == "linux" {
		matches, err := filepath.Glob("/sys/class/drm/card*/device/mem_info_vram_total")
		if err == nil && len(matches) > 0 {
			var accs []Accelerator
			for i, match := range matches {
				data, readErr := os.ReadFile(match)
				if readErr == nil {
					memBytes, parseErr := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
					if parseErr == nil && memBytes > 0 {
						accs = append(accs, Accelerator{
							ID:          fmt.Sprintf("gpu:%d", i),
							Name:        fmt.Sprintf("DRM GPU %d", i),
							TotalMemory: memBytes,
						})
					}
				}
			}
			if len(accs) > 0 {
				return accs, nil
			}
		}
	}

	return []Accelerator{}, nil
}

func detectLlamaServerBuildID(path string) string {
	if path == "" {
		return "unknown"
	}

	cmd := exec.Command(path, "--version")
	out, err := cmd.CombinedOutput()
	if err == nil {
		s := strings.TrimSpace(string(out))
		if s != "" {
			lines := strings.Split(s, "\n")
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if line != "" {
					return line
				}
			}
		}
	}

	data, err := os.ReadFile(path)
	if err == nil && len(data) > 0 {
		sum := sha256.Sum256(data)
		return fmt.Sprintf("binary:%x", sum[:8])
	}

	return "unknown"
}

// oomPatterns are lower-case substrings that identify an out-of-memory failure
// in llama-server / ggml output. They are deliberately specific: a bare
// "failed to allocate" would also match unrelated failures (a port, a file).
var oomPatterns = []string{
	"out of memory",
	"cuda error: out of memory",
	"failed to allocate memory",
	"std::bad_alloc",
	"ggml_cuda_host_malloc: failed to allocate",
	"ggml_backend_buffer_init: failed to allocate",
	"not enough memory",
	"insufficient memory",
	"alloc_buffer: failed to allocate",
	"failed to allocate buffer of size",
	"cannot allocate memory",
	// ggml aborts here when the allocation of its scheduler's context buffer
	// fails, which only happens when memory is exhausted.
	"ggml_assert(sched->context_buffer != null)",
	"erroroutofdevicememory",
	"erroroutofhostmemory",
	"oom-killer",
}

// oomBuffersRE matches e.g. "failed to allocate compute pp buffers" and
// "failed to allocate compute buffers" (llama_init_from_model / sched_reserve).
var oomBuffersRE = regexp.MustCompile(`failed to allocate [^\n]*\bbuffers?\b`)

// threadExhaustionRE matches the abort llama-server dies with when it cannot
// create a thread because address space or memory is exhausted (for example
// under `ulimit -v`): "terminate called after throwing an instance of
// 'std::system_error'" followed by "what(): Resource temporarily unavailable".
// Each message alone is too generic to count, so both must appear.
var threadExhaustionRE = regexp.MustCompile(`(?s)std::system_error.{0,200}resource temporarily unavailable`)

// lineIsOOM reports whether one stderr line (any case) is an out-of-memory
// message.
func lineIsOOM(line string) bool {
	lower := strings.ToLower(line)
	for _, pattern := range oomPatterns {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	return oomBuffersRE.MatchString(lower)
}

func isOOMFailure(waitErr error, stderr string) bool {
	if isOOMSignal(waitErr) {
		return true
	}
	return lineIsOOM(stderr) || threadExhaustionRE.MatchString(strings.ToLower(stderr))
}

func prepareArgv(argv []string) ([]string, int, error) {
	if len(argv) == 0 {
		return nil, 0, fmt.Errorf("empty argv")
	}

	finalArgv := make([]string, len(argv))
	copy(finalArgv, argv)

	portIdx := -1
	for i, arg := range finalArgv {
		if arg == "--port" || arg == "-port" {
			portIdx = i
			break
		}
	}

	var port int
	if portIdx != -1 && portIdx+1 < len(finalArgv) {
		p, err := strconv.Atoi(finalArgv[portIdx+1])
		if err == nil && p > 0 {
			port = p
		} else {
			freePort, err := getFreePort()
			if err != nil {
				return nil, 0, fmt.Errorf("allocating free port: %w", err)
			}
			port = freePort
			finalArgv[portIdx+1] = strconv.Itoa(port)
		}
	} else {
		freePort, err := getFreePort()
		if err != nil {
			return nil, 0, fmt.Errorf("allocating free port: %w", err)
		}
		port = freePort
		finalArgv = append(finalArgv, "--port", strconv.Itoa(port))
	}

	return finalArgv, port, nil
}

func getFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

type realInstance struct {
	cmd       *exec.Cmd
	port      int
	url       *url.URL
	done      chan struct{}
	once      sync.Once
	mu        sync.Mutex
	exitErr   error
	stopped   bool
	stderrBuf tailBuffer
	oomSeen   bool
	vramObs   int64
}

var vramRegexes = []*regexp.Regexp{
	regexp.MustCompile(`(?i)VRAM\s+total\s*=\s*([\d.]+)\s*(MiB|GiB|B)`),
	regexp.MustCompile(`(?i)VRAM\s+footprint\s*[:=]\s*([\d.]+)\s*(MiB|GiB|B)`),
	regexp.MustCompile(`(?i)VRAM\s+used\s*[:=]\s*([\d.]+)\s*(MiB|GiB|B)`),
	regexp.MustCompile(`(?i)offloaded\s+\d+/\d+\s+layers\s+to\s+GPU\s*,\s*([\d.]+)\s*(MiB|GiB|B)`),
	regexp.MustCompile(`(?i)VRAM\s+buffer\s+size\s*=\s*([\d.]+)\s*(MiB|GiB|B)`),
}

// maxStderrTail is how much of the child's stderr is retained: the most
// recent bytes, which are the ones that explain a crash.
const maxStderrTail = 64 * 1024

// stderrReadChunk is the read buffer size. Lines longer than this are handled
// in pieces so one over-long line can never stop the pipe being drained.
const stderrReadChunk = 64 * 1024

// tailBuffer keeps only the last maxStderrTail bytes written to it.
type tailBuffer struct {
	b []byte
}

func (t *tailBuffer) WriteString(s string) {
	t.b = append(t.b, s...)
	// Trim lazily so appends stay amortised O(1), but never let it grow past
	// twice the cap.
	if len(t.b) > 2*maxStderrTail {
		t.trim()
	}
}

func (t *tailBuffer) trim() {
	if len(t.b) > maxStderrTail {
		t.b = append(t.b[:0], t.b[len(t.b)-maxStderrTail:]...)
	}
}

func (t *tailBuffer) String() string {
	t.trim()
	return string(t.b)
}

// scanStderr drains reader until EOF, retaining a bounded tail and noting VRAM
// figures and out-of-memory messages. It never stops early: a line longer
// than the read buffer is processed in pieces rather than aborting the loop
// (bufio.Scanner would stop on it, the pipe would fill, and the child would
// block on its next write).
func (r *realInstance) scanStderr(reader io.Reader) {
	br := bufio.NewReaderSize(reader, stderrReadChunk)
	for {
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			r.consumeStderr(string(chunk))
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return
		}
	}
}

func (r *realInstance) consumeStderr(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.stderrBuf.WriteString(line)
	if !r.oomSeen && lineIsOOM(line) {
		r.oomSeen = true
	}

	for _, re := range vramRegexes {
		matches := re.FindStringSubmatch(line)
		if len(matches) >= 3 {
			val, parseErr := strconv.ParseFloat(matches[1], 64)
			unit := strings.ToUpper(matches[2])
			if parseErr == nil && val > 0 {
				var b int64
				switch unit {
				case "GIB":
					b = int64(val * 1024 * 1024 * 1024)
				case "MIB":
					b = int64(val * 1024 * 1024)
				case "B":
					b = int64(val)
				}
				if b > r.vramObs {
					r.vramObs = b
				}
			}
		}
	}
}

func (r *realInstance) WaitReady(ctx context.Context) error {
	client := &http.Client{
		Timeout: 500 * time.Millisecond,
	}
	healthURL := fmt.Sprintf("%s/health", r.url.String())

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.done:
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.exitErr != nil {
				return fmt.Errorf("instance exited before ready: %w", r.exitErr)
			}
			return fmt.Errorf("instance exited before ready")
		case <-ticker.C:
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
			if err != nil {
				continue
			}
			resp, err := client.Do(req)
			if err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return nil
				}
			}
		}
	}
}

func (r *realInstance) URL() *url.URL {
	return r.url
}

func (r *realInstance) ObservedAllocation() Allocation {
	r.mu.Lock()
	vram := r.vramObs
	pid := 0
	if r.cmd != nil && r.cmd.Process != nil {
		pid = r.cmd.Process.Pid
	}
	r.mu.Unlock()

	ram := getProcessRAM(pid)
	return Allocation{
		VRAM: vram,
		RAM:  ram,
	}
}

func (r *realInstance) Stop(ctx context.Context) error {
	r.once.Do(func() {
		r.mu.Lock()
		r.stopped = true
		r.mu.Unlock()
		if r.cmd != nil && r.cmd.Process != nil {
			_ = r.cmd.Process.Signal(os.Interrupt)
		}
	})

	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		if r.cmd != nil && r.cmd.Process != nil {
			_ = r.cmd.Process.Kill()
		}
		return ctx.Err()
	}
}

func (r *realInstance) Done() <-chan struct{} {
	return r.done
}

func (r *realInstance) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.exitErr
}
