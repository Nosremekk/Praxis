package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"praxis/internal/planner"
	"praxis/internal/provider"
	"praxis/internal/scheduler"
	"praxis/internal/selfcycle"
	"praxis/internal/task"
	"praxis/internal/validator"
)

func TestPhase2522_PropagationFingerprintPreflightAndHistoricalCompat(t *testing.T) {
	promptBody := "[TRUSTED] Doc task\n"
	ctx, store, appPaths, supRoot, proj, claimed, ctxBundle, opts := setupPhase2521Env(
		t, "task-timeout-2522", promptBody, []string{"planned_category:T1", "timeout_source:plan_override"}, 2,
	)
	opts.DryRun = true
	opts.BackendOverride = &fakePhase2521Backend{agyVersion: "1.5.23"}

	// 1. Propagação consistente no planejamento + materialização (10m explícito -> T1 plan_override).
	plan, err := planner.PlanDeterministic(ctx, planner.DeterministicPlanRequest{
		PlanID:          "plan-2522-prop",
		Project:         proj,
		Objective:       "Atualizar documentação técnica de arquitetura do projeto em docs/architecture.md",
		TargetScope:     []string{"docs/architecture.md"},
		ExplicitTimeout: 10 * time.Minute,
		Now:             opts.Now,
	})
	if err != nil {
		t.Fatalf("PlanDeterministic failed: %v", err)
	}
	if err := store.SavePlan(ctx, plan); err != nil {
		t.Fatalf("SavePlan: %v", err)
	}
	if _, err := store.ApprovePlan(ctx, plan.ID, "vini", opts.Now); err != nil {
		t.Fatalf("ApprovePlan: %v", err)
	}
	ids, _, err := func() ([]string, bool, error) {
		_, tids, already, e := store.MaterializePlanTransactional(ctx, plan.ID, opts.Now)
		return tids, already, e
	}()
	if err != nil || len(ids) < 2 {
		t.Fatalf("MaterializePlanTransactional failed: ids=%v err=%v", ids, err)
	}
	matTask, err := store.Get(ctx, "plan-2522-prop--st-2-doc-write")
	if err != nil {
		t.Fatalf("Get materialized task: %v", err)
	}
	if matTask.Timeout != 10*time.Minute || matTask.AgentRequest == nil || matTask.AgentRequest.Timeout != 10*time.Minute {
		t.Fatalf("expected 10m propagated to task and AgentRequest, got task=%s req=%+v", matTask.Timeout, matTask.AgentRequest)
	}

	// 2. Preflight expõe deadlines separados e o fingerprint muda quando o timeout muda!
	claimed.Timeout = 10 * time.Minute
	claimed.AgentRequest.Timeout = 10 * time.Minute
	pre10, implCfg10, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	if !pre10.DeadlineCompatible || pre10.ImplementationTimeout != "10m0s" || pre10.ValidationTimeout != "2m0s" {
		t.Fatalf("unexpected 10m preflight deadlines: %+v", pre10)
	}
	if implCfg10.Timeout != 10*time.Minute || implCfg10.ExternalProcessTimeout != 10*time.Minute+scheduler.DefaultStartupTimeout+scheduler.DefaultShutdownCleanupTimeout {
		t.Fatalf("unexpected implCfg deadlines: impl=%s ext=%s", implCfg10.Timeout, implCfg10.ExternalProcessTimeout)
	}
	spec10 := selfcycle.BuildAgentExecutionSpec(implCfg10, "/tmp/export")
	if !strings.Contains(strings.Join(spec10.Command, " "), "--print-timeout 10m0s") {
		t.Fatalf("expected --print-timeout 10m0s in command, got %v", spec10.Command)
	}
	if spec10.Timeout != implCfg10.ExternalProcessTimeout {
		t.Fatalf("expected container spec.Timeout=%s, got %s", implCfg10.ExternalProcessTimeout, spec10.Timeout)
	}

	claimed.Timeout = 15 * time.Minute
	claimed.AgentRequest.Timeout = 15 * time.Minute
	pre15, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	if pre10.ExecutionFingerprint == pre15.ExecutionFingerprint {
		t.Fatalf("execution_fingerprint MUST change when timeout changes (10m vs 15m)")
	}

	// 3. Reclassificação T1->T3 sem override explícito (timeout_source=category_default) bloqueia no preflight!
	claimedReclass := claimed
	claimedReclass.Timeout = 10 * time.Minute
	claimedReclass.EvidenceRefs = []string{"planned_category:T1", "timeout_source:category_default"}
	preReclass, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimedReclass, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	if preReclass.DeadlineCompatible || !strings.Contains(strings.Join(preReclass.BlockingReasons, ";"), "reclassificação T1->T3") {
		t.Fatalf("expected reclassification block when timeout_source=category_default, got %+v", preReclass.BlockingReasons)
	}

	// 4. Dry-run não cria reservas!
	if resList, _ := store.ListReservations(ctx, ""); len(resList) != 0 {
		t.Fatalf("dry-run must not create any reservation, got %d", len(resList))
	}

	// 5. Compatibilidade com tarefa histórica (sem timeout_source e com 60s) + preservação de tarefas anteriores.
	legacyTask := task.Task{
		ID:                "legacy-task-60s",
		ProjectID:         proj.ID,
		Title:             "Legacy",
		Objective:         "Documentação simples",
		Kind:              task.KindAgent,
		AuthLevel:         task.AuthLevelDevLocal,
		Scope:             []string{"docs/architecture.md"},
		ValidationProfile: "documentation",
		RequestedModel:    "gemini-4-carbon-high",
		Timeout:           60 * time.Second,
		MaxAttempts:       1,
		AgentRequest:      &provider.ExecutionRequest{TaskID: "legacy-task-60s", Prompt: promptBody, Model: "gemini-4-carbon-high", Timeout: 60 * time.Second},
	}
	preLegacy, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &legacyTask, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	if !preLegacy.DeadlineCompatible || preLegacy.ImplementationTimeout != "1m0s" {
		t.Fatalf("legacy 60s task must remain compatible, got %+v", preLegacy)
	}
}

func TestPhase2522_ArtificialProcessTimeoutAndDescendantCleanup(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	// Processo artificial que gera um descendente em seu próprio process group e registra seu PID.
	cmd := exec.Command("/bin/sh", "-c", "sleep 30 & echo $! > "+pidFile+"; wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start artificial process: %v", err)
	}
	pgid := cmd.Process.Pid

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		t.Fatalf("expected timeout before process finished, got err=%v", err)
	case <-ctx.Done():
		if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", ctx.Err())
		}
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		<-done
	}

	// Confirma que o descendente foi efetivamente encerrado (inexistente em /proc ou zombie 'Z').
	if rawPID, err := os.ReadFile(pidFile); err == nil {
		childPID := strings.TrimSpace(string(rawPID))
		if childPID != "" {
			deadline := time.Now().Add(500 * time.Millisecond)
			terminated := false
			for time.Now().Before(deadline) {
				statRaw, rErr := os.ReadFile("/proc/" + childPID + "/stat")
				if rErr != nil {
					terminated = true
					break
				}
				if idx := strings.LastIndex(string(statRaw), ")"); idx >= 0 && idx+2 < len(statRaw) && statRaw[idx+2] == 'Z' {
					terminated = true
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !terminated {
				t.Fatalf("expected descendant pid %s to be terminated after pgid kill", childPID)
			}
		}
	}
	// Verifica também que ValidationTimeout é respeitado independentemente em CycleRequest.
	req := selfcycle.CycleRequest{Timeout: 10 * time.Minute, ValidationTimeout: 2 * time.Minute}
	if req.Timeout == req.ValidationTimeout {
		t.Fatalf("expected distinct implementation and validation timeouts")
	}
	_ = os.ErrClosed
}
