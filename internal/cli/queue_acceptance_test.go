package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"praxis/internal/project"
	"praxis/internal/storage"
	"praxis/internal/task"
)

func runCLIForTest(t *testing.T, dataDir string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	getenv := func(k string) string {
		switch k {
		case "PRAXIS_DATA_DIR":
			return dataDir
		case "XDG_CONFIG_HOME":
			return filepath.Join(dataDir, "xdg-config")
		case "XDG_STATE_HOME":
			return filepath.Join(dataDir, "xdg-state")
		default:
			return ""
		}
	}
	code := Run(args, &stdout, &stderr, getenv)
	return code, stdout.String(), stderr.String()
}

func TestPhase20_AcceptanceSuite(t *testing.T) {
	t.Run("1_project_lifecycle_and_persistence_across_restarts", func(t *testing.T) {
		dataDir := t.TempDir()
		repo := initTinyGitRepoForCLI(t, map[string]string{"README.md": "# Demo\n"})

		code, out, errOut := runCLIForTest(t, dataDir, "project", "add",
			"-id", "demo-proj", "-name", "Demo Project", "-path", repo,
			"-branch", "main", "-max-auth", "2", "-profile", "documentation",
			"-scopes", "docs/", "-protected-scopes", "secrets/",
			"-tools", "git.repo.inventory,hash.sha256", "-git", "-json")
		if code != ExitOK {
			t.Fatalf("project add failed: code=%d stderr=%s", code, errOut)
		}

		// Nova invocação (reinicialização): show, update, disable, enable, list
		code, out, errOut = runCLIForTest(t, dataDir, "project", "show", "-id", "demo-proj", "-json")
		if code != ExitOK || !strings.Contains(out, `"validation_profile": "documentation"`) {
			t.Fatalf("project show failed: code=%d out=%s err=%s", code, out, errOut)
		}
		code, _, errOut = runCLIForTest(t, dataDir, "project", "update", "-id", "demo-proj", "-model", "gemini-4-carbon-high")
		if code != ExitOK {
			t.Fatalf("project update failed: %s", errOut)
		}
		code, _, errOut = runCLIForTest(t, dataDir, "project", "disable", "-id", "demo-proj")
		if code != ExitOK {
			t.Fatalf("project disable failed: %s", errOut)
		}
		code, out, _ = runCLIForTest(t, dataDir, "project", "show", "-id", "demo-proj", "-json")
		if !strings.Contains(out, `"active": false`) {
			t.Fatalf("expected active=false after disable, got %s", out)
		}
		code, _, errOut = runCLIForTest(t, dataDir, "project", "enable", "-id", "demo-proj")
		if code != ExitOK {
			t.Fatalf("project enable failed: %s", errOut)
		}
		code, out, _ = runCLIForTest(t, dataDir, "project", "list", "-json")
		if code != ExitOK || !strings.Contains(out, `"gemini-4-carbon-high"`) {
			t.Fatalf("project list missing persisted update: %s", out)
		}
	})

	t.Run("2_3_4_13_tasks_priority_dependencies_and_deterministic_execution", func(t *testing.T) {
		dataDir := t.TempDir()
		repo := initTinyGitRepoForCLI(t, map[string]string{"README.md": "# Demo\n"})
		runCLIForTest(t, dataDir, "project", "add", "-id", "p1", "-name", "P1", "-path", repo,
			"-max-auth", "0", "-tools", "git.repo.inventory,hash.sha256", "-git")

		// Cria 3 tarefas: baixa prio (2), alta prio (5), e dependente (prio 5 mas depende de low)
		code, _, errOut := runCLIForTest(t, dataDir, "task", "add",
			"-id", "t-low", "-project", "p1", "-title", "Hash README",
			"-kind", "deterministic", "-tool", "hash.sha256", "-input", `{"path":"README.md"}`, "-priority", "2")
		if code != ExitOK {
			t.Fatalf("task add t-low: %s", errOut)
		}
		code, _, errOut = runCLIForTest(t, dataDir, "task", "add",
			"-id", "t-high", "-project", "p1", "-title", "Inventory repo",
			"-kind", "deterministic", "-tool", "git.repo.inventory", "-priority", "5")
		if code != ExitOK {
			t.Fatalf("task add t-high: %s", errOut)
		}
		code, _, errOut = runCLIForTest(t, dataDir, "task", "add",
			"-id", "t-dep", "-project", "p1", "-title", "Dependent inventory",
			"-kind", "deterministic", "-tool", "git.repo.inventory", "-priority", "5", "-deps", "t-low")
		if code != ExitOK {
			t.Fatalf("task add t-dep: %s", errOut)
		}

		// Dry-run deve listar t-high primeiro (prio 5 sem deps), depois t-low (prio 2); t-dep ainda bloqueada por dep
		code, dryOut, errOut := runCLIForTest(t, dataDir, "queue", "run", "-dry-run", "-json")
		if code != ExitOK {
			t.Fatalf("queue dry-run: %s", errOut)
		}
		var dryRep QueueRunReport
		if err := json.Unmarshal([]byte(dryOut), &dryRep); err != nil {
			t.Fatalf("unmarshal dry-run: %v", err)
		}
		if len(dryRep.Processed) != 2 || dryRep.Processed[0].TaskID != "t-high" || dryRep.Processed[1].TaskID != "t-low" {
			t.Fatalf("unexpected dry-run order: %+v", dryRep.Processed)
		}

		// Executa fila completa: ordem real deve ser t-high -> t-low -> t-dep
		code, runOut, errOut := runCLIForTest(t, dataDir, "queue", "run", "-json")
		if code != ExitOK {
			t.Fatalf("queue run: %s", errOut)
		}
		var runRep QueueRunReport
		if err := json.Unmarshal([]byte(runOut), &runRep); err != nil {
			t.Fatalf("unmarshal run: %v", err)
		}
		if len(runRep.Processed) != 3 ||
			runRep.Processed[0].TaskID != "t-high" ||
			runRep.Processed[1].TaskID != "t-low" ||
			runRep.Processed[2].TaskID != "t-dep" {
			t.Fatalf("unexpected execution order: %+v", runRep.Processed)
		}
		for _, it := range runRep.Processed {
			if it.FinalState != task.StateSucceeded || it.OperationalOutcome != "deterministic_succeeded" {
				t.Fatalf("expected deterministic_succeeded for %s, got %+v", it.TaskID, it)
			}
			if it.ReportPath == "" {
				t.Fatalf("expected persisted report path for %s", it.TaskID)
			}
		}
	})

	t.Run("5_concurrent_claim_single_winner", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "praxis.db")
		repo := initTinyGitRepoForCLI(t, map[string]string{"README.md": "# C\n"})

		s1, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "sup-1", SkipLock: true})
		if err != nil {
			t.Fatalf("open s1: %v", err)
		}
		defer s1.Close()
		s2, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "sup-2", SkipLock: true})
		if err != nil {
			t.Fatalf("open s2: %v", err)
		}
		defer s2.Close()

		_ = s1.CreateProject(ctx, project.Project{
			ID: "p-conc", Name: "Conc", RootPath: repo, Active: true,
			MaxAuthLevel: task.AuthLevelObserve, AllowedTools: []string{"git.repo.inventory"}, GitRepo: true,
		})
		_ = s1.Create(ctx, task.Task{
			ID: "t-conc", ProjectID: "p-conc", Title: "Single", Objective: "Single",
			Kind: task.KindDeterministic, Priority: task.PriorityHigh, AuthLevel: task.AuthLevelObserve,
			State: task.StateReady, MaxAttempts: 1, Timeout: 10 * time.Second, ToolID: "git.repo.inventory",
		})

		var wg sync.WaitGroup
		wg.Add(2)
		var c1, c2 bool
		go func() {
			defer wg.Done()
			_, ok, _ := s1.ClaimNextReady(ctx, time.Now().UTC())
			c1 = ok
		}()
		go func() {
			defer wg.Done()
			_, ok, _ := s2.ClaimNextReady(ctx, time.Now().UTC())
			c2 = ok
		}()
		wg.Wait()
		if (c1 && c2) || (!c1 && !c2) {
			t.Fatalf("expected exactly one concurrent claim winner, got c1=%v c2=%v", c1, c2)
		}
	})

	t.Run("6_interruption_and_recovery_after_crash", func(t *testing.T) {
		ctx := context.Background()
		dataDir := t.TempDir()
		dbPath := filepath.Join(dataDir, "praxis.db")
		repo := initTinyGitRepoForCLI(t, map[string]string{"README.md": "# R\n"})

		s, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "crashed-sup", LeaseWindow: 1 * time.Millisecond})
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		_ = s.CreateProject(ctx, project.Project{
			ID: "p-rec", Name: "Rec", RootPath: repo, Active: true,
			MaxAuthLevel: task.AuthLevelObserve, AllowedTools: []string{"git.repo.inventory"}, GitRepo: true,
		})
		_ = s.Create(ctx, task.Task{
			ID: "t-crashed", ProjectID: "p-rec", Title: "Crashed", Objective: "Crashed",
			Kind: task.KindDeterministic, Priority: task.PriorityHigh, AuthLevel: task.AuthLevelObserve,
			State: task.StateReady, MaxAttempts: 2, Timeout: 10 * time.Second, ToolID: "git.repo.inventory",
		})
		if _, err := s.ClaimForExecution(ctx, "t-crashed", time.Now().UTC()); err != nil {
			t.Fatalf("claim: %v", err)
		}
		_ = s.SimulateAbruptClose()
		// Simula expiração do lease (heartbeat antigo) da instância caída antes da retomada.
		rawDB, _ := sql.Open("sqlite", dbPath)
		_, _ = rawDB.Exec(`UPDATE executor_instances SET heartbeat_at = '2020-01-01T00:00:00Z' WHERE instance_id = 'crashed-sup'`)
		_ = rawDB.Close()

		code, out, errOut := runCLIForTest(t, dataDir, "queue", "run", "-json")
		if code != ExitOK {
			t.Fatalf("queue run after crash failed: %s", errOut)
		}
		var rep QueueRunReport
		_ = json.Unmarshal([]byte(out), &rep)
		if len(rep.RecoveredTasks) != 1 || rep.RecoveredTasks[0] != "t-crashed" {
			t.Fatalf("expected t-crashed recovered, got %+v", rep.RecoveredTasks)
		}
	})

	t.Run("7_8_9_10_blocks_disabled_auth_scope_and_no_implicit_agent_retry", func(t *testing.T) {
		dataDir := t.TempDir()
		repo := initTinyGitRepoForCLI(t, map[string]string{"README.md": "# B\n"})
		runCLIForTest(t, dataDir, "project", "add", "-id", "p-sec", "-name", "Sec", "-path", repo,
			"-max-auth", "0", "-profile", "documentation", "-scopes", "docs/", "-protected-scopes", "secrets/",
			"-tools", "git.repo.inventory", "-git")

		// 8. Autorização insuficiente (N2 > N0)
		runCLIForTest(t, dataDir, "task", "add", "-id", "t-auth", "-project", "p-sec", "-title", "Auth fail",
			"-kind", "agent", "-auth", "2", "-scope", "docs/a.md", "-prompt", "Write docs")
		// 9. Escopo fora do permitido
		runCLIForTest(t, dataDir, "task", "add", "-id", "t-scope", "-project", "p-sec", "-title", "Scope fail",
			"-kind", "agent", "-auth", "0", "-scope", "secrets/leak.md", "-prompt", "Write secret")

		code, out, errOut := runCLIForTest(t, dataDir, "queue", "run", "-simulated-agent", "-json")
		if code != ExitOK {
			t.Fatalf("queue run sec: %s", errOut)
		}
		var rep QueueRunReport
		_ = json.Unmarshal([]byte(out), &rep)
		if len(rep.Processed) != 2 {
			t.Fatalf("expected 2 processed blocked tasks, got %+v", rep.Processed)
		}
		for _, it := range rep.Processed {
			if it.FinalState != task.StateBlocked || it.OperationalOutcome != "authorization_failure" {
				t.Fatalf("expected blocked/authorization_failure for %s, got %+v", it.TaskID, it)
			}
		}

		// 7. Projeto desativado bloqueia execução
		runCLIForTest(t, dataDir, "project", "disable", "-id", "p-sec")
		runCLIForTest(t, dataDir, "task", "add", "-id", "t-dis", "-project", "p-sec", "-title", "Disabled",
			"-kind", "deterministic", "-tool", "git.repo.inventory")
		code, out, _ = runCLIForTest(t, dataDir, "queue", "run", "-json")
		_ = json.Unmarshal([]byte(out), &rep)
		if len(rep.Processed) != 1 || rep.Processed[0].FinalState != task.StateBlocked {
			t.Fatalf("expected disabled project task blocked, got %+v", rep.Processed)
		}

		// 10. Retry de tarefa agent bloqueado sem -confirm-new-inference
		code, _, errOut = runCLIForTest(t, dataDir, "task", "retry", "-id", "t-auth")
		if code == ExitOK || !strings.Contains(errOut, "confirm-new-inference") {
			t.Fatalf("expected fail-closed retry block for agent task, got code=%d err=%s", code, errOut)
		}
	})

	t.Run("11_12_14_simulated_agent_cycle_evidence_and_no_auto_promotion", func(t *testing.T) {
		dataDir := t.TempDir()
		repo := initTinyGitRepoForCLI(t, map[string]string{
			"Inaomi..yyp": `{"resourceType":"GMProject"}` + "\n",
			"README.md":   "# Game\n",
		})
		supRoot, _ := filepath.Abs(filepath.Join("..", ".."))

		runCLIForTest(t, dataDir, "project", "add", "-id", "p-doc", "-name", "DocProj", "-path", repo,
			"-max-auth", "2", "-profile", "documentation", "-scopes", "docs/", "-git")

		// 14. Tarefa agent simulada válida -> awaiting_approval + evidências preservadas + repo main intacto
		runCLIForTest(t, dataDir, "task", "add", "-id", "t-doc-ok", "-project", "p-doc", "-title", "Arquitetura",
			"-kind", "agent", "-auth", "2", "-scope", "docs/architecture.md", "-profile", "documentation",
			"-prompt", "Criar documentação", "-priority", "5")
		// 11. Tarefa agent simulada com extensão não-Markdown -> rejeitada tecnicamente sem promoção
		runCLIForTest(t, dataDir, "task", "add", "-id", "t-doc-bad", "-project", "p-doc", "-title", "Bad Ext",
			"-kind", "agent", "-auth", "2", "-scope", "docs/bad.txt", "-profile", "documentation",
			"-prompt", "Criar txt", "-priority", "3")

		code, out, errOut := runCLIForTest(t, dataDir, "queue", "run", "-simulated-agent", "-supervisor-root", supRoot, "-json")
		if code != ExitOK {
			t.Fatalf("queue run simulated agent failed: %s", errOut)
		}
		var rep QueueRunReport
		if err := json.Unmarshal([]byte(out), &rep); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(rep.Processed) != 2 {
			t.Fatalf("expected 2 processed tasks, got %+v", rep.Processed)
		}
		if rep.Processed[0].TaskID != "t-doc-ok" || rep.Processed[0].FinalState != task.StateAwaitingApproval ||
			rep.Processed[0].OperationalOutcome != "contribution_approved_technical" || len(rep.Processed[0].EvidenceRefs) == 0 {
			t.Fatalf("unexpected t-doc-ok result: %+v", rep.Processed[0])
		}
		if rep.Processed[1].TaskID != "t-doc-bad" || rep.Processed[1].FinalState != task.StateFailed ||
			rep.Processed[1].OperationalOutcome != "contribution_rejected" {
			t.Fatalf("unexpected t-doc-bad result: %+v", rep.Processed[1])
		}
		// Confirma que a branch principal do repositório alvo NÃO recebeu promoção automática.
		if _, err := os.Stat(filepath.Join(repo, "docs", "architecture.md")); !os.IsNotExist(err) {
			t.Fatalf("docs/architecture.md must NOT be auto-promoted to target repo")
		}
	})

	t.Run("15_sqlite_migration_v2_to_v3_preserves_existing_data", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "legacy-v2.db")
		repo := initTinyGitRepoForCLI(t, map[string]string{"README.md": "# Legacy\n"})

		// Cria manualmente um banco v2 legado antes de abrir com storage.Open.
		rawDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("open raw sqlite: %v", err)
		}
		legacyStmts := []string{
			`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`,
			`CREATE TABLE executor_instances (instance_id TEXT PRIMARY KEY, pid INTEGER NOT NULL, active INTEGER NOT NULL, heartbeat_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
			`CREATE TABLE projects (id TEXT PRIMARY KEY, name TEXT NOT NULL, root_path TEXT NOT NULL, active INTEGER NOT NULL, max_auth_level INTEGER NOT NULL, allowed_tools_json TEXT NOT NULL, max_concurrent_tasks INTEGER NOT NULL, default_timeout_ns INTEGER NOT NULL, policies_json TEXT NOT NULL, git_repo INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
			`CREATE TABLE tasks (id TEXT PRIMARY KEY, project_id TEXT NOT NULL, title TEXT NOT NULL, objective TEXT NOT NULL, kind TEXT NOT NULL, priority INTEGER NOT NULL, auth_level INTEGER NOT NULL, state TEXT NOT NULL, attempts INTEGER NOT NULL, max_attempts INTEGER NOT NULL, timeout_ns INTEGER NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, tool_id TEXT NOT NULL, tool_input_json TEXT NOT NULL, agent_request_json TEXT NOT NULL, result_json TEXT NOT NULL, evidence_refs_json TEXT NOT NULL, block_reason TEXT NOT NULL, owner_instance_id TEXT NOT NULL DEFAULT '')`,
			`CREATE TABLE task_dependencies (task_id TEXT NOT NULL, depends_on_id TEXT NOT NULL, PRIMARY KEY (task_id, depends_on_id))`,
			`CREATE TABLE task_attempts (id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL, attempt INTEGER NOT NULL, final_state TEXT NOT NULL, exit_code INTEGER NOT NULL, duration_ns INTEGER NOT NULL, summary TEXT NOT NULL, recorded_at TEXT NOT NULL)`,
			`CREATE TABLE task_events (id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL, event_type TEXT NOT NULL, message TEXT NOT NULL, recorded_at TEXT NOT NULL)`,
			`CREATE TABLE validation_runs (run_id TEXT PRIMARY KEY, task_id TEXT NOT NULL, project_id TEXT NOT NULL, base_commit TEXT NOT NULL, candidate_hash TEXT NOT NULL, verdict TEXT NOT NULL, bundle_dir TEXT NOT NULL, manifest_hash TEXT NOT NULL, simulated INTEGER NOT NULL, summary TEXT NOT NULL, recorded_at TEXT NOT NULL)`,
			`INSERT INTO schema_migrations VALUES (1, '2026-01-01T00:00:00Z'), (2, '2026-01-01T00:00:00Z')`,
			`INSERT INTO projects VALUES ('legacy-p', 'Legacy', '` + repo + `', 1, 0, '["hash.sha256"]', 1, 30000000000, '{}', 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		}
		for _, stmt := range legacyStmts {
			if _, err := rawDB.Exec(stmt); err != nil {
				t.Fatalf("legacy stmt failed: %v", err)
			}
		}
		_ = rawDB.Close()

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			t.Fatalf("storage.Open upgrade v2->v3 failed: %v", err)
		}
		defer store.Close()

		ver, err := store.SchemaVersion(ctx)
		if err != nil || ver < 3 {
			t.Fatalf("expected schema version >= 3 after migration, got ver=%d err=%v", ver, err)
		}
		p, err := store.GetProject(ctx, "legacy-p")
		if err != nil || p.TargetBranch != "main" || p.PromotionPolicy != "human_approval_required" {
			t.Fatalf("expected migrated legacy project with safe defaults, got %+v err=%v", p, err)
		}
	})
}
