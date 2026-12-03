# Praxis

**Deterministic by default. Artificial intelligence when necessary. Human supervision when indispensable.**

Praxis is a modular Go orchestrator for supervised software development agents. It is designed to run coding and documentation tasks on Git repositories with strict financial fail-closed guards, isolated execution environments, independent deterministic validation, cryptographic evidence bundles, and mandatory human approval before any change is promoted.

---

## Motivation

AI coding agents are useful for bounded implementation and documentation tasks, but running them directly against a developer's host environment introduces avoidable risks: unintended edits outside scope, silent test weakening, unverified billing or paid API fallbacks, and opaque failures.

Praxis separates responsibilities cleanly:

- **Deterministic Go code** handles repository inventory, workspace export, AST and Git auditing, validation, diff hashing, recovery, and promotion.
- **Confined AI agents** operate only inside disposable workspaces without `.git` metadata or access to host credentials.
- **Independent validation** runs outside the agent's control, producing verifiable evidence bundles.
- **Human supervision** explicitly reviews and promotes approved candidates.

---

## Architecture

Praxis is structured as a lightweight, single-binary modular monolith written in Go (`linux/amd64`, standard library first, pure-Go SQLite via `modernc.org/sqlite`):

```text
cmd/praxis/           CLI entry point
internal/
  authz/              Authorization levels (N0–N2) and scope evaluation
  cli/                Subcommands (contribute, inventory, self-revalidate, self-promote, etc.)
  config/             Configuration loading and validation
  engine/             Task execution engine
  isolation/          Podman rootless backend (agents) & Bubblewrap offline sandbox (validation)
  project/            Project registration and validation
  provider/           Provider-agnostic contract, financial fail-closed gate, Antigravity CLI adapter
  selfcycle/          End-to-end supervised cycle, deterministic recovery, supervised promotion
  selfguard/          Protection of supervisor code, policies, and validator integrity
  storage/            Local SQLite persistence for projects, tasks, and events
  task/               Task state machine and transitions
  tools/              Deterministic tools (Git repository inventory, bounded command execution)
  validator/          Independent Go, Python, and documentation validators + evidence manifests
  workspace/          Isolated Git worktree management
```

Detailed architectural documentation is available in [`docs/architecture/overview.md`](docs/architecture/overview.md), [`docs/architecture/security-model.md`](docs/architecture/security-model.md), and [`docs/decisions/README.md`](docs/decisions/README.md).

---

## Implemented Features

- **Provider-agnostic contract & financial fail-closed gate (`internal/provider`):**
  - Blocks paid API key fallbacks and ambiguous billing states by default.
  - Integrates with the official **Antigravity CLI** (`agy --print=...`, `--output-format json`, `--sandbox`, ephemeral `--settings '{"useG1Credits":false}'`).
  - Preserves sanitized diagnostics and provider responses (redacting tokens, API keys, and cookies).
- **Confinement & isolation (`internal/isolation`, `internal/workspace`):**
  - Agents run inside rootless **Podman** containers (`PodmanRootlessBackend`) with read-only rootfs, resource limits (memory, PIDs, CPU), dedicated auth profile mount, and a disposable exported workspace containing only Git-tracked files (no `.git` directory).
  - Independent code validation runs offline inside **Bubblewrap** (`bwrap`).
- **Independent deterministic validation (`internal/validator`):**
  - **Go profile (`go`):** `gofmt`, `go vet`, incremental NDJSON `go test -json`, `go test -race`, `go build`, plus Go AST inspection against test removal or `t.Skip` injection.
  - **Python profile (`python`):** Python AST inspection, syntax validation, offline `unittest`/`pytest` under Bubblewrap with read-only virtualenv mounts.
  - **Documentation profile (`documentation`):** Language-agnostic Markdown validation verifying structure, required sections, local links, and file/line-range references directly against the authorized Git baseline without executing target project code.
- **Deterministic repository inventory (`praxis inventory`):**
  - Read-only Git repository inspection classifying files, extensions, directories, categories, and optional SHA-256 hashes without executing target code.
- **Persistent project registry & operational queue (Phase 2.0):**
  - XDG Base Directory layout (`~/.config/praxis`, `~/.local/share/praxis` for SQLite DB, worktrees, evidence bundles, reports, auth profiles, and approval ledgers with `0700`/`0600` permissions).
  - Full project lifecycle CLI (`praxis project add|list|show|update|disable|enable`), persistent task CLI (`praxis task add|list|show|cancel|retry`), and SQLite-backed operational queue (`praxis queue list|status|run [-once] [-dry-run] [-json]`) with atomic single-task claiming, dependency ordering, and crash recovery.
- **Reusable deterministic tools, per-project cache, and pre-inference context preparation (Phase 2.1):**
  - Closed, auditable built-in tool catalog (`praxis tool list|show|run`) covering Git (`git.repo.inventory`, `git.history`, `git.diff.summary`), bounded filesystem (`fs.search`, `fs.read_range`), static analysis (`go.symbols`, `python.symbols` via isolated `python3 -I -S -B` AST without executing target code, `doc.references`), and safe GameMaker inspection (`gamemaker.inspect` for `.yyp`/`.yy` metadata, object hierarchies, GML events, virtual folders, and missing declared files).
  - Persistent per-project deterministic `ToolCache` (`0700`/`0600`) keyed by project, baseline commit, tool ID/version, parameters, and schema version — explicitly separated from provider token caches.
  - Provider-agnostic `ContextBuilder` (`praxis tool context` and integrated into `praxis queue run`) with explicit byte/file/line/duration budgets, scope/protected-scope enforcement, symlink/hardlink/binary/size rejection, secret redaction, untrusted-input notice, working-tree content digest invalidation, verifiable delivery to the implementer, and canonical `BundleHash`.
- **Dynamic model discovery, read-only quota observation, and deterministic selection (Phase 2.2):**
  - Provider-agnostic `ModelDiscoverer` and `QuotaObserver` contracts (`internal/provider/discovery.go`), with zero-inference Antigravity CLI parsers (`agy models`, `agy usage --json`) and SQLite v4 persistent catalog (`provider_snapshots`, `model_catalog`, `quota_observations`, `model_performance`, `selection_decisions`).
  - Deterministic `T0`–`T4` task classifier, configurable operational profiles (`economy`, `balanced`, `performance`, `maximum_quality`, `overnight`), and fail-closed `SelectModel` engine (`internal/selector`) enforcing shared quota groups, model/effort compatibility, observed-only performance evidence, and zero paid fallback.
  - Operational CLI: `praxis provider list|refresh`, `praxis model list|show|history|recommend`, and `praxis quota status|refresh`.
- **Operational planning, DAG decomposition, prompt generation, and queue materialization (Phase 2.3):**
  - Versioned DAG plans (`praxis.plan.v1`) persisted in SQLite v5 (`plans`, `plan_subtasks`) with cycle/limit/policy validation, 9 reusable deterministic templates (`internal/planner`), provider-agnostic `AIPlanner` contract (tested with `SimulatedAIPlanner`), versioned `PromptBuilder` (`praxis.prompt.v1`) separating trusted instructions from untrusted project content, safe deduplication/grouping, and supervised model-bootstrap maturity tracking.
  - Transactional, idempotent materialization into the existing SQLite queue (`praxis plan create|list|show|validate|approve|enqueue|status|cancel`) with cascade dependency blocking, baseline drift detection (`baseline_mismatch`), and fail-closed blocking of downstream steps when an intermediate code-modifying candidate awaits human integration.
- **Controlled operational grants, overnight scheduling, binary integrity guard, and daily reports (Phase 2.4):**
  - Explicit, finite, revocable operational grants (`praxis grant create|list|show|revoke`) persisted in SQLite v6 with canonical `GrantHash`, atomic `BudgetReservation` surviving supervisor crashes as `uncertain_consumed` (never auto-released), and fail-closed contractual/financial gates.
  - Midnight-crossing operational scheduler (`praxis schedule configure|status|run|pause|resume`) with IANA timezone support, minimum quota reserve checks, reset-confirmation requirement, VPS 4 GB resource limits, provider binary rotation detection (`ProviderBinaryFingerprint`), controlled N4 local-only auto-integration (`explicitly_authorized_auto_integration` with `plan_lineage` advancement), and consolidated daily reports (`praxis report daily|show` in text, Markdown, or JSON).
- **Supervised lifecycle (`internal/selfcycle`):**
  - Single-run execution fingerprints binding project, canonical repository path, baseline commit, scope, prompt hash, validation profile/policy, model/effort, timeout, and backend spec.
  - Deterministic candidate recovery without re-running inference (`praxis self-revalidate`).
  - Human-approved local promotion with cryptographic provenance trailers and anti-reuse approval ledger (`praxis self-promote`).

---

## Installation & Build

### Prerequisites

- **Go 1.26+**
- **Git**
- Optional (required only for real confined agent execution and offline sandboxed validation on Linux):
  - **Podman** (rootless mode) for `PodmanRootlessBackend`
  - **Bubblewrap (`bwrap`)** for offline Go/Python validation

### Build from Source

```bash
git clone https://github.com/Nosremekk/Praxis.git
cd Praxis
go build -o ./praxis ./cmd/praxis
```

### Run Tests

```bash
go fmt ./...
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
```

Host-dependent real Bubblewrap tests are opt-in and skipped unless explicitly enabled on a Linux host with unprivileged user namespaces:

```bash
PRAXIS_REAL_BWRAP_TEST=1 go test -v -count=1 ./internal/validator -run TestPythonProfile_RealBubblewrapIsolation
```

---

## Command Examples

```bash
# Show version and available commands
./praxis version
./praxis help

# Inspect a Git repository read-only (deterministic inventory)
./praxis inventory -repo /path/to/repo -include-hashes

# List and run built-in deterministic tools, or prepare a bounded context bundle
./praxis tool list
./praxis tool show -id gamemaker.inspect
./praxis tool run -id git.repo.inventory -repo /path/to/repo -input '{"include_files":true}' -json
./praxis tool context -project my-project -repo /path/to/repo -objective "Document architecture" -scope docs/ -json

# Refresh provider metadata (models + quotas, zero inference) and run dry-run model recommendation
./praxis provider list
./praxis provider refresh -provider antigravity-cli -json
./praxis model list -include-removed
./praxis quota status
./praxis model recommend -title "Refactor architecture" -profile go -op-profile overnight -financial-mode existing_subscription -json

# Create, validate, approve, and materialize a DAG plan into the operational queue (zero inference)
./praxis plan create -project my-project -objective "Investigar problemas de desempenho, implementar melhorias justificadas por medições e validar ausência de regressões." -dry-run -json
./praxis plan list -project my-project
./praxis plan validate -id <plan_id>
./praxis plan approve -id <plan_id> -approved-by <your-name>
./praxis plan enqueue -id <plan_id>
./praxis plan status -id <plan_id>

# Configure overnight schedule, manage operational grants, and inspect daily reports (no auto-daemon)
./praxis grant create -id grant-01 -project my-project -authorized-by <your-name> -max-auth 2 -expires-in 12h -max-ai-calls 10
./praxis schedule configure -timezone America/Sao_Paulo -window-start 23:00 -window-end 07:00 -min-quota 10 -max-ai-calls 10 -profile overnight
./praxis schedule run -dry-run -json
./praxis report daily -format markdown

# Inspect local isolation capabilities (Bubblewrap, namespaces, cgroups)
./praxis isolation

# Plan a supervised external contribution (dry-run, zero inference)
./praxis contribute \
  -dry-run \
  -project my-project \
  -repo /path/to/repo \
  -task-id doc-001 \
  -objective "Technical architecture documentation" \
  -scope docs/architecture.md \
  -prompt-file prompt.md \
  -profile documentation \
  -model gemini-4-carbon-high \
  -timeout 600s \
  -dedicated-home ~/.local/share/praxis/profiles/antigravity

# Verify promotion eligibility of an approved candidate (dry-run)
./praxis self-promote \
  -dry-run \
  -repo /path/to/repo \
  -source-evidence /path/to/evidence/val-... \
  -source-worktree /path/to/worktree \
  -manifest-hash <sha256> \
  -candidate-hash <sha256> \
  -approved-by <your-name>
```

---

## Security & Authorization Model

- **Fail-closed financial protection:** Praxis never enables paid API fallbacks or bypasses provider quota limits. Real inference requires explicit single-run flags (`-authorize-real-inference`, `-confirm-no-paid-fallback`, `-authorize-fingerprint`, and explicit residual risk acceptance).
- **Supervisor self-protection (`SelfGuard`):** Candidates cannot silently modify supervisor security, validation, or policy components.
- **No unrestricted flags:** Dangerous flags such as `--dangerously-skip-permissions` are prohibited.
- **Human-in-the-loop promotion:** Technical validation (`approved_technical`) never auto-merges or pushes; promotion requires explicit human authorization linked to the manifest, candidate, and diff SHA-256 hashes.

See [`SECURITY.md`](SECURITY.md) for full details.

---

## Current Antigravity Integration

Praxis currently integrates with the **Antigravity CLI** (`agy 1.5.22`) over its non-interactive `--print` JSON transport inside rootless Podman containers. Both a real code contribution to Praxis itself and a real documentation contribution to an external GameMaker/GML repository have been validated and promoted under human supervision.

---

## Known Limitations

- **External billing confirmation:** Ephemeral `--settings '{"useG1Credits":false}'` is applied locally, but server-side billing state is not externally verifiable through CLI output (`confirmed_externally: "unknown"`).
- **Egress filtering:** Rootless Podman with `pasta` isolates host loopback but does not provide full domain-level egress filtering yet.
- **Non-interactive `accept-edits` mode:** Native file tools (`read_file`, `write_file`, `edit_file`) work non-interactively, while shell commands (`run_command`) are canceled in non-interactive `accept-edits` mode.
- **Structural vs. semantic validation:** In the `documentation` profile, `approved_technical` proves structural integrity and baseline reference validity; architectural and editorial accuracy still require human review.

---

## Roadmap

### Completed (Phases 1.0–2.4 — Operational MVP Complete)
- Modular Go foundation, SQLite persistence (migrations v1–v6), XDG persistent directories, Podman/Bubblewrap isolation, independent Go/Python/documentation validators, deterministic inventory, persistent project/task registry, operational queue (`praxis queue`), reusable deterministic tool catalog (`praxis tool`), per-project deterministic `ToolCache` with working-tree digest invalidation, provider-agnostic `ContextBuilder`, dynamic model/quota catalog (`praxis provider|model|quota`), deterministic `T0`–`T4` task classifier & model selector (`internal/selector`), DAG planner, 9 deterministic templates, automatic `PromptBuilder`, transactional plan materialization (`praxis plan`), revocable operational grants (`praxis grant`), midnight-crossing scheduler (`praxis schedule`), provider binary integrity guard, controlled N4 local-only integration lineage, consolidated daily reports (`praxis report`), first supervised self-contribution, and first supervised external contribution.

### Planned
- **3.0:** Experimental deployment on a 4 GB RAM Linux VPS (`systemd`/cgroups v2) — preparation checklist in [`docs/operations/vps-ubuntu2404-checklist.md`](docs/operations/vps-ubuntu2404-checklist.md).
- **3.1:** Private web interface for queues, diffs, reports, and human approvals.
- **3.2:** First supervised recurring overnight routine.
- **4.0:** **Praxis Skills & Project Health** — extensible library of reusable engineering skills (coverage, mutation, SAST, complexity, dead code, benchmarks, architecture) with mandatory per-project health baselines, before/after comparison, explicit `passed|failed|unavailable|not_applicable|not_executed` states, and protected quality gates.

See [`docs/roadmap.md`](docs/roadmap.md) for details.

---

## License

MIT License — see [`LICENSE`](LICENSE).
