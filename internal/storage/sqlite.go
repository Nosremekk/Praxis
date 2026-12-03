// Package storage implementa a persistência durável em SQLite (modernc.org/sqlite),
// migrações versionadas, exclusão mútua entre instâncias e recuperação segura.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"

	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/task"
)

var (
	ErrInstanceLockHeld = errors.New("another active praxis instance holds the storage lock")
)

// Options configura a abertura do SQLiteStore.
type Options struct {
	InstanceID  string
	SkipLock    bool // apenas para testes internos de ownership concorrente no nível de banco
	LeaseWindow time.Duration
}

// AttemptRecord representa um registro persistido de tentativa de execução.
type AttemptRecord struct {
	ID         int64         `json:"id"`
	TaskID     string        `json:"task_id"`
	Attempt    int           `json:"attempt"`
	FinalState task.State    `json:"final_state"`
	ExitCode   int           `json:"exit_code"`
	Duration   time.Duration `json:"duration"`
	Summary    string        `json:"summary"`
	RecordedAt time.Time     `json:"recorded_at"`
}

// EventRecord representa um evento estruturado persistido de uma tarefa.
type EventRecord struct {
	ID         int64     `json:"id"`
	TaskID     string    `json:"task_id"`
	EventType  string    `json:"event_type"`
	Message    string    `json:"message"`
	RecordedAt time.Time `json:"recorded_at"`
}

// ValidationRunRecord persiste metadados imutáveis de uma execução do validador independente.
type ValidationRunRecord struct {
	RunID         string    `json:"run_id"`
	TaskID        string    `json:"task_id"`
	ProjectID     string    `json:"project_id"`
	BaseCommit    string    `json:"base_commit"`
	CandidateHash string    `json:"candidate_hash"`
	Verdict       string    `json:"verdict"`
	BundleDir     string    `json:"bundle_dir"`
	ManifestHash  string    `json:"manifest_hash"`
	Simulated     bool      `json:"simulated"`
	Summary       string    `json:"summary"`
	RecordedAt    time.Time `json:"recorded_at"`
}

// SQLiteStore implementa task.Store e project.Store com persistência durável ACID.
type SQLiteStore struct {
	db          *sql.DB
	dbPath      string
	instanceID  string
	leaseWindow time.Duration
	lockFile    *os.File
}

// Open abre ou cria o banco SQLite com permissões restritivas, lock de instância e migrações.
func Open(ctx context.Context, dbPath string, opts Options) (*SQLiteStore, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, errors.New("sqlite dbPath cannot be empty")
	}
	if opts.InstanceID == "" {
		opts.InstanceID = fmt.Sprintf("praxis-%d-%d", os.Getpid(), time.Now().UTC().UnixNano())
	}
	if opts.LeaseWindow <= 0 {
		opts.LeaseWindow = 30 * time.Second
	}

	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("resolve db path: %w", err)
	}
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create db directory: %w", err)
	}

	var lockFile *os.File
	if !opts.SkipLock {
		lf, err := acquireFileLock(absPath + ".lock")
		if err != nil {
			return nil, err
		}
		lockFile = lf
	}

	db, err := sql.Open("sqlite", absPath)
	if err != nil {
		releaseFileLock(lockFile)
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Controle conservador de conexões adequado a monólito de baixo consumo e SQLite WAL.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	store := &SQLiteStore{
		db:          db,
		dbPath:      absPath,
		instanceID:  opts.InstanceID,
		leaseWindow: opts.LeaseWindow,
		lockFile:    lockFile,
	}

	if err := store.configurePragmas(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}
	if err := store.migrate(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}
	// Garante permissões restritivas (0600) nos arquivos do banco (.db, -wal, -shm).
	store.enforceStrictPermissions()

	if err := store.registerInstance(ctx); err != nil {
		_ = store.Close()
		return nil, err
	}

	return store, nil
}

func (s *SQLiteStore) enforceStrictPermissions() {
	for _, p := range []string{s.dbPath, s.dbPath + "-wal", s.dbPath + "-shm"} {
		if _, err := os.Stat(p); err == nil {
			_ = os.Chmod(p, 0o600)
		}
	}
}

// InstanceID retorna o identificador único desta instância proprietária.
func (s *SQLiteStore) InstanceID() string {
	return s.instanceID
}

// Close encerra a instância de forma graciosa (marcando-a inativa), fecha o SQLite e libera o lock.
func (s *SQLiteStore) Close() error {
	var firstErr error
	if s.db != nil {
		_, _ = s.db.Exec(`UPDATE executor_instances SET active = 0, updated_at = ? WHERE instance_id = ?`, time.Now().UTC().Format(time.RFC3339Nano), s.instanceID)
		if err := s.db.Close(); err != nil {
			firstErr = err
		}
	}
	releaseFileLock(s.lockFile)
	s.lockFile = nil
	return firstErr
}

// SimulateAbruptClose fecha o banco e libera o lock SEM marcar a instância como inativa nem limpar tarefas Running,
// útil exclusivamente para testar recuperação pós-queda.
func (s *SQLiteStore) SimulateAbruptClose() error {
	var firstErr error
	if s.db != nil {
		if err := s.db.Close(); err != nil {
			firstErr = err
		}
	}
	releaseFileLock(s.lockFile)
	s.lockFile = nil
	return firstErr
}

func (s *SQLiteStore) configurePragmas(ctx context.Context) error {
	pragmas := []string{
		`PRAGMA journal_mode = WAL`,
		`PRAGMA foreign_keys = ON`,
		`PRAGMA busy_timeout = 5000`,
		`PRAGMA synchronous = NORMAL`,
	}
	for _, p := range pragmas {
		if _, err := s.db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}
	return nil
}

func (s *SQLiteStore) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TEXT NOT NULL
		)
	`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	var current int
	_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current)

	if current < 1 {
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS executor_instances (
				instance_id TEXT PRIMARY KEY,
				pid INTEGER NOT NULL,
				active INTEGER NOT NULL,
				heartbeat_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS projects (
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				root_path TEXT NOT NULL,
				active INTEGER NOT NULL,
				max_auth_level INTEGER NOT NULL,
				allowed_tools_json TEXT NOT NULL,
				max_concurrent_tasks INTEGER NOT NULL,
				default_timeout_ns INTEGER NOT NULL,
				policies_json TEXT NOT NULL,
				git_repo INTEGER NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS tasks (
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				title TEXT NOT NULL,
				objective TEXT NOT NULL,
				kind TEXT NOT NULL,
				priority INTEGER NOT NULL,
				auth_level INTEGER NOT NULL,
				state TEXT NOT NULL,
				attempts INTEGER NOT NULL,
				max_attempts INTEGER NOT NULL,
				timeout_ns INTEGER NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				tool_id TEXT NOT NULL,
				tool_input_json TEXT NOT NULL,
				agent_request_json TEXT NOT NULL,
				result_json TEXT NOT NULL,
				evidence_refs_json TEXT NOT NULL,
				block_reason TEXT NOT NULL,
				owner_instance_id TEXT NOT NULL DEFAULT ''
			)`,
			`CREATE TABLE IF NOT EXISTS task_dependencies (
				task_id TEXT NOT NULL,
				depends_on_id TEXT NOT NULL,
				PRIMARY KEY (task_id, depends_on_id),
				FOREIGN KEY (task_id) REFERENCES tasks(id) ON DELETE CASCADE
			)`,
			`CREATE TABLE IF NOT EXISTS task_attempts (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				task_id TEXT NOT NULL,
				attempt INTEGER NOT NULL,
				final_state TEXT NOT NULL,
				exit_code INTEGER NOT NULL,
				duration_ns INTEGER NOT NULL,
				summary TEXT NOT NULL,
				recorded_at TEXT NOT NULL,
				FOREIGN KEY (task_id) REFERENCES tasks(id) ON DELETE CASCADE
			)`,
			`CREATE TABLE IF NOT EXISTS task_events (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				task_id TEXT NOT NULL,
				event_type TEXT NOT NULL,
				message TEXT NOT NULL,
				recorded_at TEXT NOT NULL,
				FOREIGN KEY (task_id) REFERENCES tasks(id) ON DELETE CASCADE
			)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("migration v1 failed: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (1, ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("record migration v1: %w", err)
		}
	}

	if current < 2 {
		if _, err := tx.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS validation_runs (
				run_id TEXT PRIMARY KEY,
				task_id TEXT NOT NULL,
				project_id TEXT NOT NULL,
				base_commit TEXT NOT NULL,
				candidate_hash TEXT NOT NULL,
				verdict TEXT NOT NULL,
				bundle_dir TEXT NOT NULL,
				manifest_hash TEXT NOT NULL,
				simulated INTEGER NOT NULL,
				summary TEXT NOT NULL,
				recorded_at TEXT NOT NULL
			)
		`); err != nil {
			return fmt.Errorf("migration v2 failed: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (2, ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("record migration v2: %w", err)
		}
	}

	if current < 3 {
		v3Stmts := []string{
			`ALTER TABLE projects ADD COLUMN target_branch TEXT NOT NULL DEFAULT 'main'`,
			`ALTER TABLE projects ADD COLUMN validation_profile TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE projects ADD COLUMN validation_env_json TEXT NOT NULL DEFAULT '{}'`,
			`ALTER TABLE projects ADD COLUMN allowed_scopes_json TEXT NOT NULL DEFAULT '[]'`,
			`ALTER TABLE projects ADD COLUMN protected_scopes_json TEXT NOT NULL DEFAULT '[]'`,
			`ALTER TABLE projects ADD COLUMN default_provider TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE projects ADD COLUMN default_model TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE projects ADD COLUMN promotion_policy TEXT NOT NULL DEFAULT 'human_approval_required'`,
			`ALTER TABLE tasks ADD COLUMN scope_json TEXT NOT NULL DEFAULT '[]'`,
			`ALTER TABLE tasks ADD COLUMN validation_profile TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE tasks ADD COLUMN requested_model TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE tasks ADD COLUMN operational_outcome TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE tasks ADD COLUMN started_at TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE tasks ADD COLUMN completed_at TEXT NOT NULL DEFAULT ''`,
		}
		for _, stmt := range v3Stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("migration v3 failed (%s): %w", stmt, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (3, ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("record migration v3: %w", err)
		}
	}

	if current < 4 {
		v4Stmts := []string{
			`CREATE TABLE IF NOT EXISTS provider_snapshots (
				snapshot_id TEXT PRIMARY KEY,
				provider_id TEXT NOT NULL,
				provider_version TEXT NOT NULL,
				kind TEXT NOT NULL,
				method TEXT NOT NULL,
				observed_at TEXT NOT NULL,
				parse_status TEXT NOT NULL,
				parse_error TEXT NOT NULL DEFAULT '',
				raw_sanitized TEXT NOT NULL DEFAULT '',
				diff_summary_json TEXT NOT NULL DEFAULT '{}'
			)`,
			`CREATE INDEX IF NOT EXISTS idx_provider_snapshots_lookup ON provider_snapshots(provider_id, kind, observed_at DESC)`,
			`CREATE TABLE IF NOT EXISTS model_catalog (
				provider_id TEXT NOT NULL,
				model_id TEXT NOT NULL,
				display_name TEXT NOT NULL DEFAULT '',
				family TEXT NOT NULL DEFAULT '',
				effort_variants_json TEXT NOT NULL DEFAULT '[]',
				announced_caps_json TEXT NOT NULL DEFAULT '[]',
				observed_caps_json TEXT NOT NULL DEFAULT '[]',
				quota_group TEXT NOT NULL DEFAULT '',
				availability_state TEXT NOT NULL,
				first_observed_at TEXT NOT NULL,
				last_observed_at TEXT NOT NULL,
				removed_at TEXT NOT NULL DEFAULT '',
				provenance TEXT NOT NULL DEFAULT '',
				confidence TEXT NOT NULL DEFAULT 'none',
				isolated_compat TEXT NOT NULL DEFAULT 'unknown',
				metadata_json TEXT NOT NULL DEFAULT '{}',
				PRIMARY KEY (provider_id, model_id)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_model_catalog_provider_state ON model_catalog(provider_id, availability_state)`,
			`CREATE TABLE IF NOT EXISTS quota_observations (
				observation_id TEXT PRIMARY KEY,
				provider_id TEXT NOT NULL,
				provider_version TEXT NOT NULL,
				quota_group TEXT NOT NULL,
				group_description TEXT NOT NULL DEFAULT '',
				bucket_id TEXT NOT NULL DEFAULT '',
				window TEXT NOT NULL,
				remaining_percent REAL,
				absolute_limit INTEGER,
				observed_usage INTEGER,
				disabled INTEGER NOT NULL DEFAULT 0,
				reset_at TEXT NOT NULL DEFAULT '',
				observed_at TEXT NOT NULL,
				valid_until TEXT NOT NULL DEFAULT '',
				validity TEXT NOT NULL,
				source TEXT NOT NULL DEFAULT '',
				member_hints_json TEXT NOT NULL DEFAULT '[]'
			)`,
			`CREATE INDEX IF NOT EXISTS idx_quota_obs_provider_group ON quota_observations(provider_id, quota_group, window, observed_at DESC)`,
			`CREATE TABLE IF NOT EXISTS model_performance (
				record_id TEXT PRIMARY KEY,
				task_id TEXT NOT NULL,
				project_id TEXT NOT NULL,
				provider_id TEXT NOT NULL,
				requested_model TEXT NOT NULL,
				observed_model TEXT NOT NULL,
				identity_confirmed INTEGER NOT NULL DEFAULT 0,
				task_category TEXT NOT NULL DEFAULT '',
				validation_profile TEXT NOT NULL DEFAULT '',
				context_hash TEXT NOT NULL DEFAULT '',
				context_bytes INTEGER NOT NULL DEFAULT 0,
				input_tokens INTEGER NOT NULL DEFAULT 0,
				output_tokens INTEGER NOT NULL DEFAULT 0,
				thinking_tokens INTEGER NOT NULL DEFAULT 0,
				cache_read_tokens INTEGER NOT NULL DEFAULT 0,
				total_tokens INTEGER NOT NULL DEFAULT 0,
				tokens_observed INTEGER NOT NULL DEFAULT 0,
				duration_ms INTEGER NOT NULL DEFAULT 0,
				technical_verdict TEXT NOT NULL DEFAULT '',
				operational_outcome TEXT NOT NULL DEFAULT '',
				attempts INTEGER NOT NULL DEFAULT 1,
				human_intervention INTEGER NOT NULL DEFAULT 0,
				recorded_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_model_perf_provider_model ON model_performance(provider_id, observed_model, recorded_at DESC)`,
			`CREATE TABLE IF NOT EXISTS selection_decisions (
				decision_id TEXT PRIMARY KEY,
				task_id TEXT NOT NULL,
				project_id TEXT NOT NULL,
				decision_hash TEXT NOT NULL,
				snapshot_ref TEXT NOT NULL DEFAULT '',
				selected_model TEXT NOT NULL DEFAULT '',
				decision_json TEXT NOT NULL,
				recorded_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_selection_decisions_task ON selection_decisions(task_id, recorded_at DESC)`,
		}
		for _, stmt := range v4Stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("migration v4 failed (%s): %w", stmt, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (4, ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("record migration v4: %w", err)
		}
	}

	if current < 5 {
		v5Stmts := []string{
			`CREATE TABLE IF NOT EXISTS plans (
				plan_id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				schema_version TEXT NOT NULL,
				original_objective TEXT NOT NULL,
				baseline_commit TEXT NOT NULL DEFAULT '',
				template_id TEXT NOT NULL DEFAULT '',
				state TEXT NOT NULL,
				state_reason TEXT NOT NULL DEFAULT '',
				plan_hash TEXT NOT NULL,
				approved_by TEXT NOT NULL DEFAULT '',
				approved_at TEXT NOT NULL DEFAULT '',
				plan_json TEXT NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_plans_project_state ON plans(project_id, state, created_at DESC)`,
			`CREATE TABLE IF NOT EXISTS plan_subtasks (
				plan_id TEXT NOT NULL,
				subtask_id TEXT NOT NULL,
				task_id TEXT NOT NULL DEFAULT '',
				subtask_order INTEGER NOT NULL DEFAULT 0,
				modifies_code INTEGER NOT NULL DEFAULT 0,
				expected_baseline TEXT NOT NULL DEFAULT '',
				status TEXT NOT NULL DEFAULT 'pending',
				output_json TEXT NOT NULL DEFAULT '{}',
				updated_at TEXT NOT NULL,
				PRIMARY KEY (plan_id, subtask_id),
				FOREIGN KEY (plan_id) REFERENCES plans(plan_id) ON DELETE CASCADE
			)`,
			`CREATE INDEX IF NOT EXISTS idx_plan_subtasks_task ON plan_subtasks(task_id)`,
		}
		for _, stmt := range v5Stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("migration v5 failed (%s): %w", stmt, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (5, ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("record migration v5: %w", err)
		}
	}

	if current < 6 {
		v6Stmts := []string{
			`CREATE TABLE IF NOT EXISTS operational_grants (
				grant_id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				authorized_by TEXT NOT NULL,
				grant_hash TEXT NOT NULL,
				revoked INTEGER NOT NULL DEFAULT 0,
				expires_at TEXT NOT NULL,
				grant_json TEXT NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_grants_project ON operational_grants(project_id, revoked, expires_at)`,
			`CREATE TABLE IF NOT EXISTS budget_reservations (
				reservation_id TEXT PRIMARY KEY,
				grant_id TEXT NOT NULL,
				window_key TEXT NOT NULL,
				task_id TEXT NOT NULL,
				provider_id TEXT NOT NULL DEFAULT '',
				model_id TEXT NOT NULL DEFAULT '',
				simulated INTEGER NOT NULL DEFAULT 0,
				state TEXT NOT NULL,
				reason TEXT NOT NULL DEFAULT '',
				reserved_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_budget_res_grant_win ON budget_reservations(grant_id, window_key, state)`,
			`CREATE TABLE IF NOT EXISTS schedule_config (
				id INTEGER PRIMARY KEY CHECK (id = 1),
				config_json TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS provider_binary_fingerprints (
				provider_id TEXT PRIMARY KEY,
				resolved_path TEXT NOT NULL,
				version TEXT NOT NULL,
				binary_sha256 TEXT NOT NULL,
				observed_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS plan_lineage (
				lineage_id TEXT PRIMARY KEY,
				plan_id TEXT NOT NULL,
				subtask_id TEXT NOT NULL,
				parent_commit TEXT NOT NULL,
				integrated_commit TEXT NOT NULL,
				authorization_origin TEXT NOT NULL,
				recorded_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_plan_lineage_plan ON plan_lineage(plan_id, recorded_at DESC)`,
			`CREATE TABLE IF NOT EXISTS daily_reports (
				report_id TEXT PRIMARY KEY,
				window_key TEXT NOT NULL,
				report_json TEXT NOT NULL,
				generated_at TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_daily_reports_win ON daily_reports(window_key, generated_at DESC)`,
		}
		for _, stmt := range v6Stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("migration v6 failed (%s): %w", stmt, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (6, ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return fmt.Errorf("record migration v6: %w", err)
		}
	}

	return tx.Commit()
}

// SchemaVersion retorna a maior versão aplicada em schema_migrations.
func (s *SQLiteStore) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

func (s *SQLiteStore) registerInstance(ctx context.Context) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO executor_instances(instance_id, pid, active, heartbeat_at, updated_at)
		VALUES (?, ?, 1, ?, ?)
		ON CONFLICT(instance_id) DO UPDATE SET active = 1, heartbeat_at = excluded.heartbeat_at, updated_at = excluded.updated_at
	`, s.instanceID, os.Getpid(), now, now)
	return err
}

// --- project.Store ---

func (s *SQLiteStore) CreateProject(ctx context.Context, p project.Project) error {
	if err := p.Validate(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = p.CreatedAt
	}

	toolsJSON, err := json.Marshal(p.AllowedTools)
	if err != nil {
		return err
	}
	policiesJSON, err := json.Marshal(p.Policies)
	if err != nil {
		return err
	}
	valEnvJSON, _ := json.Marshal(p.ValidationEnv)
	allowedScopesJSON, _ := json.Marshal(p.AllowedScopes)
	protectedScopesJSON, _ := json.Marshal(p.ProtectedScopes)

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO projects(
			id, name, root_path, target_branch, active, max_auth_level,
			validation_profile, validation_env_json, allowed_scopes_json, protected_scopes_json,
			allowed_tools_json, default_provider, default_model, promotion_policy,
			max_concurrent_tasks, default_timeout_ns, policies_json, git_repo,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, p.ID, p.Name, p.RootPath, p.TargetBranch, boolToInt(p.Active), int(p.MaxAuthLevel),
		p.ValidationProfile, string(valEnvJSON), string(allowedScopesJSON), string(protectedScopesJSON),
		string(toolsJSON), p.DefaultProvider, p.DefaultModel, p.PromotionPolicy,
		p.MaxConcurrentTasks, int64(p.DefaultTimeout), string(policiesJSON), boolToInt(p.GitRepo),
		p.CreatedAt.UTC().Format(time.RFC3339Nano), p.UpdatedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return fmt.Errorf("%w: %q", project.ErrDuplicateProject, p.ID)
		}
		return err
	}
	return nil
}

func (s *SQLiteStore) GetProject(ctx context.Context, id string) (project.Project, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, root_path, target_branch, active, max_auth_level,
		       validation_profile, validation_env_json, allowed_scopes_json, protected_scopes_json,
		       allowed_tools_json, default_provider, default_model, promotion_policy,
		       max_concurrent_tasks, default_timeout_ns, policies_json, git_repo,
		       created_at, updated_at
		FROM projects WHERE id = ?
	`, id)
	p, err := scanProject(row)
	if errors.Is(err, sql.ErrNoRows) {
		return project.Project{}, fmt.Errorf("%w: %q", project.ErrProjectNotFound, id)
	}
	return p, err
}

func (s *SQLiteStore) UpdateProject(ctx context.Context, p project.Project) error {
	if err := p.Validate(); err != nil {
		return err
	}
	p.UpdatedAt = time.Now().UTC()
	toolsJSON, _ := json.Marshal(p.AllowedTools)
	policiesJSON, _ := json.Marshal(p.Policies)
	valEnvJSON, _ := json.Marshal(p.ValidationEnv)
	allowedScopesJSON, _ := json.Marshal(p.AllowedScopes)
	protectedScopesJSON, _ := json.Marshal(p.ProtectedScopes)

	res, err := s.db.ExecContext(ctx, `
		UPDATE projects SET
			name = ?, root_path = ?, target_branch = ?, active = ?, max_auth_level = ?,
			validation_profile = ?, validation_env_json = ?, allowed_scopes_json = ?, protected_scopes_json = ?,
			allowed_tools_json = ?, default_provider = ?, default_model = ?, promotion_policy = ?,
			max_concurrent_tasks = ?, default_timeout_ns = ?,
			policies_json = ?, git_repo = ?, updated_at = ?
		WHERE id = ?
	`, p.Name, p.RootPath, p.TargetBranch, boolToInt(p.Active), int(p.MaxAuthLevel),
		p.ValidationProfile, string(valEnvJSON), string(allowedScopesJSON), string(protectedScopesJSON),
		string(toolsJSON), p.DefaultProvider, p.DefaultModel, p.PromotionPolicy,
		p.MaxConcurrentTasks, int64(p.DefaultTimeout), string(policiesJSON), boolToInt(p.GitRepo),
		p.UpdatedAt.UTC().Format(time.RFC3339Nano), p.ID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("%w: %q", project.ErrProjectNotFound, p.ID)
	}
	return nil
}

func (s *SQLiteStore) ListProjects(ctx context.Context) ([]project.Project, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, root_path, target_branch, active, max_auth_level,
		       validation_profile, validation_env_json, allowed_scopes_json, protected_scopes_json,
		       allowed_tools_json, default_provider, default_model, promotion_policy,
		       max_concurrent_tasks, default_timeout_ns, policies_json, git_repo,
		       created_at, updated_at
		FROM projects ORDER BY id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []project.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// --- task.Store ---

func (s *SQLiteStore) Create(ctx context.Context, t task.Task) error {
	if t.State == "" {
		t.State = task.StatePending
	}
	if t.Priority == 0 {
		t.Priority = task.PriorityNormal
	}
	if err := t.Validate(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	if t.UpdatedAt.IsZero() {
		t.UpdatedAt = t.CreatedAt
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	allMap, err := loadTaskMapTx(ctx, tx)
	if err != nil {
		return err
	}
	if _, exists := allMap[t.ID]; exists {
		return fmt.Errorf("%w: %q", task.ErrDuplicateTask, t.ID)
	}
	if err := task.DetectCycle(allMap, t); err != nil {
		return err
	}

	if err := insertTaskTx(ctx, tx, t); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) Get(ctx context.Context, id string) (task.Task, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return task.Task{}, err
	}
	defer tx.Rollback()

	t, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return task.Task{}, err
	}
	return t, nil
}

func (s *SQLiteStore) Update(ctx context.Context, t task.Task) error {
	if err := t.Validate(); err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	allMap, err := loadTaskMapTx(ctx, tx)
	if err != nil {
		return err
	}
	existing, ok := allMap[t.ID]
	if !ok {
		return fmt.Errorf("%w: %q", task.ErrTaskNotFound, t.ID)
	}
	if existing.Kind != t.Kind {
		return fmt.Errorf("%w: %q -> %q for task %q", task.ErrKindImmutable, existing.Kind, t.Kind, t.ID)
	}
	if err := task.DetectCycle(allMap, t); err != nil {
		return err
	}

	owner := ""
	if t.State == task.StateRunning {
		owner = s.instanceID
	}
	if err := updateTaskTx(ctx, tx, t, owner); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) List(ctx context.Context) ([]task.Task, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	allMap, err := loadTaskMapTx(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make([]task.Task, 0, len(allMap))
	for _, t := range allMap {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (s *SQLiteStore) ClaimForExecution(ctx context.Context, id string, now time.Time) (task.Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return task.Task{}, err
	}
	defer tx.Rollback()

	t, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return task.Task{}, err
	}
	if err := task.Transition(&t, task.StateRunning, "", now); err != nil {
		return task.Task{}, err
	}
	if err := updateTaskTx(ctx, tx, t, s.instanceID); err != nil {
		return task.Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return task.Task{}, err
	}
	return t, nil
}

// ClaimNextReady realiza claim atômico da próxima tarefa elegível na fila respeitando:
// - concorrência máxima global de 1 tarefa em execução;
// - dependências satisfeitas (todas em StateSucceeded);
// - ordenação determinística por prioridade (Priority DESC, CreatedAt ASC, ID ASC);
// - tarefas incompletas (ex.: KindAgent sem AgentRequest) permanecem pendentes sem execução automática.
func (s *SQLiteStore) ClaimNextReady(ctx context.Context, now time.Time) (task.Task, bool, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return task.Task{}, false, err
	}
	defer tx.Rollback()

	// Concorrência máxima global = 1: se já houver tarefa em execução, não realiza novo claim.
	var runningCount int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE state = ?`, string(task.StateRunning)).Scan(&runningCount); err != nil {
		return task.Task{}, false, err
	}
	if runningCount > 0 {
		return task.Task{}, false, nil
	}

	allMap, err := loadTaskMapTx(ctx, tx)
	if err != nil {
		return task.Task{}, false, err
	}

	var ready []task.Task
	for _, t := range allMap {
		if t.State == task.StatePending {
			// Tarefa incompleta (ex.: agente sem prompt/request) permanece pendente.
			if t.Kind == task.KindAgent && t.AgentRequest == nil {
				continue
			}
			depsOK := true
			for _, depID := range t.Dependencies {
				dep, ok := allMap[depID]
				if !ok || dep.State != task.StateSucceeded {
					depsOK = false
					break
				}
			}
			if depsOK {
				if err := task.Transition(&t, task.StateReady, "", now); err == nil {
					if err := updateTaskTx(ctx, tx, t, ""); err != nil {
						return task.Task{}, false, err
					}
					allMap[t.ID] = t
				}
			}
		}
		if t.State == task.StateReady {
			if t.Kind == task.KindAgent && t.AgentRequest == nil {
				continue
			}
			depsOK := true
			for _, depID := range t.Dependencies {
				dep, ok := allMap[depID]
				if !ok || dep.State != task.StateSucceeded {
					depsOK = false
					break
				}
			}
			if depsOK {
				ready = append(ready, t)
			}
		}
	}

	if len(ready) == 0 {
		if err := tx.Commit(); err != nil {
			return task.Task{}, false, err
		}
		return task.Task{}, false, nil
	}

	sort.Slice(ready, func(i, j int) bool {
		if ready[i].Priority != ready[j].Priority {
			return ready[i].Priority > ready[j].Priority
		}
		if !ready[i].CreatedAt.Equal(ready[j].CreatedAt) {
			return ready[i].CreatedAt.Before(ready[j].CreatedAt)
		}
		return ready[i].ID < ready[j].ID
	})

	chosen := ready[0]
	if err := task.Transition(&chosen, task.StateRunning, "", now); err != nil {
		return task.Task{}, false, err
	}
	started := now.UTC()
	chosen.StartedAt = &started
	if err := updateTaskTx(ctx, tx, chosen, s.instanceID); err != nil {
		return task.Task{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return task.Task{}, false, err
	}
	return chosen, true, nil
}

// RecoverInterrupted converte para StateInterrupted apenas tarefas em StateRunning cujo
// proprietário (owner_instance_id) não seja uma instância ativa com heartbeat válido.
func (s *SQLiteStore) RecoverInterrupted(ctx context.Context, reason string, now time.Time) ([]string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if reason == "" {
		reason = "process restarted while task was running; manual review required"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
		SELECT t.id, t.owner_instance_id,
		       COALESCE(e.active, 0), COALESCE(e.heartbeat_at, '')
		FROM tasks t
		LEFT JOIN executor_instances e ON e.instance_id = t.owner_instance_id
		WHERE t.state = ?
	`, string(task.StateRunning))
	if err != nil {
		return nil, err
	}

	type candidate struct {
		id          string
		ownerID     string
		ownerActive int
		heartbeat   string
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.ownerID, &c.ownerActive, &c.heartbeat); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	rows.Close()

	var recovered []string
	for _, c := range cands {
		// Proteção contra duas instâncias concorrentes: não interromper tarefa cujo dono está ativo e recente.
		if c.ownerID != "" && c.ownerID != s.instanceID && c.ownerActive == 1 {
			if hb, err := time.Parse(time.RFC3339Nano, c.heartbeat); err == nil {
				if now.Sub(hb) < s.leaseWindow {
					continue
				}
			}
		}

		t, err := getTaskTx(ctx, tx, c.id)
		if err != nil {
			return nil, err
		}
		if err := task.Transition(&t, task.StateInterrupted, reason, now); err != nil {
			return nil, err
		}
		if err := updateTaskTx(ctx, tx, t, ""); err != nil {
			return nil, err
		}
		recovered = append(recovered, c.id)
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	sort.Strings(recovered)
	return recovered, nil
}

// RecordAttempt persiste o histórico factual de uma tentativa executada.
func (s *SQLiteStore) RecordAttempt(ctx context.Context, rec AttemptRecord) error {
	if rec.RecordedAt.IsZero() {
		rec.RecordedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO task_attempts(task_id, attempt, final_state, exit_code, duration_ns, summary, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, rec.TaskID, rec.Attempt, string(rec.FinalState), rec.ExitCode, int64(rec.Duration), rec.Summary, rec.RecordedAt.UTC().Format(time.RFC3339Nano))
	return err
}

// ListAttempts retorna as tentativas persistidas de uma tarefa.
func (s *SQLiteStore) ListAttempts(ctx context.Context, taskID string) ([]AttemptRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, attempt, final_state, exit_code, duration_ns, summary, recorded_at
		FROM task_attempts WHERE task_id = ? ORDER BY id ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AttemptRecord
	for rows.Next() {
		var r AttemptRecord
		var stateStr, tsStr string
		var durNs int64
		if err := rows.Scan(&r.ID, &r.TaskID, &r.Attempt, &stateStr, &r.ExitCode, &durNs, &r.Summary, &tsStr); err != nil {
			return nil, err
		}
		r.FinalState = task.State(stateStr)
		r.Duration = time.Duration(durNs)
		r.RecordedAt, _ = time.Parse(time.RFC3339Nano, tsStr)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecordEvent persiste um evento estruturado associado a uma tarefa.
func (s *SQLiteStore) RecordEvent(ctx context.Context, taskID, eventType, message string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO task_events(task_id, event_type, message, recorded_at)
		VALUES (?, ?, ?, ?)
	`, taskID, eventType, message, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// ListEvents retorna os eventos persistidos de uma tarefa.
func (s *SQLiteStore) ListEvents(ctx context.Context, taskID string) ([]EventRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, task_id, event_type, message, recorded_at
		FROM task_events WHERE task_id = ? ORDER BY id ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []EventRecord
	for rows.Next() {
		var r EventRecord
		var tsStr string
		if err := rows.Scan(&r.ID, &r.TaskID, &r.EventType, &r.Message, &tsStr); err != nil {
			return nil, err
		}
		r.RecordedAt, _ = time.Parse(time.RFC3339Nano, tsStr)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecordValidationRun persiste os metadados auditáveis de uma validação independente.
func (s *SQLiteStore) RecordValidationRun(ctx context.Context, r ValidationRunRecord) error {
	if r.RecordedAt.IsZero() {
		r.RecordedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO validation_runs(
			run_id, task_id, project_id, base_commit, candidate_hash,
			verdict, bundle_dir, manifest_hash, simulated, summary, recorded_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, r.RunID, r.TaskID, r.ProjectID, r.BaseCommit, r.CandidateHash,
		r.Verdict, r.BundleDir, r.ManifestHash, boolToInt(r.Simulated),
		r.Summary, r.RecordedAt.UTC().Format(time.RFC3339Nano))
	return err
}

// ListValidationRuns retorna as execuções de validação persistidas para uma tarefa.
func (s *SQLiteStore) ListValidationRuns(ctx context.Context, taskID string) ([]ValidationRunRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT run_id, task_id, project_id, base_commit, candidate_hash,
		       verdict, bundle_dir, manifest_hash, simulated, summary, recorded_at
		FROM validation_runs WHERE task_id = ? ORDER BY recorded_at ASC
	`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ValidationRunRecord
	for rows.Next() {
		var r ValidationRunRecord
		var simInt int
		var tsStr string
		if err := rows.Scan(
			&r.RunID, &r.TaskID, &r.ProjectID, &r.BaseCommit, &r.CandidateHash,
			&r.Verdict, &r.BundleDir, &r.ManifestHash, &simInt, &r.Summary, &tsStr,
		); err != nil {
			return nil, err
		}
		r.Simulated = simInt != 0
		r.RecordedAt, _ = time.Parse(time.RFC3339Nano, tsStr)
		out = append(out, r)
	}
	return out, rows.Err()
}

// --- helpers internos ---

func acquireFileLock(lockPath string) (*os.File, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %v", ErrInstanceLockHeld, err)
	}
	return f, nil
}

func releaseFileLock(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

type scanner interface {
	Scan(dest ...any) error
}

func scanProject(sc scanner) (project.Project, error) {
	var p project.Project
	var activeInt, authInt, gitInt int
	var timeoutNs int64
	var valEnvJSON, allowedScopesJSON, protectedScopesJSON, toolsJSON, policiesJSON, createdStr, updatedStr string
	if err := sc.Scan(
		&p.ID, &p.Name, &p.RootPath, &p.TargetBranch, &activeInt, &authInt,
		&p.ValidationProfile, &valEnvJSON, &allowedScopesJSON, &protectedScopesJSON,
		&toolsJSON, &p.DefaultProvider, &p.DefaultModel, &p.PromotionPolicy,
		&p.MaxConcurrentTasks, &timeoutNs, &policiesJSON, &gitInt,
		&createdStr, &updatedStr,
	); err != nil {
		return project.Project{}, err
	}
	p.Active = activeInt != 0
	p.MaxAuthLevel = task.AuthLevel(authInt)
	p.DefaultTimeout = time.Duration(timeoutNs)
	p.GitRepo = gitInt != 0
	p.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	p.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	_ = json.Unmarshal([]byte(valEnvJSON), &p.ValidationEnv)
	_ = json.Unmarshal([]byte(allowedScopesJSON), &p.AllowedScopes)
	_ = json.Unmarshal([]byte(protectedScopesJSON), &p.ProtectedScopes)
	_ = json.Unmarshal([]byte(toolsJSON), &p.AllowedTools)
	_ = json.Unmarshal([]byte(policiesJSON), &p.Policies)
	return p, nil
}

func formatOptTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func insertTaskTx(ctx context.Context, tx *sql.Tx, t task.Task) error {
	toolIn, _ := json.Marshal(t.ToolInput)
	agentReq, _ := json.Marshal(t.AgentRequest)
	resJSON, _ := json.Marshal(t.Result)
	evJSON, _ := json.Marshal(t.EvidenceRefs)
	scopeJSON, _ := json.Marshal(t.Scope)

	_, err := tx.ExecContext(ctx, `
		INSERT INTO tasks(
			id, project_id, title, objective, kind, priority, auth_level, state,
			attempts, max_attempts, timeout_ns, created_at, updated_at,
			tool_id, tool_input_json, agent_request_json, result_json,
			evidence_refs_json, block_reason, owner_instance_id,
			scope_json, validation_profile, requested_model, operational_outcome,
			started_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?)
	`, t.ID, t.ProjectID, t.Title, t.Objective, string(t.Kind), int(t.Priority), int(t.AuthLevel), string(t.State),
		t.Attempts, t.MaxAttempts, int64(t.Timeout),
		t.CreatedAt.UTC().Format(time.RFC3339Nano), t.UpdatedAt.UTC().Format(time.RFC3339Nano),
		t.ToolID, string(toolIn), string(agentReq), string(resJSON), string(evJSON), t.BlockReason,
		string(scopeJSON), t.ValidationProfile, t.RequestedModel, t.OperationalOutcome,
		formatOptTime(t.StartedAt), formatOptTime(t.CompletedAt))
	if err != nil {
		return err
	}
	return replaceDepsTx(ctx, tx, t.ID, t.Dependencies)
}

func updateTaskTx(ctx context.Context, tx *sql.Tx, t task.Task, ownerID string) error {
	toolIn, _ := json.Marshal(t.ToolInput)
	agentReq, _ := json.Marshal(t.AgentRequest)
	resJSON, _ := json.Marshal(t.Result)
	evJSON, _ := json.Marshal(t.EvidenceRefs)
	scopeJSON, _ := json.Marshal(t.Scope)

	_, err := tx.ExecContext(ctx, `
		UPDATE tasks SET
			project_id = ?, title = ?, objective = ?, priority = ?, auth_level = ?,
			state = ?, attempts = ?, max_attempts = ?, timeout_ns = ?, updated_at = ?,
			tool_id = ?, tool_input_json = ?, agent_request_json = ?, result_json = ?,
			evidence_refs_json = ?, block_reason = ?, owner_instance_id = ?,
			scope_json = ?, validation_profile = ?, requested_model = ?, operational_outcome = ?,
			started_at = ?, completed_at = ?
		WHERE id = ?
	`, t.ProjectID, t.Title, t.Objective, int(t.Priority), int(t.AuthLevel),
		string(t.State), t.Attempts, t.MaxAttempts, int64(t.Timeout),
		t.UpdatedAt.UTC().Format(time.RFC3339Nano),
		t.ToolID, string(toolIn), string(agentReq), string(resJSON),
		string(evJSON), t.BlockReason, ownerID,
		string(scopeJSON), t.ValidationProfile, t.RequestedModel, t.OperationalOutcome,
		formatOptTime(t.StartedAt), formatOptTime(t.CompletedAt), t.ID)
	if err != nil {
		return err
	}
	return replaceDepsTx(ctx, tx, t.ID, t.Dependencies)
}

func replaceDepsTx(ctx context.Context, tx *sql.Tx, taskID string, deps []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM task_dependencies WHERE task_id = ?`, taskID); err != nil {
		return err
	}
	for _, dep := range deps {
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_dependencies(task_id, depends_on_id) VALUES (?, ?)`, taskID, dep); err != nil {
			return err
		}
	}
	return nil
}

func getTaskTx(ctx context.Context, tx *sql.Tx, id string) (task.Task, error) {
	row := tx.QueryRowContext(ctx, `
		SELECT id, project_id, title, objective, kind, priority, auth_level, state,
		       attempts, max_attempts, timeout_ns, created_at, updated_at,
		       tool_id, tool_input_json, agent_request_json, result_json,
		       evidence_refs_json, block_reason,
		       scope_json, validation_profile, requested_model, operational_outcome,
		       started_at, completed_at
		FROM tasks WHERE id = ?
	`, id)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return task.Task{}, fmt.Errorf("%w: %q", task.ErrTaskNotFound, id)
	}
	if err != nil {
		return task.Task{}, err
	}
	deps, err := loadDepsTx(ctx, tx, id)
	if err != nil {
		return task.Task{}, err
	}
	t.Dependencies = deps
	return t, nil
}

func loadTaskMapTx(ctx context.Context, tx *sql.Tx) (map[string]task.Task, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, project_id, title, objective, kind, priority, auth_level, state,
		       attempts, max_attempts, timeout_ns, created_at, updated_at,
		       tool_id, tool_input_json, agent_request_json, result_json,
		       evidence_refs_json, block_reason,
		       scope_json, validation_profile, requested_model, operational_outcome,
		       started_at, completed_at
		FROM tasks
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	m := make(map[string]task.Task)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		m[t.ID] = t
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	depRows, err := tx.QueryContext(ctx, `SELECT task_id, depends_on_id FROM task_dependencies ORDER BY depends_on_id ASC`)
	if err != nil {
		return nil, err
	}
	defer depRows.Close()

	for depRows.Next() {
		var tid, dep string
		if err := depRows.Scan(&tid, &dep); err != nil {
			return nil, err
		}
		if t, ok := m[tid]; ok {
			t.Dependencies = append(t.Dependencies, dep)
			m[tid] = t
		}
	}
	return m, depRows.Err()
}

func loadDepsTx(ctx context.Context, tx *sql.Tx, taskID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT depends_on_id FROM task_dependencies WHERE task_id = ? ORDER BY depends_on_id ASC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deps []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		deps = append(deps, d)
	}
	return deps, rows.Err()
}

func scanTask(sc scanner) (task.Task, error) {
	var t task.Task
	var kindStr, stateStr, createdStr, updatedStr, startedStr, completedStr string
	var prioInt, authInt int
	var timeoutNs int64
	var toolInJSON, agentReqJSON, resJSON, evJSON, scopeJSON string

	if err := sc.Scan(
		&t.ID, &t.ProjectID, &t.Title, &t.Objective, &kindStr, &prioInt, &authInt, &stateStr,
		&t.Attempts, &t.MaxAttempts, &timeoutNs, &createdStr, &updatedStr,
		&t.ToolID, &toolInJSON, &agentReqJSON, &resJSON, &evJSON, &t.BlockReason,
		&scopeJSON, &t.ValidationProfile, &t.RequestedModel, &t.OperationalOutcome,
		&startedStr, &completedStr,
	); err != nil {
		return task.Task{}, err
	}

	t.Kind = task.Kind(kindStr)
	t.State = task.State(stateStr)
	t.Priority = task.Priority(prioInt)
	t.AuthLevel = task.AuthLevel(authInt)
	t.Timeout = time.Duration(timeoutNs)
	t.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	t.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	if startedStr != "" {
		if ts, err := time.Parse(time.RFC3339Nano, startedStr); err == nil {
			t.StartedAt = &ts
		}
	}
	if completedStr != "" {
		if ts, err := time.Parse(time.RFC3339Nano, completedStr); err == nil {
			t.CompletedAt = &ts
		}
	}

	if toolInJSON != "" && toolInJSON != "null" {
		_ = json.Unmarshal([]byte(toolInJSON), &t.ToolInput)
	}
	if agentReqJSON != "" && agentReqJSON != "null" {
		var req provider.ExecutionRequest
		if err := json.Unmarshal([]byte(agentReqJSON), &req); err == nil {
			t.AgentRequest = &req
		}
	}
	if resJSON != "" && resJSON != "null" {
		var res task.Result
		if err := json.Unmarshal([]byte(resJSON), &res); err == nil {
			t.Result = &res
		}
	}
	if evJSON != "" && evJSON != "null" {
		_ = json.Unmarshal([]byte(evJSON), &t.EvidenceRefs)
	}
	if scopeJSON != "" && scopeJSON != "null" {
		_ = json.Unmarshal([]byte(scopeJSON), &t.Scope)
	}
	return t, nil
}
