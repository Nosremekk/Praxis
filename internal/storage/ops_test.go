package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"praxis/internal/planner"
	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/scheduler"
	"praxis/internal/selector"
	"praxis/internal/task"
)

func TestSQLiteV6_AtomicReservationsCrashUncertainAndPlanLineage(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "praxis.db")
	now := time.Now().UTC()

	store, err := Open(ctx, dbPath, Options{InstanceID: "ops-1"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if ver, err := store.SchemaVersion(ctx); err != nil || ver != 6 {
		t.Fatalf("expected schema version 6, got ver=%d err=%v", ver, err)
	}

	// 1. Reserva atômica de orçamento (max=1) + sobrevivência a crash como uncertain_consumed!
	r1, err := store.ReserveBudgetSlot(ctx, scheduler.BudgetReservation{
		GrantID: "g1", WindowKey: "win-1", TaskID: "t1", ProviderID: "antigravity-cli", ModelID: "gemini-4-carbon-high", ReservedAt: now,
	}, 1, 1)
	if err != nil || r1.State != scheduler.ReservationReserved {
		t.Fatalf("ReserveBudgetSlot 1: %+v err=%v", r1, err)
	}
	// 2ª reserva no mesmo limite deve ser bloqueada atomicamente!
	if _, err := store.ReserveBudgetSlot(ctx, scheduler.BudgetReservation{
		GrantID: "g1", WindowKey: "win-1", TaskID: "t2", ReservedAt: now,
	}, 1, 1); !errors.Is(err, scheduler.ErrBudgetExhausted) {
		t.Fatalf("expected ErrBudgetExhausted on 2nd reservation, got: %v", err)
	}

	// Simula encerramento abrupto e reinicialização do supervisor
	_ = store.SimulateAbruptClose()
	reopened, err := Open(ctx, dbPath, Options{InstanceID: "ops-2"})
	if err != nil {
		t.Fatalf("Reopen after crash: %v", err)
	}
	defer reopened.Close()

	marked, err := reopened.MarkOrphanReservationsUncertain(ctx, "crash during AI call", now.Add(time.Minute))
	if err != nil || marked != 1 {
		t.Fatalf("expected 1 orphan reservation marked uncertain, got marked=%d err=%v", marked, err)
	}
	// A reserva incerta NÃO foi liberada automaticamente -> orçamento continua esgotado (1/1)!
	if _, err := reopened.ReserveBudgetSlot(ctx, scheduler.BudgetReservation{
		GrantID: "g1", WindowKey: "win-1", TaskID: "t2", ReservedAt: now.Add(2 * time.Minute),
	}, 1, 1); !errors.Is(err, scheduler.ErrBudgetExhausted) {
		t.Fatalf("uncertain reservation must NOT be auto-released! got: %v", err)
	}

	// 2. Linhagem autorizada libera subtarefa dependente e atualiza expected_baseline!
	_ = reopened.CreateProject(ctx, project.Project{
		ID: "p6", Name: "P6", RootPath: t.TempDir(), TargetBranch: "main", Active: true,
		MaxAuthLevel: task.AuthLevelMerge, ValidationProfile: "go", AllowedScopes: []string{"internal/"},
		AllowedTools: []string{"git.repo.inventory", "git.diff.summary"}, PromotionPolicy: "explicitly_authorized_auto_integration",
	})
	p := planner.Plan{
		SchemaVersion: planner.PlanSchemaVersion, ID: "plan-lin", ProjectID: "p6", OriginalObjective: "Optimize",
		BaselineCommit: "1111111111111111111111111111111111111111", State: planner.PlanValidated,
		Limits: planner.DefaultPlanLimits(), Strategy: selector.ProfileOvernight, Provenance: "deterministic_template:localized_fix",
		Subtasks: []planner.Subtask{
			{ID: "st-code", Title: "Code", Objective: "Code", NeedsAI: true, ModifiesCode: true, Category: selector.CategoryT2, AuthLevel: task.AuthLevelDevLocal, Scope: []string{"internal/"}, ValidationProfile: "go", Priority: task.PriorityHigh, Timeout: 60 * time.Second, GeneratedPrompt: "p"},
			{ID: "st-after", Title: "After", Objective: "After", ToolID: "git.diff.summary", Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve, Dependencies: []string{"st-code"}, Priority: task.PriorityNormal, Timeout: 30 * time.Second},
		},
		CreatedAt: now, UpdatedAt: now,
	}
	_ = reopened.SavePlan(ctx, p)
	_, _ = reopened.ApprovePlan(ctx, "plan-lin", "vini", now)
	_, _, _, _ = reopened.MaterializePlanTransactional(ctx, "plan-lin", now)

	// Simula st-code parando em awaiting_approval -> st-after fica bloqueada em intermediate_candidate_not_integrated
	tCode, _ := reopened.Get(ctx, "plan-lin--st-code")
	_ = task.Transition(&tCode, task.StateRunning, "", now)
	_ = task.Transition(&tCode, task.StateAwaitingApproval, "approved_technical", now)
	_ = reopened.Update(ctx, tCode)
	_, _ = reopened.PropagateDependencyBlocks(ctx, now)

	tAfterBlocked, _ := reopened.Get(ctx, "plan-lin--st-after")
	if tAfterBlocked.State != task.StateBlocked || tAfterBlocked.OperationalOutcome != "intermediate_candidate_not_integrated" {
		t.Fatalf("expected st-after blocked awaiting integration, got %+v", tAfterBlocked)
	}

	// Após integração autorizada -> linhagem atualiza expected_baseline e desbloqueia st-after!
	unblocked, err := reopened.AdvancePlanBaselineAfterIntegration(ctx, "plan-lin", "plan-lin--st-code",
		"1111111111111111111111111111111111111111", "2222222222222222222222222222222222222222", "operational_grant:g1", now.Add(time.Minute))
	if err != nil || len(unblocked) != 1 || unblocked[0] != "plan-lin--st-after" {
		t.Fatalf("AdvancePlanBaselineAfterIntegration: unblocked=%v err=%v", unblocked, err)
	}
	tAfterReady, _ := reopened.Get(ctx, "plan-lin--st-after")
	if tAfterReady.State != task.StateReady || !containsExact(tAfterReady.EvidenceRefs, "expected_baseline:2222222222222222222222222222222222222222") {
		t.Fatalf("expected updated baseline and ready state for st-after, got %+v", tAfterReady)
	}
	lin, _ := reopened.ListPlanLineage(ctx, "plan-lin")
	if len(lin) != 1 || lin[0].IntegratedCommit != "2222222222222222222222222222222222222222" {
		t.Fatalf("expected recorded plan lineage, got %+v", lin)
	}
	_ = provider.FinancialModeSubscription
}
