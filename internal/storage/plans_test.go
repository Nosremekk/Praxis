package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"praxis/internal/planner"
	"praxis/internal/project"
	"praxis/internal/selector"
	"praxis/internal/task"
)

func TestSQLiteV5_PlanPersistenceIdempotentMaterializationAndDependencyBlocks(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "praxis.db")

	store, err := Open(ctx, dbPath, Options{InstanceID: "test-v5-1"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if ver, err := store.SchemaVersion(ctx); err != nil || ver < 5 {
		t.Fatalf("expected schema version >= 5, got ver=%d err=%v", ver, err)
	}

	_ = store.CreateProject(ctx, project.Project{
		ID: "p5", Name: "P5", RootPath: t.TempDir(), TargetBranch: "main", Active: true,
		MaxAuthLevel: task.AuthLevelDevLocal, ValidationProfile: "go", AllowedScopes: []string{"internal/"},
		AllowedTools: []string{"git.repo.inventory", "go.symbols"}, PromotionPolicy: "human_approval_required",
	})

	now := time.Now().UTC()
	p := planner.Plan{
		SchemaVersion:     planner.PlanSchemaVersion,
		ID:                "plan-001",
		ProjectID:         "p5",
		OriginalObjective: "Investigate and fix",
		BaselineCommit:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		State:             planner.PlanValidated,
		Limits:            planner.DefaultPlanLimits(),
		Strategy:          selector.ProfileBalanced,
		Provenance:        "deterministic_template:localized_fix",
		Subtasks: []planner.Subtask{
			{ID: "st1", Title: "Inv", Objective: "Inv", ToolID: "git.repo.inventory", Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve, Priority: task.PriorityHigh, Timeout: 30 * time.Second},
			{ID: "st2", Title: "Fix", Objective: "Fix", NeedsAI: true, ModifiesCode: true, Category: selector.CategoryT2, AuthLevel: task.AuthLevelDevLocal, Scope: []string{"internal/"}, Dependencies: []string{"st1"}, ValidationProfile: "go", Priority: task.PriorityNormal, Timeout: 60 * time.Second, GeneratedPrompt: "prompt body", PromptHash: "hash123"},
			{ID: "st3", Title: "Check", Objective: "Check", ToolID: "go.symbols", Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve, Dependencies: []string{"st2"}, Priority: task.PriorityLow, Timeout: 30 * time.Second},
		},
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.SavePlan(ctx, p); err != nil {
		t.Fatalf("SavePlan: %v", err)
	}

	// Não permite materializar antes da aprovação
	if _, _, _, err := store.MaterializePlanTransactional(ctx, "plan-001", now); err == nil {
		t.Fatalf("expected error materializing unapproved plan")
	}

	// Aprovação explícita registra aviso de escopo
	approved, err := store.ApprovePlan(ctx, "plan-001", "vini", now)
	if err != nil || approved.State != planner.PlanApproved || approved.ApprovalNotice == "" {
		t.Fatalf("ApprovePlan: plan=%+v err=%v", approved, err)
	}

	// Materialização transacional + idempotência
	_, ids1, already1, err := store.MaterializePlanTransactional(ctx, "plan-001", now)
	if err != nil || already1 || len(ids1) != 3 {
		t.Fatalf("Materialize 1: ids=%v already=%v err=%v", ids1, already1, err)
	}
	_, ids2, already2, err := store.MaterializePlanTransactional(ctx, "plan-001", now)
	if err != nil || !already2 || len(ids2) != 3 {
		t.Fatalf("Materialize 2 (idempotent): ids=%v already=%v err=%v", ids2, already2, err)
	}

	// Simula falha em st1 -> PropagateDependencyBlocks deve bloquear st2 e st3 em cascata!
	t1, _ := store.Get(ctx, "plan-001--st1")
	_ = task.Transition(&t1, task.StateRunning, "", now)
	_ = task.Transition(&t1, task.StateFailed, "tool failed", now)
	_ = store.Update(ctx, t1)

	blocked, err := store.PropagateDependencyBlocks(ctx, now)
	if err != nil || len(blocked) != 2 {
		t.Fatalf("expected 2 cascade-blocked dependent tasks, got blocked=%v err=%v", blocked, err)
	}

	// Reinicialização: estado do plano e tarefas preservados
	_ = store.Close()
	reopened, err := Open(ctx, dbPath, Options{InstanceID: "test-v5-2"})
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer reopened.Close()

	stSum, err := reopened.GetPlanStatus(ctx, "plan-001")
	if err != nil || stSum.PlanState != planner.PlanEnqueued || stSum.CountsByState["blocked"] != 2 {
		t.Fatalf("unexpected status after restart: %+v err=%v", stSum, err)
	}
}
