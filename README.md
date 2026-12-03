# Praxis

Praxis is an experimental autonomous software-engineering agent orchestrator written in Go (`linux/amd64`). It is designed as a modular, low-overhead, vendor-agnostic monolith built around a single operational principle:

> **Deterministic by default. Artificial intelligence when necessary. Human supervision when indispensable.**

Praxis prioritizes deterministic local tooling for inspection, context preparation, model routing, and independent validation, reserving AI inference for bounded, explicitly authorized tasks inside isolated containers.

---

## Status and Scope

- **Current development version:** `0.1.0-dev` (proposed first alpha release: `v0.1.0-alpha.1`, tag pending explicit owner authorization).
- **Phase 2 (Local Orchestration MVP):** Completed and validated through three end-to-end local experiments (A, B, and C) on Fedora with Podman rootless, Bubblewrap, and `antigravity-cli`.
- **Phase 3.0 (VPS Deployment on Ubuntu 24.04 / 4 GB RAM):** Planned; not yet executed.

---

## Core Architecture

Praxis separates orchestration, agent execution, independent validation, and promotion into distinct trust boundaries:

1. **Deterministic Supervisor (`cmd/praxis`, `internal/cli`, `internal/storage`, `internal/scheduler`):**
   - Persists projects, plans, tasks, model catalog, quota observations, operational grants, atomic budget reservations, and commit lineage in local SQLite (`modernc.org/sqlite`, WAL mode, exclusive lock, XDG directories under `0700`/`0600`).
   - Enforces concurrency = 1, dependency ordering, crash recovery (`RecoverInterrupted` and `MarkOrphanReservationsUncertain`), and fail-closed financial controls (no paid API key fallback).
2. **Deterministic Tool Catalog and Context Preparation (`internal/tools`, `internal/planner`, `internal/selector`):**
   - Runs read-only local tools (`git.repo.inventory`, `git.history`, `git.diff.summary`, `fs.search`, `fs.read_range`, `go.symbols`, `python.symbols`, `doc.references`, `gamemaker.inspect`) with working-tree-aware caching (`ToolCache`).
   - Builds bounded, secret-redacted `ContextBundle` payloads (`BundleHash`) and versioned implementation prompts (`praxis.prompt.v2`) separating trusted supervisor instructions from untrusted repository content.
   - Classifies tasks deterministically (`T0`–`T4`), applies configurable category timeout policies (`T1` 10m/30m, `T2` 20m/60m, `T3` 40m/120m, `T4` 60m/180m), and selects models from dynamically discovered provider metadata and quota observations.
3. **Confined Agent Execution (`internal/isolation`, `internal/selfcycle`, `internal/provider`):**
   - Exports a disposable copy of the candidate `git worktree` **without `.git` metadata** into a rootless Podman container (`--read-only`, `--cap-drop=ALL`, `--security-opt=no-new-privileges`, isolated `pasta` network without host loopback, memory/CPU/PID limits, dedicated OAuth profile directory).
   - Separates startup (`30s`), provider implementation (`--print-timeout`), shutdown/cleanup (`15s`), and independent validation budgets.
   - Zero automatic AI retries; preserves delivered prompts, sanitized provider responses, and telemetry across approved, rejected, and failed runs.
4. **Independent Validation and Controlled Promotion (`internal/validator`, `internal/selfcycle`, `internal/selfguard`):**
   - Validates candidate worktrees independently against a signed Git baseline using offline Bubblewrap sandboxing (`gofmt`, `go vet`, `go test -json`, Python `unittest`/`pytest` AST checks, or Markdown/reference checks for `documentation`).
   - Protects supervisor files and test suites (`SelfGuard` + project `protected_scopes`).
   - Integrates approved candidates (`verdict=approved_technical`, non-simulated) locally via strict patch application with cryptographic provenance trailers, anti-replay ledger (`promotion-ledger.json`), persistent SQLite reconciliation (`self-promote -reconcile`), and optional N4 auto-integration when explicitly authorized by an active operational grant.

---

## Authorization Levels (N0–N5)

Authorization level is strictly orthogonal to task priority:

| Level | Name | Permitted Capabilities | Status |
| :--- | :--- | :--- | :--- |
| **N0** | Observe | Read-only repository inspection, inventory, symbol extraction, reporting | Implemented |
| **N1** | Prepare | Non-destructive local preparation, planning, context bundling | Implemented |
| **N2** | Dev Local | Isolated worktree edits + independent validation; requires explicit human approval for local promotion | Implemented and validated (Exp B) |
| **N3** | Local Commit (Branch) | Local branch commit without modifying primary branch | Modeled |
| **N4** | Local Auto-Integration | Automatic local commit on target branch under an active, finite, revocable `OperationalGrant` (`explicitly_authorized_auto_integration`, non-documentation profiles only) | Implemented and validated (Exp C) |
| **N5** | Remote / Deploy | `git push`, PR creation, infrastructure changes, production deployment | Prohibited for automated execution |

---

## Validated Capabilities vs. Planned Work

### Validated in Phase 2 (Local Experiments A, B, and C)

Full evidence summary and technical debt ledger: [docs/operations/phase-2-experiments-report.md](docs/operations/phase-2-experiments-report.md).

- **Experiment A (Deterministic Queue):**
  - Disposable Git repo executed through the real CLI (`plan-exp-a`, 2/2 deterministic tasks `st-1-inventory` and `st-2-symbols` succeeded).
  - Zero AI inferences, zero budget reservations, state persisted across restarts.
- **Experiment B (Supervised Real Documentation Contribution + Human Promotion + Reconciliation):**
  - Repository: disposable Go project, scope `docs/architecture.md`, model `gemini-4-carbon-high`.
  - Iterative operational hardening across `plan-exp-b` (rejected `DOC_NO_CHANGES` -> led to `PromptBuilder v2` and telemetry preservation), `plan-exp-b-v2` (window budget guard -> led to dry-run budget preflight), and `plan-exp-b-v3` (60s timeout -> led to configurable T0–T4 deadlines).
  - Final run `plan-exp-b-v4--st-2-doc-write` (`10m` explicit timeout) produced `verdict=approved_technical`, was reviewed and promoted locally by the owner (`commit a0b2353034a4171d62ad310f3c22dd874fb633c1`), and reconciled persistently (`task=succeeded`, `plan=completed`).
- **Experiment C (Unattended Scheduler Execution + Autonomous N4 Local Integration):**
  - Disposable Go project (`internal/name/normalize.go` authorized; `internal/name/normalize_test.go` with 10 table-driven edge cases protected).
  - Executed via `praxis schedule run -once -mode unattended` under `grant-exp-c-n4-001` (`N4`, `explicitly_authorized_auto_integration`, `max-ai-calls=1`, `20m` explicit timeout, `paid_fallback=false`).
  - Requested model: `gemini-4-carbon-low` (`observed_model=unknown`, `identity_confirmed=false`), category `T2`, total duration `1m53.169830828s` (`provider_duration_ms=101001`), `19,336` total tokens (`18,416` input + `920` output) and `30,054` `cache_read_tokens` reported separately.
  - Independent validation passed: `gofmt`, `go vet`, and `go test -json` (`11/11` — 1 root test + 10 protected subtests; `race` and `build` not executed in default Go profile).
  - Automatically promoted locally to `main` (`commit d2dac0d53ec82a53bfd1e72c43c8162f64a8d406`), lineage recorded, `plan-exp-c` transitioned to `completed (2/2)`, 1 budget reservation `confirmed_consumed`.

### Planned (Not Yet Implemented or Validated)

- **Phase 3.0:** Unattended deployment on Ubuntu 24.04 VPS (4 GB RAM, coexistence with Lectoria, `systemd`/cgroups v2, Tailscale). See [docs/operations/vps-ubuntu2404-checklist.md](docs/operations/vps-ubuntu2404-checklist.md).
- **Phase 3.1:** Private web interface (loopback + VPN) for queue inspection, diffs, and approvals.
- **Phase 3.2:** Recurring overnight supervised maintenance routines.
- **Phase 4.0:** Extensible engineering skills and project health baselines (`Praxis Skills`).
- **Additional providers:** Codex or other CLI/ACP providers (architecture is vendor-agnostic, currently only `antigravity-cli` is implemented and tested).

---

## Requirements and Installation

### Prerequisites (`linux/amd64`)

- Go `1.24+` (developed and tested on Go `1.26`)
- `git` (`>= 2.40` with `worktree` support)
- `podman` (rootless, `>= 4.9` / `5.x`) with `pasta` (`passt`) for agent confinement
- `bwrap` (`bubblewrap`) for offline independent validation
- Official provider CLI (currently `antigravity-cli` / `agy`) with a dedicated OAuth profile directory (never the host `$HOME`)

### Build and Test

```bash
git clone https://github.com/Nosremekk/Praxis.git
cd Praxis

go fmt ./...
go vet ./...
go test -count=1 ./...
go test -race -count=1 ./...
go build -o ./praxis ./cmd/praxis
```

---

## CLI Usage Examples

All commands and flags below are verified directly against the current implementation (`./praxis`).

### 1. Register a Project and Inspect Deterministically

```bash
./praxis project add \
  -id my-proj \
  -name "My Go Project" \
  -path /path/to/repo \
  -branch main \
  -max-auth 2 \
  -profile go \
  -scopes internal/pkg/file.go \
  -protected-scopes internal/pkg/file_test.go \
  -tools git.repo.inventory,go.symbols,go.test,git.diff.summary \
  -provider antigravity-cli \
  -model gemini-4-carbon-low \
  -promotion-policy human_approval_required \
  -git

./praxis project list
./praxis tool list
```

### 2. Refresh Provider Catalog and Quotas (Metadata Only, Zero Inference)

```bash
./praxis provider refresh -provider antigravity-cli -json
./praxis quota refresh -provider antigravity-cli -json
./praxis model list -provider antigravity-cli
```

### 3. Plan, Approve, and Enqueue Work

```bash
./praxis plan create \
  -id plan-001 \
  -project my-proj \
  -template localized_fix \
  -objective "Fix normalization edge cases in internal/pkg/file.go" \
  -scope internal/pkg/file.go \
  -model gemini-4-carbon-low \
  -timeout 20m \
  -json

./praxis plan approve -id plan-001 -approved-by owner
./praxis plan enqueue -id plan-001
./praxis queue list
```

### 4. Configure Operational Window and Finite Grant

```bash
./praxis schedule configure \
  -timezone America/Sao_Paulo \
  -window-start 23:00 \
  -window-end 07:00 \
  -min-quota 10 \
  -max-ai-calls 1 \
  -profile balanced \
  -promotion-policy human_approval_required \
  -json

./praxis grant create \
  -id grant-001 \
  -project my-proj \
  -authorized-by owner \
  -max-auth 2 \
  -scopes internal/pkg/file.go \
  -protected-scopes internal/pkg/file_test.go \
  -providers antigravity-cli \
  -models gemini-4-carbon-low \
  -max-ai-calls 1 \
  -max-tasks 2 \
  -max-duration 2h \
  -expires-in 2h \
  -timezone America/Sao_Paulo \
  -window-start 23:00 \
  -window-end 07:00 \
  -financial-mode existing_subscription \
  -contractual-confirmed \
  -promotion-policy human_approval_required \
  -profile balanced \
  -json
```

### 5. Preflight Dry-Run and Supervised Execution

```bash
# Run deterministic subtasks first (zero AI)
./praxis queue run -once -supervisor-root . -json

# Preflight dry-run with active offline confinement check (zero AI, zero budget reservation)
./praxis queue run -once -dry-run -verify-confinement \
  -mode supervised \
  -supervisor-root . \
  -grant grant-001 \
  -dedicated-home /path/to/dedicated/antigravity-profile \
  -image localhost/praxis-antigravity-agent:bookworm-slim \
  -image-digest sha256:<IMAGE_DIGEST> \
  -json

# Execute with explicit authorization bound to execution_fingerprint from dry-run
./praxis queue run -once \
  -mode supervised \
  -supervisor-root . \
  -grant grant-001 \
  -dedicated-home /path/to/dedicated/antigravity-profile \
  -image localhost/praxis-antigravity-agent:bookworm-slim \
  -image-digest sha256:<IMAGE_DIGEST> \
  -authorize-real-inference \
  -confirm-no-paid-fallback \
  -authorize-fingerprint <EXECUTION_FINGERPRINT> \
  -accept-risks dedicated_profile_tool_access,no_egress_filtering,lan_access_possible,shared_kernel_rootless,internal_sandbox_unverified_for_edits,edit_mode_unverified_non_interactive,no_external_billing_confirmation \
  -json
```

### 6. Human Promotion and Persistent Reconciliation

```bash
# Inspect promotion candidate without modifying target repository
./praxis self-promote -dry-run \
  -repo /path/to/repo \
  -source-evidence /path/to/evidence/val-... \
  -source-worktree /path/to/worktrees/... \
  -manifest-hash <MANIFEST_SHA256>

# Promote locally with explicit human approval (also synchronizes SQLite state)
./praxis self-promote -authorize-promotion \
  -repo /path/to/repo \
  -source-evidence /path/to/evidence/val-... \
  -source-worktree /path/to/worktrees/... \
  -manifest-hash <MANIFEST_SHA256> \
  -candidate-hash <CANDIDATE_SHA256> \
  -diff-sha256 <DIFF_SHA256> \
  -approved-by owner \
  -approval-ledger /path/to/promotion-ledger.json

# Reconcile an already-committed local promotion with SQLite (idempotent, zero new commits)
./praxis self-promote -reconcile -authorize-reconcile \
  -repo /path/to/repo \
  -commit <INTEGRATED_COMMIT_SHA> \
  -source-evidence /path/to/evidence/val-... \
  -source-worktree /path/to/worktrees/... \
  -manifest-hash <MANIFEST_SHA256> \
  -candidate-hash <CANDIDATE_SHA256> \
  -diff-sha256 <DIFF_SHA256> \
  -approval-ledger /path/to/promotion-ledger.json
```

---

## Documentation

- [docs/roadmap.md](docs/roadmap.md) — Incremental development roadmap (Phases 1.0–4.0)
- [docs/operations/phase-2-experiments-report.md](docs/operations/phase-2-experiments-report.md) — Verified results of Experiments A, B, and C, known limitations, technical debt, and `v0.1.0-alpha.1` release proposal
- [docs/operations/vps-ubuntu2404-checklist.md](docs/operations/vps-ubuntu2404-checklist.md) — Phase 3.0 operational deployment plan for Ubuntu 24.04 (4 GB RAM)
- [docs/architecture/overview.md](docs/architecture/overview.md) — Modular monolith architecture
- [docs/architecture/security-model.md](docs/architecture/security-model.md) — Threat model and fail-closed controls
- [docs/decisions/README.md](docs/decisions/README.md) — Architecture Decision Records (ADRs)
- [CHANGELOG.md](CHANGELOG.md) — Version history and proposed alpha release notes
- [SECURITY.md](SECURITY.md) — Security policy and vulnerability reporting
- [CONTRIBUTING.md](CONTRIBUTING.md) — Contribution guidelines

---

## License

MIT License. See [LICENSE](LICENSE).
