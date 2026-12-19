# Hakari completion plan

This is the gap list from an audit of `main` at `2ade3ea` (Go 1.26.5, Linux,
CPU only, real `llama-server` build b13465 with a 0.5B chat model), with the
status of each gap. Commits are on the `finish/completion-gaps` branch.

Status values: **done** (fixed, with the commit), **documented** (a limitation
written down rather than removed), **not done** (left for later).

## Gaps

| ID | Priority | Gap | Status |
|---|---|---|---|
| K1 | must | The first request after tuning always failed with HTTP 503, because the tuned instance was tied to the tuning budget's context and killed when tuning returned. | done: `c6426d4` |
| K2 | must | Real llama.cpp out-of-memory output was not recognised, so tuning aborted instead of stepping down; the last stderr lines could be lost. | done: `2d447cd`, `8e28d76` |
| K3 | must | No way to name the `llama-server` binary; a missing binary was found only at the first request. | done: `80496e4` (`-llama-server`, `HAKARI_LLAMA_SERVER`, startup check) |
| K4 | must | Embeddings returned 501 unless the operator added `--embeddings` by hand. | done: `86f078b` (embedding models detected from GGUF metadata) |
| K5 | must | No test drove the real host and supervisor together. | done: `e801dee` (`internal/e2e`, with a fake `llama-server`) |
| K6 | must | No linter in CI and four staticcheck findings. | done: `9c959de` |
| K7 | must | README missing install, prerequisites, flags, examples and limitations. | done: README rewritten in the documentation commit of this branch |
| K8 | must | No demo. | done: `docs/demo.md`, a real transcript, with an excerpt in the README |
| K9 | must | Module path did not match the repository name, so `go install` could not work; release v0.1.0 notes were stale. | done: module path in `fafc2c7`, and [v0.2.0](https://github.com/TanKaizokuO/Hakari-Local_LLM_Supervisor/releases/tag/v0.2.0) is tagged and released with its own notes. The old v0.1.0 notes were not edited |
| K10 | nice | `keep_alive: 0` with no prompt generated text instead of unloading. | done: `7d87740` (an empty prompt also loads without generating) |
| K11 | nice | Unbounded stderr buffer; a very long stderr line stopped the drain. | done: `ae7d84a` |
| K12 | nice | A force-killed hakari left `llama-server` running. | done on Linux: `8942b96`. documented for macOS and Windows |
| K13 | nice | A request that hit a just-died instance got HTTP 503. | done: `db34166`, `a16e51a` (one retry before any byte reaches the client) |
| K14 | nice | Little logging; `/api/ps` listed crashed instances; OpenAI 5xx errors had the wrong type. | done: `63a2949`, `a16e51a` |
| K15 | nice | The tuning cache defaulted to `tuning.json` in the working directory. | done: `e7d8d68` (`$XDG_CACHE_HOME/hakari/tuning.json`, port clash explained) |
| K16 | nice | Tuning starts at the full trained context and measures real memory, so a huge-context model can use a lot of RAM. | documented: README Limitations (pin a smaller context). No cap added |
| K17 | nice | `llama-server --version` ran on every fingerprint call. | done: `76f9b54` |
| K18 | nice | No contributor guide. | done: `CONTRIBUTING.md`. `AGENTS.md` and `CLAUDE.md` are ignored by git on purpose and are not added. GitHub issues and the old release text were not edited |
| K19 | nice | README and the old spec disagreed on starting with no models; `/api/ps` showed the trained context. | done: README and `docs/adr/0001` agree (hakari starts with a warning); `/api/ps` reports the context the instance was launched with |

## Decisions

- **Ollama blob-store scanning (issue #20): not built.** Listed under README
  Limitations. `docs/adr/0001` already defers it.
- **Refusing to start with no models: dropped.** Hakari starts with a warning
  (`docs/adr/0001`, section 4).
- **No repository rename.** The module path was changed to match the repository.

## Not verifiable so far

Real GPU offload tuning (NVIDIA, AMD, Apple), and running on macOS or Windows.
The step-down and bisection logic is covered by simulated tests only. The README
says "tested on the CPU only".
