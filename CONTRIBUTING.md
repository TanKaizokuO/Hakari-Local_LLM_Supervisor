# Contributing

## Build and run

You need Go 1.26.5 or newer (see `go.mod`).

```sh
CGO_ENABLED=0 go build -o hakari ./cmd/hakari
./hakari -addr 127.0.0.1:11435 /path/to/models
```

Running hakari for real also needs `llama-server` from llama.cpp (see the README).

## Checks

Run these before opening a pull request. CI runs the same ones.

```sh
gofmt -l .                  # must print nothing
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@2026.2.2 ./...
go test -race ./...
GOOS=darwin GOARCH=arm64 go build ./... && GOOS=windows GOARCH=amd64 go build ./...
```

Most tests use a fake host, and `internal/e2e` runs the real host and supervisor
against a small fake `llama-server`, so none of them need a real model. The one
test that does is behind a build tag:

```sh
TEST_MODEL_PATH=/path/to/model.gguf go test -tags integration -race -v ./internal/host/...
```

## Changes

- Branch from `main` and open a pull request; do not commit to `main`.
- Write commit messages in the conventional style: `feat:`, `fix:`, `docs:`,
  `test:`, `perf:`, `chore:`, with a short imperative summary.
- Add a test with every fix. A bug fix should come with a test that fails
  without it.
- Use the terms in [CONTEXT.md](CONTEXT.md) (Model, Instance, Supervisor, Slot,
  Tuning, Pin, Fingerprint) in code, issues and docs.
- Record decisions that change behaviour in an ADR under `docs/adr/`.
