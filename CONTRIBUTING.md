# Contributing to Praxis

Praxis follows a strict **Deterministic First** engineering philosophy:

> Deterministic by default. Artificial intelligence when necessary. Human supervision when indispensable.

## Engineering Guidelines

1. **Standard library first:** Prefer Go's standard library (`log/slog`, `flag`, `encoding/json`, `context`, `os/exec`, `testing`). Do not introduce third-party dependencies in `go.mod` without clear technical justification and an ADR in `docs/decisions/`.
2. **No vaporware packages:** Only add packages under `internal/` when accompanied by real implementation and unit tests.
3. **Deterministic operations in Go:** Parsing, diffs, file checks, AST inspection, and validation belong in Go code, never in LLM prompts.
4. **Epistemological rigor:** Distinguish clearly between announced capabilities, validated behavior, and unknown states. Never invent metrics, endpoints, or provider guarantees.
5. **Security & financial fail-closed:** Never weaken `SelfGuard`, confinement checks, financial gates, or test assertions.

## Local Validation

Before opening a pull request, run:

```bash
go fmt ./...
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
go build ./cmd/praxis
```

All tests must pass without skipping regressions or disabling `-race`.

## Host-Dependent Isolation Tests

Tests that exercise real Bubblewrap (`bwrap`) or rootless Podman are opt-in and require a Linux host with unprivileged user namespaces:

```bash
PRAXIS_REAL_BWRAP_TEST=1 go test -v -count=1 ./internal/validator -run TestPythonProfile_RealBubblewrapIsolation
PRAXIS_REAL_BWRAP_TEST=1 go test -v -count=1 ./internal/selfcycle -run TestExternalPythonProject_RealBubblewrapEndToEnd
```

Continuous Integration runs purely deterministic tests without requiring provider credentials, AI inference, Podman, or Bubblewrap.
