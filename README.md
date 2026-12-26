# Hakari

[![CI](https://github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/actions/workflows/ci.yml/badge.svg)](https://github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/actions/workflows/ci.yml)

Hakari is a supervisor for local language models. You point it at folders of
GGUF model files, and it serves them over an Ollama-style HTTP API and an
OpenAI-style HTTP API. Behind the API it starts, tunes, monitors and restarts
`llama-server`, the HTTP server from [llama.cpp](https://github.com/ggml-org/llama.cpp).
Hakari does no inference itself.

Most tools pick how much of a model to put on the GPU by estimating its memory
use. Hakari measures instead: it launches the model, sends one real request, and
steps the settings down if the process runs out of memory. The result is cached,
keyed to the machine's hardware, so the measurement is paid once.

It is written in Go, has no dependencies outside the standard library, and is
one static binary.

## Demo

A real run on the CPU with a real `llama-server` (llama.cpp b13465). The
`llama-server` process is killed with `kill -9`, and the next request still
succeeds:

```text
$ kill -9 3962571

$ curl -s -o out.json -w 'HTTP %{http_code} in %{time_total}s\n' http://127.0.0.1:11435/v1/chat/completions -d '{"model":"qwen2.5-0.5b-instruct:q4_k_m", ...}' && jq -r '.choices[0].message.content' out.json
HTTP 200 in 1.247377s
Hello! How may I assist you today?

# hakari log (new lines)
2026/12/19 15:14:13 WARN instance crashed model_id=qwen2.5-0.5b-instruct:q4_k_m oom=true err="instance terminated due to out-of-memory (exit code -1)"
2026/12/19 15:14:13 INFO relaunching instance after crash model_id=qwen2.5-0.5b-instruct:q4_k_m
2026/12/19 15:14:13 INFO launching instance model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 slots=1
2026/12/19 15:14:13 INFO instance ready model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 startup=753ms
```

(The `oom=true` is a known quirk: see Limitations.) The full transcript, with
start-up, first-request tuning, an embedding request, unloading and a clean stop,
is in [docs/demo.md](docs/demo.md).

## Prerequisites

- **llama-server** from llama.cpp, on your `PATH` or named with `-llama-server`.
  Prebuilt binaries are on the
  [llama.cpp releases page](https://github.com/ggml-org/llama.cpp/releases), and
  llama.cpp can also be built from source or installed from some package managers
  (for example `brew install llama.cpp`). Hakari was tested with build b13465.
- **GGUF model files**, for example from [Hugging Face](https://huggingface.co/models?library=gguf).
- **Go 1.26.5 or newer** (the version in `go.mod`), only if you build from source.
  The prebuilt binaries do not need Go.

## Install

From the v0.2.0 release on, with Go installed:

```sh
go install github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/cmd/hakari@latest
```

This puts a `hakari` binary in `$(go env GOPATH)/bin`. (The module path changed
to match the repository name in v0.2.0, so earlier tags cannot be installed this
way.)

From a checkout:

```sh
git clone https://github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor.git
cd Hakari-Local_LLM_Supervisor
CGO_ENABLED=0 go build -o hakari ./cmd/hakari
```

Prebuilt Linux binaries are attached to each GitHub release.

## Quick start

Start hakari on a folder of models:

```sh
hakari ~/models
```

It listens on `127.0.0.1:11434`, the same address Ollama uses, so existing
Ollama and OpenAI clients work without changes. If Ollama is already running it
holds that port and hakari exits with an "address already in use" message; stop
Ollama, or pick another address with `-addr 127.0.0.1:11435`. (The examples
below were run that way, so substitute your own port.)

Models are named `name:tag`, taken from the file name: `qwen2.5-0.5b-instruct-q4_k_m.gguf`
becomes `qwen2.5-0.5b-instruct:q4_k_m`, in lower case. List what hakari found:

```sh
curl -s http://127.0.0.1:11434/api/tags      # Ollama format
curl -s http://127.0.0.1:11434/v1/models     # OpenAI format
```

The first request for a model loads and tunes it, which takes a few seconds for
a small model and longer for a large one. Later requests reuse the running
instance.

Chat, OpenAI style:

```sh
curl -s http://127.0.0.1:11434/v1/chat/completions -d '{
  "model": "qwen2.5-0.5b-instruct:q4_k_m",
  "messages": [{"role": "user", "content": "Say hello in five words."}],
  "max_tokens": 20
}'
```

Chat, Ollama style (add `"stream": false` for one JSON reply instead of a stream):

```sh
curl -s http://127.0.0.1:11434/api/chat -d '{
  "model": "qwen2.5-0.5b-instruct:q4_k_m",
  "messages": [{"role": "user", "content": "Say hello in five words."}],
  "stream": false
}'
```

Generate, Ollama style:

```sh
curl -s http://127.0.0.1:11434/api/generate -d '{
  "model": "qwen2.5-0.5b-instruct:q4_k_m",
  "prompt": "Name one planet.",
  "stream": false,
  "options": {"num_predict": 16}
}'
```

Embeddings, with an embedding model (hakari detects these from the GGUF file and
launches them with `--embeddings`):

```sh
curl -s http://127.0.0.1:11434/v1/embeddings -d '{
  "model": "all-minilm-l6-v2:q4_k_m",
  "input": "hakari measures instead of guessing"
}'

curl -s http://127.0.0.1:11434/api/embed -d '{
  "model": "all-minilm-l6-v2:q4_k_m",
  "input": ["one", "two"]
}'
```

Asking a chat model for embeddings returns HTTP 400 with a message that says
how to enable them (an embedding model, or `"argv": ["--embeddings"]` in the
config file).

See what is loaded, and for how long:

```sh
curl -s http://127.0.0.1:11434/api/ps
```

Load a model without generating, then unload it, using the Ollama conventions: an
empty prompt loads, `keep_alive: 0` unloads.

```sh
curl -s http://127.0.0.1:11434/api/generate -d '{"model": "qwen2.5-0.5b-instruct:q4_k_m", "prompt": ""}'
curl -s http://127.0.0.1:11434/api/generate -d '{"model": "qwen2.5-0.5b-instruct:q4_k_m", "keep_alive": 0}'
```

Instances that are idle for `-idle-ttl` (5 minutes by default) are unloaded on
their own.

### Other endpoints

| Endpoint | What it does |
| --- | --- |
| `GET /health` | `{"status":"ready"}` when the daemon is up |
| `GET /api/version`, `POST /api/show` | Ollama metadata calls, for clients that expect them |
| `POST /v1/completions` | OpenAI text completions |
| `POST /api/embeddings` | older Ollama embeddings route, same as `/api/embed` |
| `GET /v1/tuning` (also `/api/tuning`) | tuning state and the cached results |
| `POST /v1/tuning/reset` (also `DELETE /v1/tuning`) | forget the cached result for `?model=name:tag`, or for all models without it, so the next request measures again |
| `POST /v1/rescan` (also `/api/rescan`) | scan the model folders now |

New GGUF files dropped into a model folder are also found by a periodic rescan
(`-rescan-interval`), with no restart.

### `hakari inspect`

`hakari inspect` is the only subcommand. It reads the header of a GGUF file and
prints a few fields; hakari uses the same reader for discovery.

```sh
$ hakari inspect ~/models/qwen2.5-0.5b-instruct-q4_k_m.gguf
Architecture:   qwen2
Context Length: 32768
Quantization:   Q4_K_M

$ hakari inspect -json ~/models/all-MiniLM-L6-v2-Q4_K_M.gguf
{
  "architecture": "bert",
  "context_length": 512,
  "block_count": 6,
  "quantization": "Q4_K_M",
  "embedding": true
}
```

## Configuration

Hakari needs no configuration file: every model it finds is served with
measured settings. The file exists only to override settings for particular
models.

### Command line

```text
hakari [flags] [model-directory ...]
hakari inspect [-json] <file.gguf>
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `-addr` | `127.0.0.1:11434` | address to listen on; loopback by default |
| `-config` | none | path to the JSON config file (below) |
| `-idle-ttl` | `5m` | unload an instance after this long with no requests |
| `-llama-server` | `$HAKARI_LLAMA_SERVER`, else `llama-server` on `PATH` | path to the `llama-server` binary |
| `-max-instances` | `0` (no limit) | most models resident at once; beyond that the least recently used is stopped |
| `-rescan-interval` | `30s` | how often to rescan the model folders (`0` turns it off) |
| `-slots` | `1` | concurrent requests per instance (llama-server `-np`) |
| `-tuning-budget` | `2m` | longest a single tuning run may take |
| `-tuning-cache` | `$XDG_CACHE_HOME/hakari/tuning.json`, else `~/.cache/hakari/tuning.json` | where tuning results are stored |

Durations use Go syntax such as `30s`, `5m`, `1h`.

Model folders are the positional arguments. With none, hakari scans the places
other tools keep models: the Hugging Face hub cache (`$HF_HOME` or
`$HUGGINGFACE_HUB_CACHE`, else `$XDG_CACHE_HOME/huggingface/hub`),
`~/.lmstudio/models`, `$XDG_CACHE_HOME/lm-studio/models`,
`$XDG_CACHE_HOME/llama.cpp`, and the GPT4All folder. Naming any folder turns the
default list off. If it finds no models at all, hakari still starts and logs a
warning (see `docs/adr/0001-discovery-and-lifecycle-policies.md`).

### Environment variables

| Variable | Effect |
| --- | --- |
| `HAKARI_LLAMA_SERVER` | path to `llama-server`; the `-llama-server` flag wins over it |
| `XDG_CACHE_HOME` | base folder for the tuning cache and the default model folders |
| `XDG_DATA_HOME`, `HF_HOME`, `HUGGINGFACE_HUB_CACHE`, `LOCALAPPDATA` | used only to locate the default model folders |

How the `llama-server` path is chosen: the flag, then `HAKARI_LLAMA_SERVER`,
then `PATH`. If you name a path explicitly and it is not an executable file,
hakari refuses to start. If nothing is named and `llama-server` is not on `PATH`,
hakari starts, logs an error, and each request for a model fails with a message
saying so; it looks again on every launch, so installing llama-server later
needs no restart.

### Per-model config file

Pass `-config path/to/hakari.json`. The `models` keys name a model by its
`name:tag` ID, bare name, path or file name.

```json
{
  "models": {
    "qwen2.5-0.5b-instruct:q4_k_m": {
      "ttl": "10m",
      "slots": 2,
      "argv": ["--flash-attn", "on"],
      "tuned": { "ctx_len": 8192, "offload": 24 }
    }
  }
}
```

This example was run as written; hakari launched that model with
`-c 8192 -ngl 24 -np 2 --flash-attn on`.

- `ttl` overrides the idle time-to-live for this model.
- `slots` overrides the slot count for this model.
- `argv` is appended to the `llama-server` command line. The flags hakari sets
  itself (`-m`, `--model`, `-c`, `--ctx-size`, `-ngl`, `--n-gpu-layers`, `-np`,
  `--parallel`) are rejected here, in both `--flag value` and `--flag=value`
  forms. Embedding models get `--embeddings` automatically; to turn embeddings
  on for a chat model, add `"--embeddings"` to its `argv`.
- `tuned` is a **pin**: it fixes the context length and the number of offloaded
  layers exactly, and skips tuning. A pin is never written to the tuning cache and
  survives a hardware change unchanged. (The key is spelled `tuned` for
  compatibility.)

Hakari refuses to start if the file cannot be read or is not valid JSON, if a
`ttl` is not a duration, if `slots` is below 1, if `tuned` lacks `ctx_len` or
`offload` or has `ctx_len` of 0, or if `argv` contains a reserved flag. An entry
for a model that is not on disk is ignored.

## How it works

Terms are defined in [CONTEXT.md](CONTEXT.md): a **Model** is a GGUF file, an
**Instance** is a running `llama-server` for it, a **Slot** is one concurrent
request in an instance, and the **Supervisor** is the hakari daemon.

```text
client --HTTP--> hakari (Supervisor) --reverse proxy--> llama-server (Instance) --> model.gguf
                   |  discovery, API shim, tuning, TTL, crash handling
                   +--> another llama-server for another Model
```

- `internal/gguf` reads GGUF headers: architecture, context length, layer count,
  quantization, and whether the file is an embedding model.
- `internal/supervisor` finds models, translates Ollama requests to
  OpenAI/llama-server requests, tunes, keeps the registry of instances, and
  proxies requests with `net/http/httputil.ReverseProxy`. Requests for a model
  wait on a `sync.Cond` until one of its slots is free.
- `internal/host` is the boundary with the operating system: it starts
  `llama-server`, waits for it to be ready, reads its output and stops it.
  Tests use a fake host in place of the real one.
- `internal/httpserve` is the HTTP listener with graceful shutdown.
- `internal/e2e` contains tests that run the real host and supervisor against a
  small fake `llama-server` program.

### Tuning

Tuning runs once per model and hardware, on the first request:

1. Hakari stops any running instances, so the measurement has the machine to itself.
2. It launches the model at its full trained context length with every layer
   offloaded, waits for it to become healthy, and sends a one-token request. A
   configuration only counts if that request succeeds.
3. If `llama-server` runs out of memory, hakari steps down. At that context length
   it binary-searches for the largest number of offloaded layers that works. If
   even zero layers fail, it moves to the next shorter context (32768, 16384, and
   so on down to 512 tokens) and repeats.
4. The accepted configuration is kept as the serving instance, so the model is not
   started twice, and it is written to the tuning cache.

If the tuning budget (`-tuning-budget`) runs out, hakari falls back to a
conservative configuration: a context of at most 2048 tokens and no GPU offload.
A cached result is reused until the model file or the hardware fingerprint
(GPUs and their memory, system memory, and the `llama-server` build) changes. Because tuning measures
real memory, it can use a lot of RAM on a large model (see Limitations).

### Crashes and restarts

- If an instance exits while idle, hakari logs it, and the next request launches
  a fresh one.
- If a request reaches an instance that has just died and nothing has been sent
  to the client yet, hakari retries it once on a new instance. If the instance
  dies halfway through a streamed answer, that response is cut short, and the
  next request relaunches.
- Exit logs say `oom=true` when the process looks like it was killed for lack of
  memory.
- On Linux, if hakari itself is killed (even with `kill -9`), the kernel kills its
  `llama-server` children with it. On macOS and Windows that protection does not
  exist: a force-killed hakari can leave `llama-server` running. A normal stop
  (SIGINT or SIGTERM) stops the children.

## Testing

```sh
gofmt -l .
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...
go test -race ./...
```

CI (`.github/workflows/ci.yml`) runs those plus cross-builds for macOS (arm64) and
Windows (amd64). Most tests use a fake host. `internal/e2e` runs hakari against a
small fake `llama-server` program covering the first request, tuning,
out-of-memory step-down, crash and restart, TTL, shutdown and orphan checks. One
test needs a real `llama-server` and a model, and is excluded unless you ask for it:

```sh
TEST_MODEL_PATH=/path/to/model.gguf go test -tags integration -race -v ./internal/host/...
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for the development workflow.

## Limitations

- **Tested on the CPU only.** Real GPU offload tuning has not been run on a real
  GPU. The step-down logic is covered by simulated tests, and the demo shows a
  CPU-only run in which the first configuration was accepted. Expect rough edges
  with real GPUs until someone tries it.
- **Tuning starts from the model's full trained context and measures real memory.**
  A model with a very large context (131072 tokens, say) can use a lot of RAM
  during the first request, and on a small machine that can slow it down or swap
  before a configuration is accepted. Pin a smaller context with `tuned` in the
  config file to avoid this.
- **One machine tested.** Everything was run on one Linux x86-64 computer. macOS
  and Windows are only cross-compiled in CI, never run.
- **No authentication.** Anyone who can reach the port can use the models, so the
  default address is loopback only. Do not expose hakari to a network without
  something in front of it.
- **Ollama's model store is not scanned.** Ollama keeps models as hashed blobs
  that hakari cannot name, so it does not read `~/.ollama`; point hakari at GGUF
  files instead ([issue #20](https://github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/issues/20)).
- **An external SIGKILL is logged as `oom=true`.** A `kill -9` of `llama-server`
  looks identical to the kernel's out-of-memory killer, so hakari reports it as
  an out-of-memory exit.
- Tuning one model stops the other running instances while it measures.
- Only Linux gets the kill-with-parent protection described above.

## License

[MIT](LICENSE).
