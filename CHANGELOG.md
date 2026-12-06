# Changelog

All notable changes to Praxis are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and Praxis adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [Unreleased] — Phase 3.0.5.1 Adversarial Confinement & Resource Probes + Phase 3.0.3.1 Portability + Proposed `v0.1.0-alpha.1`

### Fixed & Added (Phase 3.0.5.1 — Portable Adversarial Probes & No-False-Positive Verification)

- **Portable Real-Podman Test Configuration:** Parameterized `TestPodmanBackend_RealSecuritySuite` and `TestPodmanBackend_RealAgyModels` via `PRAXIS_REAL_PODMAN_TEST=1`, `PRAXIS_TEST_IMAGE`, `PRAXIS_TEST_IMAGE_DIGEST`, `PRAXIS_TEST_MEMORY_MB`, `PRAXIS_TEST_PIDS_MAX`, `PRAXIS_TEST_CPUS`, and `PRAXIS_TEST_TIMEOUT` with fail-closed validation (no automatic image pulls).
- **No-False-Positive Adversarial Sentinel Probes (`internal/isolation/adversarial.go`):** Separated container boot proof, positive control inside `/workspace`, explicit prohibited operation (`dir_list`, `file_read`, `file_write`, `ro_write`), sentinel integrity check, and cleanup confirmation so infrastructure/timeout failures report `infrastructure_error` instead of passing silently.
- **Host Loopback Isolation, cgroups v2 Inspection & Explicit Skips:** Verified TCP loopback isolation against host listeners under `NetworkDisabled` and `NetworkIsolatedPasta`, logged effective container `cgroups v2` limits (`pids.max`, `memory.max`, `cpu.max`), synchronized cancellation/timeout tests after container boot, and replaced silent returns in optional Podman/Bubblewrap real tests with explicit `t.Skip`/`t.Skipf`.


### Fixed (Phase 3.0.3.1 — Linux Portability & Independent Installation)

- **Dedicated Git Identity & Safe Commit Rollback:** `PromoteApprovedCandidate` now validates explicit Git identity (`-git-author-name`/`-git-author-email`, `PRAXIS_GIT_AUTHOR_NAME`/`PRAXIS_GIT_AUTHOR_EMAIL`, or repository `--local` config) before patching, never relying on global `~/.gitconfig`, and rolls back staged/applied files cleanly without consuming approval ledger entries if `git commit` fails.
- **Trusted External Toolchain Discovery & Minimal Bubblewrap Mounts:** `internal/tools/executor.go` supports versioned Go toolchains outside `/usr` (`/opt/praxis/bin`, `PRAXIS_TRUSTED_BIN_DIRS`, `PRAXIS_TRUSTED_TOOLCHAIN_DIRS`) with strict canonical symlink, ownership, non-world-writable, and anti-workspace-substitution checks; mounts only `GOROOT`, trusted bin dir, and read-only `GOMODCACHE` inside Bubblewrap (never `/opt` wholesale), enforcing `GOPROXY=off`, `GOSUMDB=off`, `GOTOOLCHAIN=local`, and validated `GOMAXPROCS`.
- **POSIX Shell JSON Fixture Portability:** Replaced non-portable `echo` with `\n` escapes by `printf '%s\n'` in test fake binaries so fixtures work identically under Ubuntu `dash` and Fedora `bash`.
- **Podman Without SELinux & Explicit CGO/`-race` Diagnostics:** `PodmanRootlessBackend` omits SELinux `:Z`/`:z` mount suffixes when SELinux is disabled on the host (e.g., Ubuntu 24.04 with AppArmor); `validator.RunOfficialValidation` reports an explicit failure diagnostic when `RunRace=true` is requested with `CGO_ENABLED=0` or no C compiler.

---

## Proposed `v0.1.0-alpha.1`

> **Release proposal status:** Pending explicit owner authorization to create the Git tag `v0.1.0-alpha.1` and publish a GitHub Release. Compatible with `internal/version/version.go` (`0.1.0-dev` -> `0.1.0-alpha.1`).

### Added

- **Persistent Project Registry and Operational Queue (Phase 2.0):**
  - XDG-compliant local storage (`0700`/`0600`), SQLite WAL persistence with exclusive lock, project/task/queue CLI (`praxis project`, `praxis task`, `praxis queue`), atomic claiming with concurrency = 1, dependency handling, and crash recovery.
- **Deterministic Tool Catalog and Context Builder (Phase 2.1):**
  - Closed auditable tool registry (`git.repo.inventory`, `git.history`, `git.diff.summary`, `fs.search`, `fs.read_range`, `go.symbols`, `python.symbols`, `doc.references`, `gamemaker.inspect`), working-tree-aware `ToolCache`, secret-redacted `ContextBundle` with `BundleHash`, and `praxis tool` CLI.
- **Dynamic Model Discovery, Quota Observation, and Deterministic Selection (Phase 2.2):**
  - Metadata-only discovery (`agy models`, `agy usage --json`), SQLite catalog preserving historical models and observed efficiency, `T0`–`T4` classification, operational profiles (`economy`, `balanced`, `performance`, `maximum_quality`, `overnight`), fail-closed `internal/selector`, and `praxis provider|model|quota` CLI.
- **DAG Planning, Decomposition, and Prompt Generation (Phase 2.3):**
  - Versioned DAG plans (`internal/planner`), 9 deterministic templates, agnostic `AIPlanner` contract, `PromptBuilder` with trusted/untrusted boundary separation, transactional materialization, dependency block propagation, and `praxis plan` CLI.
- **Real Queue Execution, Operational Grants, and Scheduling (Phases 2.4–2.5.1.1):**
  - Finite, revocable `OperationalGrant` persistence, atomic `BudgetReservation` surviving restarts as `uncertain_consumed`, overnight window scheduler, `ProviderBinaryFingerprint` rotation detection, `PodmanRootlessBackend` real queue integration, active offline confinement verification (`-verify-confinement`), morning reports (`praxis report`), and `praxis grant|schedule` CLI.
- **Traceability, Operational Prompt Contract, and Budget Preflight (Phase 2.5.2.1):**
  - `PromptBuilder v2` (`praxis.prompt.v2`) with explicit file-persistence contract, `.git`-omission notice, and runtime tools boundary separating internal Praxis tools from native agent tools.
  - Documentation read-scope inclusion of non-protected source files in `ContextBuilder`.
  - Byte-for-byte delivered prompt preservation (`0600`), separate original/sanitized SHA-256, full provider response and telemetry preservation across approved/rejected/failed runs, `planned_category` vs `effective_category` tracking, and read-only grant/window budget preflight in `-dry-run`.
- **Configurable Task Execution Deadlines (Phase 2.5.2.2):**
  - Category timeout policy (`T0` tool-specific; `T1` 10m/30m; `T2` 20m/60m; `T3` 40m/120m; `T4` 60m/180m) with explicit precedence (`task_override > plan_override > project_override > category_default`) and `-timeout` flag on `praxis plan create`.
  - Separated startup (`30s`), implementation (`--print-timeout`), shutdown/cleanup (`15s`), and independent validation (`2m` doc / `5m` code) deadlines, exposed in preflight and bound into `execution_fingerprint`.
- **Persistent Promotion Sync, Cryptographic Reconciliation, and N4 Auto-Integration (Phase 2.5.3):**
  - `praxis self-promote` automatically synchronizes SQLite task state, `plan_lineage`, dependent unblocking, and aggregate plan state (`completed`).
  - Idempotent cryptographic reconciliation (`praxis self-promote -reconcile`) verifying evidence bundle, candidate worktree, diff hash, approval ledger, parent commit, `Praxis-*` trailers, and committed file contents without creating duplicate commits or running AI.
  - Complete N4 automatic local promotion path in `queue_real.go` with just-in-time grant re-validation, semantic profile guard (excluding `documentation`), and dual scheduler + grant window enforcement in `unattended` mode.

### Validated (Phase 2 Local Experiments)

- **Experiment A:** Deterministic queue execution (2/2 tasks, 0 AI inferences).
- **Experiment B:** Supervised real documentation contribution (`gemini-4-carbon-high`, `approved_technical`), human local promotion (`a0b2353034a4171d62ad310f3c22dd874fb633c1`), and persistent reconciliation (`plan-exp-b-v4` `completed`).
- **Experiment C:** Unattended scheduler execution (`grant-exp-c-n4-001`, `gemini-4-carbon-low`, `T2`, `113.17s`, `19,336` total tokens + `30,054` `cache_read_tokens`), independent Go validation (`11/11` including 10 protected table subtests), and autonomous N4 local integration (`d2dac0d53ec82a53bfd1e72c43c8162f64a8d406`, `plan-exp-c` `completed 2/2`).

---

## Foundation (Phases 1.0–1.7)

- Modular Go monolith architecture, ADRs (`docs/decisions/`), fail-closed financial controls, `PodmanRootlessBackend` + Bubblewrap isolation, independent Go/Python/Documentation validators, `SelfGuard`, supervised Project Self contribution (`7fd2d175`), first external contribution (`5fad6792`), open-source repository scaffolding, and GitHub Actions CI.
