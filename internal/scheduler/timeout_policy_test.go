package scheduler

import (
	"errors"
	"strings"
	"testing"
	"time"

	"praxis/internal/selector"
)

func TestPhase2522_CategoryTimeoutDefaultsAndBounds(t *testing.T) {
	cases := []struct {
		cat        selector.TaskCategory
		wantDef    time.Duration
		wantMax    time.Duration
		wantSource string
	}{
		{selector.CategoryT0, DefaultToolTimeout, MaxToolTimeout, "tool_default"},
		{selector.CategoryT1, 10 * time.Minute, 30 * time.Minute, "category_default"},
		{selector.CategoryT2, 20 * time.Minute, 60 * time.Minute, "category_default"},
		{selector.CategoryT3, 40 * time.Minute, 120 * time.Minute, "category_default"},
		{selector.CategoryT4, 60 * time.Minute, 180 * time.Minute, "category_default"},
	}
	for _, tc := range cases {
		rt, err := ResolveTaskTimeout(TimeoutResolutionInput{Category: tc.cat})
		if err != nil {
			t.Fatalf("ResolveTaskTimeout(%s) unexpected error: %v", tc.cat, err)
		}
		if rt.Effective != tc.wantDef || rt.MaxLimit != tc.wantMax || rt.Source != tc.wantSource {
			t.Fatalf("cat=%s got eff=%s max=%s src=%s, want eff=%s max=%s src=%s",
				tc.cat, rt.Effective, rt.MaxLimit, rt.Source, tc.wantDef, tc.wantMax, tc.wantSource)
		}
	}
}

func TestPhase2522_TimeoutPrecedenceAndInvalidOverrides(t *testing.T) {
	// Precedência: task_override > plan_override > project_override > category_default
	rt, err := ResolveTaskTimeout(TimeoutResolutionInput{
		Category:        selector.CategoryT1,
		ProjectOverride: 12 * time.Minute,
		PlanOverride:    15 * time.Minute,
		TaskOverride:    20 * time.Minute,
	})
	if err != nil || rt.Effective != 20*time.Minute || rt.Source != "task_override" {
		t.Fatalf("expected task_override 20m, got %+v err=%v", rt, err)
	}
	rt2, err := ResolveTaskTimeout(TimeoutResolutionInput{
		Category:        selector.CategoryT1,
		ProjectOverride: 12 * time.Minute,
		PlanOverride:    15 * time.Minute,
	})
	if err != nil || rt2.Effective != 15*time.Minute || rt2.Source != "plan_override" {
		t.Fatalf("expected plan_override 15m, got %+v err=%v", rt2, err)
	}
	rt3, err := ResolveTaskTimeout(TimeoutResolutionInput{
		Category:        selector.CategoryT1,
		ProjectOverride: 12 * time.Minute,
	})
	if err != nil || rt3.Effective != 12*time.Minute || rt3.Source != "project_override" {
		t.Fatalf("expected project_override 12m, got %+v err=%v", rt3, err)
	}

	// Override acima do máximo da categoria T1 (30m) deve ser rejeitado fail-closed.
	if _, err := ResolveTaskTimeout(TimeoutResolutionInput{
		Category:     selector.CategoryT1,
		PlanOverride: 31 * time.Minute,
	}); !errors.Is(err, ErrInvalidTimeoutPolicy) {
		t.Fatalf("expected ErrInvalidTimeoutPolicy for T1 > 30m, got %v", err)
	}

	// Override negativo deve ser rejeitado fail-closed.
	if _, err := ResolveTaskTimeout(TimeoutResolutionInput{
		Category:     selector.CategoryT2,
		TaskOverride: -5 * time.Minute,
	}); !errors.Is(err, ErrInvalidTimeoutPolicy) {
		t.Fatalf("expected ErrInvalidTimeoutPolicy for negative timeout, got %v", err)
	}
}

func TestPhase2522_DeadlinesWindowGrantAndReclassificationCompatibility(t *testing.T) {
	now := time.Date(2026, 12, 3, 23, 50, 0, 0, time.UTC)
	dl := ComputeExecutionDeadlines(now, 10*time.Minute, "documentation")
	if dl.ImplementationTimeout != 10*time.Minute {
		t.Fatalf("expected impl=10m, got %s", dl.ImplementationTimeout)
	}
	if dl.ExternalProcessTimeout != 10*time.Minute+DefaultStartupTimeout+DefaultShutdownCleanupTimeout {
		t.Fatalf("unexpected external process timeout: %s", dl.ExternalProcessTimeout)
	}
	if dl.ValidationTimeout != DefaultDocValidationTimeout {
		t.Fatalf("expected doc validation timeout %s, got %s", DefaultDocValidationTimeout, dl.ValidationTimeout)
	}
	if dl.TotalOperationalBudget != dl.ExternalProcessTimeout+dl.ValidationTimeout {
		t.Fatalf("total operational budget mismatch: %s", dl.TotalOperationalBudget)
	}

	// 1. Janela insuficiente (apenas 5m restantes para budget total > 12m): nunca reduz silenciosamente!
	winShort := WindowEvaluation{Allowed: true, Remaining: 5 * time.Minute}
	grantOK := &OperationalGrant{ID: "g1", ExpiresAt: now.Add(2 * time.Hour), MaxDuration: 2 * time.Hour}
	repWin := EvaluateDeadlineCompatibility(now, dl, winShort, grantOK, selector.CategoryT1, selector.CategoryT1, true)
	if repWin.Compatible || !strings.Contains(strings.Join(repWin.BlockingReasons, ";"), "tempo restante da janela") {
		t.Fatalf("expected window incompatibility, got %+v", repWin)
	}

	// 2. Concessão com expiração insuficiente (apenas 8m restantes)
	winOK := WindowEvaluation{Allowed: true, Remaining: 4 * time.Hour}
	grantShortExp := &OperationalGrant{ID: "g2", ExpiresAt: now.Add(8 * time.Minute), MaxDuration: 2 * time.Hour}
	repGrantExp := EvaluateDeadlineCompatibility(now, dl, winOK, grantShortExp, selector.CategoryT1, selector.CategoryT1, true)
	if repGrantExp.Compatible || !strings.Contains(strings.Join(repGrantExp.BlockingReasons, ";"), "tempo restante da concessão") {
		t.Fatalf("expected grant expiration incompatibility, got %+v", repGrantExp)
	}

	// 3. Concessão com MaxDuration insuficiente (5m)
	grantShortDur := &OperationalGrant{ID: "g3", ExpiresAt: now.Add(2 * time.Hour), MaxDuration: 5 * time.Minute}
	repGrantDur := EvaluateDeadlineCompatibility(now, dl, winOK, grantShortDur, selector.CategoryT1, selector.CategoryT1, true)
	if repGrantDur.Compatible || !strings.Contains(strings.Join(repGrantDur.BlockingReasons, ";"), "duração máxima da concessão") {
		t.Fatalf("expected grant max_duration incompatibility, got %+v", repGrantDur)
	}

	// 4. Reclassificação T1 -> T3 sem override explícito: bloqueia exigindo nova autorização ou timeout explícito!
	repReclass := EvaluateDeadlineCompatibility(now, dl, winOK, grantOK, selector.CategoryT1, selector.CategoryT3, false)
	if repReclass.Compatible || !strings.Contains(strings.Join(repReclass.BlockingReasons, ";"), "reclassificação T1->T3") {
		t.Fatalf("expected reclassification T1->T3 block without explicit override, got %+v", repReclass)
	}

	// 5. Reclassificação T1 -> T3 COM override explícito do proprietário: permitido!
	repExplicit := EvaluateDeadlineCompatibility(now, dl, winOK, grantOK, selector.CategoryT1, selector.CategoryT3, true)
	if !repExplicit.Compatible {
		t.Fatalf("expected explicit owner timeout override to remain compatible, got %+v", repExplicit)
	}
}
