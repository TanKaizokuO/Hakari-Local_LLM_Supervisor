# Demo: a real run

This is a terminal transcript of a real run, not a mock-up. It was recorded
with the binary built from this repository, a real `llama-server` from
llama.cpp (build b13465, the official Linux x64 CPU release) and two small
models:

- `qwen2.5-0.5b-instruct-q4_k_m.gguf`, a chat model (Qwen2.5-0.5B-Instruct, Q4_K_M)
- `all-MiniLM-L6-v2-Q4_K_M.gguf`, an embedding model

The machine was one Linux x86-64 computer with no GPU, so everything ran on the
CPU. Hakari listened on port 11435 because Ollama already held 11434 (the
default). The tuning cache was empty at the start.

Paths are shown as neutral ones: the models live in `~/models` and llama.cpp in
`~/llama.cpp`. The real run used a scratch directory as the home folder, and
that prefix was replaced with `~` in the transcript. Process IDs, timestamps and
timings are the real ones from the run. Each "hakari log" block is the new lines
hakari wrote to its log (standard error) since the previous block.

What to look for:

1. The first chat request starts a tuning run, which launches the model, proves
   the configuration with a one-token request and keeps that instance for
   serving. The request completes in about a second.
2. The first embedding request tunes the embedding model. Tuning stops all
   resident instances first so that memory is measured on its own, so the chat
   model is stopped and is relaunched by the next chat request from the cached
   result, with no tuning.
3. `kill -9` on the chat model's `llama-server`, followed at once by a request.
   The request succeeds: hakari logs the crash, relaunches the instance and
   serves the request. The client sees HTTP 200.
4. The crash is logged with `oom=true` even though it was a plain SIGKILL. An
   external SIGKILL looks the same as the kernel's out-of-memory killer, so
   hakari reports it that way (see Limitations in the README).
5. `keep_alive: 0` with no prompt unloads the model without generating.
6. SIGTERM stops hakari cleanly and no `llama-server` process is left.

```text
$ hakari inspect ~/models/qwen2.5-0.5b-instruct-q4_k_m.gguf
Architecture:   qwen2
Context Length: 32768
Quantization:   Q4_K_M

$ hakari -addr 127.0.0.1:11435 -llama-server ~/llama.cpp/llama-server ~/models &

# hakari log (new lines)
2026/12/19 15:14:09 INFO using llama-server path=~/llama.cpp/llama-server
2026/12/19 15:14:09 INFO supervisor listening addr=127.0.0.1:11435

$ curl -s http://127.0.0.1:11435/api/tags | jq -c '.models[] | {name, size}'
{"name":"all-minilm-l6-v2:q4_k_m","size":20999104}
{"name":"qwen2.5-0.5b-instruct:q4_k_m","size":491400032}

$ curl -s -o out.json -w 'HTTP %{http_code} in %{time_total}s\n' http://127.0.0.1:11435/v1/chat/completions -d '{"model":"qwen2.5-0.5b-instruct:q4_k_m","messages":[{"role":"user","content":"Say hello in five words."}],"max_tokens":20}' && jq -r '.choices[0].message.content' out.json
HTTP 200 in 1.183888s
Hello, how may I assist you today?

# hakari log (new lines)
2026/12/19 15:14:10 INFO tuning started model_id=qwen2.5-0.5b-instruct:q4_k_m budget=2m0s
2026/12/19 15:14:10 INFO launching instance model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 slots=1
2026/12/19 15:14:11 INFO instance ready model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 startup=703ms
2026/12/19 15:14:11 INFO tuning step model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 outcome=ok
2026/12/19 15:14:11 INFO tuning result model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 elapsed=739ms

$ curl -s -o out.json -w 'HTTP %{http_code} in %{time_total}s\n' http://127.0.0.1:11435/v1/embeddings -d '{"model":"all-minilm-l6-v2:q4_k_m","input":"hakari measures instead of guessing"}' && jq -c '{dimensions: (.data[0].embedding|length), first_values: .data[0].embedding[:3]}' out.json
HTTP 200 in 0.244905s
{"dimensions":384,"first_values":[-0.009746876545250416,-0.00362475891597569,-0.029033679515123367]}

# hakari log (new lines)
2026/12/19 15:14:11 INFO tuning started model_id=all-minilm-l6-v2:q4_k_m budget=2m0s
2026/12/19 15:14:11 INFO stopping resident instances reason=tuning count=1
2026/12/19 15:14:11 INFO launching instance model_id=all-minilm-l6-v2:q4_k_m ctx=512 offload=6 slots=1
2026/12/19 15:14:11 INFO instance ready model_id=all-minilm-l6-v2:q4_k_m ctx=512 offload=6 startup=104ms
2026/12/19 15:14:11 INFO tuning step model_id=all-minilm-l6-v2:q4_k_m ctx=512 offload=6 outcome=ok
2026/12/19 15:14:11 INFO tuning result model_id=all-minilm-l6-v2:q4_k_m ctx=512 offload=6 elapsed=231ms

$ curl -s -o out.json -w 'HTTP %{http_code} in %{time_total}s\n' http://127.0.0.1:11435/v1/chat/completions -d '{"model":"qwen2.5-0.5b-instruct:q4_k_m","messages":[{"role":"user","content":"Say hello in five words."}],"max_tokens":20}' && jq -r '.choices[0].message.content' out.json
HTTP 200 in 1.046219s
Hello! How can I assist you today?

# hakari log (new lines)
2026/12/19 15:14:11 INFO launching instance model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 slots=1
2026/12/19 15:14:12 INFO instance ready model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 startup=703ms

$ curl -s http://127.0.0.1:11435/api/ps | jq -c '.models[] | {name, size_vram, context_length}'
{"name":"all-minilm-l6-v2:q4_k_m","size_vram":0,"context_length":512}
{"name":"qwen2.5-0.5b-instruct:q4_k_m","size_vram":0,"context_length":32768}

$ pgrep -f 'llama-server.*qwen'
3962571

$ kill -9 3962571

$ curl -s -o out.json -w 'HTTP %{http_code} in %{time_total}s\n' http://127.0.0.1:11435/v1/chat/completions -d '{"model":"qwen2.5-0.5b-instruct:q4_k_m","messages":[{"role":"user","content":"Say hello in five words."}],"max_tokens":20}' && jq -r '.choices[0].message.content' out.json
HTTP 200 in 1.247377s
Hello! How may I assist you today?

# hakari log (new lines)
2026/12/19 15:14:13 WARN instance crashed model_id=qwen2.5-0.5b-instruct:q4_k_m oom=true err="instance terminated due to out-of-memory (exit code -1)"
2026/12/19 15:14:13 INFO relaunching instance after crash model_id=qwen2.5-0.5b-instruct:q4_k_m
2026/12/19 15:14:13 INFO launching instance model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 slots=1
2026/12/19 15:14:13 INFO instance ready model_id=qwen2.5-0.5b-instruct:q4_k_m ctx=32768 offload=24 startup=753ms

$ curl -s http://127.0.0.1:11435/api/generate -d '{"model":"qwen2.5-0.5b-instruct:q4_k_m","keep_alive":0}'
{"model":"qwen2.5-0.5b-instruct:q4_k_m","created_at":"2026-12-19T09:44:14.520639759Z","response":"","done":true,"done_reason":"unload","total_duration":134080338,"load_duration":0,"prompt_eval_count":0,"prompt_eval_duration":0,"eval_count":0,"eval_duration":0}

$ curl -s http://127.0.0.1:11435/api/ps | jq -c '.models[] | {name}'
{"name":"all-minilm-l6-v2:q4_k_m"}

# hakari log (new lines)
2026/12/19 15:14:14 INFO draining and stopping instance model_id=qwen2.5-0.5b-instruct:q4_k_m reason="keep_alive=0"
2026/12/19 15:14:14 INFO instance stopped model_id=qwen2.5-0.5b-instruct:q4_k_m reason="keep_alive=0"

$ kill -TERM 3962428; wait 3962428; echo exit status $?
exit status 0

# hakari log (new lines)
2026/12/19 15:14:14 INFO supervisor stopped gracefully
2026/12/19 15:14:14 INFO stopping instances reason=shutdown count=1

$ pgrep -a 'hakari|llama-server' || echo no hakari or llama-server process left
no hakari or llama-server process left

```
