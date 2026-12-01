package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/task"
)

func runSharedTaskStoreContract(t *testing.T, newStore func(t *testing.T) task.Store) {
	t.Helper()

	ctx := context.Background()
	st := newStore(t)

	t1 := task.Task{
		ID:          "t-1",
		ProjectID:   "proj-1",
		Title:       "Hash",
		Objective:   "Compute hash",
		Kind:        task.KindDeterministic,
		Priority:    task.PriorityHigh,
		AuthLevel:   task.AuthLevelObserve,
		State:       task.StateReady,
		MaxAttempts: 2,
		Timeout:     5 * time.Second,
		ToolID:      "hash.sha256",
		ToolInput:   map[string]any{"path": "a.txt"},
	}
	t2 := task.Task{
		ID:           "t-2",
		ProjectID:    "proj-1",
		Title:        "Measure",
		Objective:    "Measure after t-1",
		Kind:         task.KindDeterministic,
		Priority:     task.PriorityNormal,
		AuthLevel:    task.AuthLevelObserve,
		Dependencies: []string{"t-1"},
		State:        task.StatePending,
		MaxAttempts:  1,
		Timeout:      5 * time.Second,
		ToolID:       "exec.measure",
	}

	if err := st.Create(ctx, t1); err != nil {
		t.Fatalf("create t1: %v", err)
	}
	if err := st.Create(ctx, t1); !errors.Is(err, task.ErrDuplicateTask) {
		t.Fatalf("expected ErrDuplicateTask, got %v", err)
	}
	if err := st.Create(ctx, t2); err != nil {
		t.Fatalf("create t2: %v", err)
	}

	// Dependência circular t1 -> t2 -> t1 deve ser rejeitada.
	t1Cycle := t1
	t1Cycle.Dependencies = []string{"t-2"}
	if err := st.Update(ctx, t1Cycle); !errors.Is(err, task.ErrCircularDependency) {
		t.Fatalf("expected ErrCircularDependency, got %v", err)
	}

	// ClaimForExecution atômico impede execução duplicada.
	claimed, err := st.ClaimForExecution(ctx, "t-1", time.Now().UTC())
	if err != nil {
		t.Fatalf("first claim failed: %v", err)
	}
	if claimed.State != task.StateRunning || claimed.Attempts != 1 {
		t.Fatalf("unexpected claimed state: %+v", claimed)
	}
	if _, err := st.ClaimForExecution(ctx, "t-1", time.Now().UTC()); !errors.Is(err, task.ErrAlreadyRunning) {
		t.Fatalf("expected ErrAlreadyRunning on duplicate claim, got %v", err)
	}

	// Imutabilidade de Kind.
	mutated := claimed
	mutated.Kind = task.KindAgent
	mutated.ToolID = ""
	mutated.AgentRequest = &provider.ExecutionRequest{TaskID: "t-1", Prompt: "forged"}
	if err := st.Update(ctx, mutated); !errors.Is(err, task.ErrKindImmutable) {
		t.Fatalf("expected ErrKindImmutable, got %v", err)
	}
}

func TestSharedStoreContractMemoryAndSQLite(t *testing.T) {
	t.Parallel()

	t.Run("MemoryStore", func(t *testing.T) {
		t.Parallel()
		runSharedTaskStoreContract(t, func(t *testing.T) task.Store {
			return task.NewMemoryStore()
		})
	})

	t.Run("SQLiteStore", func(t *testing.T) {
		t.Parallel()
		runSharedTaskStoreContract(t, func(t *testing.T) task.Store {
			dbPath := filepath.Join(t.TempDir(), "praxis.db")
			s, err := Open(context.Background(), dbPath, Options{InstanceID: "test-contract"})
			if err != nil {
				t.Fatalf("open sqlite: %v", err)
			}
			t.Cleanup(func() { _ = s.Close() })
			return s
		})
	})
}

func TestSQLiteReopenRecoveryAndConcurrentInstanceProtection(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	projDir := t.TempDir()

	// Instância 1 abre o banco, cadastra projeto, cria tarefa e entra em Running.
	s1, err := Open(ctx, dbPath, Options{InstanceID: "inst-1", LeaseWindow: 10 * time.Minute})
	if err != nil {
		t.Fatalf("open s1: %v", err)
	}

	// Verifica permissão restritiva 0600 no arquivo do banco.
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat db: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on sqlite db, got %o", info.Mode().Perm())
	}

	if err := s1.CreateProject(ctx, project.Project{
		ID:           "p1",
		Name:         "Fixture Project",
		RootPath:     projDir,
		Active:       true,
		MaxAuthLevel: task.AuthLevelDevLocal,
		AllowedTools: []string{"hash.sha256"},
		GitRepo:      true,
	}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	if err := s1.Create(ctx, task.Task{
		ID:          "task-crash",
		ProjectID:   "p1",
		Title:       "In-flight task",
		Objective:   "Simulate abrupt shutdown while running",
		Kind:        task.KindDeterministic,
		AuthLevel:   task.AuthLevelObserve,
		State:       task.StateReady,
		MaxAttempts: 2,
		Timeout:     5 * time.Second,
		ToolID:      "hash.sha256",
	}); err != nil {
		t.Fatalf("create task: %v", err)
	}

	if _, err := s1.ClaimForExecution(ctx, "task-crash", time.Now().UTC()); err != nil {
		t.Fatalf("claim task: %v", err)
	}
	_ = s1.RecordEvent(ctx, "task-crash", "started", "execution began")

	// Teste adversarial 1: segunda instância concorrente é bloqueada pelo lock de arquivo.
	if _, err := Open(ctx, dbPath, Options{InstanceID: "inst-2"}); !errors.Is(err, ErrInstanceLockHeld) {
		t.Fatalf("expected ErrInstanceLockHeld for concurrent instance, got %v", err)
	}

	// Teste adversarial 2: mesmo sem lock de arquivo, inst-2 NÃO pode interromper tarefa de inst-1 ainda ativa!
	s2NoLock, err := Open(ctx, dbPath, Options{InstanceID: "inst-2-inspect", SkipLock: true, LeaseWindow: 10 * time.Minute})
	if err != nil {
		t.Fatalf("open s2NoLock: %v", err)
	}
	recActive, err := s2NoLock.RecoverInterrupted(ctx, "should not touch active owner", time.Now().UTC())
	if err != nil {
		t.Fatalf("recover against active owner: %v", err)
	}
	if len(recActive) != 0 {
		t.Fatalf("second instance illegally interrupted active instance's tasks: %v", recActive)
	}
	_ = s2NoLock.Close()

	// Simula encerramento abrupto da instância 1 (sem marcar inativa).
	if err := s1.SimulateAbruptClose(); err != nil {
		t.Fatalf("abrupt close s1: %v", err)
	}

	// Instância 3 reabre após expiração da lease (simulada com LeaseWindow curto) e recupera com segurança.
	s3, err := Open(ctx, dbPath, Options{InstanceID: "inst-3", LeaseWindow: time.Nanosecond})
	if err != nil {
		t.Fatalf("open s3: %v", err)
	}
	defer s3.Close()

	// Projeto e eventos persistiram após fechamento/reabertura.
	gotProj, err := s3.GetProject(ctx, "p1")
	if err != nil || gotProj.Name != "Fixture Project" {
		t.Fatalf("project lost across reopen: %+v err=%v", gotProj, err)
	}
	events, err := s3.ListEvents(ctx, "task-crash")
	if err != nil || len(events) != 1 {
		t.Fatalf("events lost across reopen: %+v err=%v", events, err)
	}

	recovered, err := s3.RecoverInterrupted(ctx, "recovered after restart", time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatalf("recover s3: %v", err)
	}
	if len(recovered) != 1 || recovered[0] != "task-crash" {
		t.Fatalf("expected [task-crash] recovered, got %v", recovered)
	}

	gotTask, err := s3.Get(ctx, "task-crash")
	if err != nil || gotTask.State != task.StateInterrupted {
		t.Fatalf("expected task-crash Interrupted, got %+v err=%v", gotTask, err)
	}
}
