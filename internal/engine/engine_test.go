package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"praxis/internal/provider"
	"praxis/internal/task"
	"praxis/internal/tools"
)

func TestHybridQueueContinuesDeterministicWhenAgentFinanciallyBlocked(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha\n"), 0o600); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("beta\n"), 0o600); err != nil {
		t.Fatalf("write b.txt: %v", err)
	}

	store := task.NewMemoryStore()
	ctx := context.Background()

	// Tarefa 1: Determinística (alta prioridade)
	if err := store.Create(ctx, task.Task{
		ID:          "det-1",
		ProjectID:   "praxis",
		Title:       "Hash a.txt",
		Objective:   "Compute SHA-256 of a.txt",
		Kind:        task.KindDeterministic,
		Priority:    task.PriorityHigh,
		AuthLevel:   task.AuthLevelObserve,
		State:       task.StateReady,
		MaxAttempts: 2,
		Timeout:     5 * time.Second,
		ToolID:      "hash.sha256",
		ToolInput:   map[string]any{"path": "a.txt"},
	}); err != nil {
		t.Fatalf("create det-1: %v", err)
	}

	// Tarefa 2: Agente bloqueado por condição financeira desconhecida (prioridade crítica, mas bloqueia sem retry!)
	if err := store.Create(ctx, task.Task{
		ID:           "agent-blocked",
		ProjectID:    "praxis",
		Title:        "Agent task blocked financially",
		Objective:    "Should block fail-closed without retrying",
		Kind:         task.KindAgent,
		Priority:     task.PriorityCritical,
		AuthLevel:    task.AuthLevelPlan,
		Dependencies: []string{"det-1"},
		State:        task.StatePending,
		MaxAttempts:  3,
		Timeout:      5 * time.Second,
		AgentRequest: &provider.ExecutionRequest{
			TaskID: "agent-blocked",
			Prompt: "plan refactor",
		},
	}); err != nil {
		t.Fatalf("create agent-blocked: %v", err)
	}

	// Tarefa 3: Dependente da tarefa de agente bloqueada -> NUNCA pode executar!
	if err := store.Create(ctx, task.Task{
		ID:           "det-dependent-of-blocked",
		ProjectID:    "praxis",
		Title:        "Must wait for agent-blocked",
		Objective:    "Never bypass unsatisfied dependency",
		Kind:         task.KindDeterministic,
		Priority:     task.PriorityCritical,
		AuthLevel:    task.AuthLevelObserve,
		Dependencies: []string{"agent-blocked"},
		State:        task.StatePending,
		MaxAttempts:  1,
		Timeout:      5 * time.Second,
		ToolID:       "hash.sha256",
		ToolInput:    map[string]any{"path": "b.txt"},
	}); err != nil {
		t.Fatalf("create det-dependent: %v", err)
	}

	// Tarefa 4: Determinística independente -> DEVE executar mesmo após agente bloqueado!
	if err := store.Create(ctx, task.Task{
		ID:           "det-2-independent",
		ProjectID:    "praxis",
		Title:        "Hash b.txt independently",
		Objective:    "Deterministic work continues when agent is blocked",
		Kind:         task.KindDeterministic,
		Priority:     task.PriorityNormal,
		AuthLevel:    task.AuthLevelObserve,
		Dependencies: []string{"det-1"},
		State:        task.StatePending,
		MaxAttempts:  1,
		Timeout:      5 * time.Second,
		ToolID:       "hash.sha256",
		ToolInput:    map[string]any{"path": "b.txt"},
	}); err != nil {
		t.Fatalf("create det-2: %v", err)
	}

	sim := provider.NewSimulatedProvider(provider.SimulatedConfig{
		Scenario: provider.ScenarioFinancialUnknown,
	})

	eng, err := New(Config{
		Store:        store,
		Tools:        tools.NewDefaultRegistry(),
		Provider:     sim,
		WorkDir:      dir,
		MaxAuthLevel: task.AuthLevelDevLocal,
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}

	if err := eng.RunAll(ctx); err != nil {
		t.Fatalf("RunAll error: %v", err)
	}

	t1, _ := store.Get(ctx, "det-1")
	t2, _ := store.Get(ctx, "agent-blocked")
	t3, _ := store.Get(ctx, "det-dependent-of-blocked")
	t4, _ := store.Get(ctx, "det-2-independent")

	if t1.State != task.StateSucceeded {
		t.Fatalf("expected det-1 succeeded, got %q", t1.State)
	}
	if t2.State != task.StateBlocked || t2.Attempts != 1 {
		t.Fatalf("expected agent-blocked Blocked with exactly 1 attempt (no retry), got state=%q attempts=%d", t2.State, t2.Attempts)
	}
	if t3.State != task.StatePending || t3.Attempts != 0 {
		t.Fatalf("expected dependent task to remain Pending with 0 attempts, got state=%q attempts=%d", t3.State, t3.Attempts)
	}
	if t4.State != task.StateSucceeded {
		t.Fatalf("expected independent deterministic task det-2 succeeded, got %q", t4.State)
	}

	metrics := eng.Metrics()
	if metrics.DeterministicTasks != 2 || metrics.AgentTasks != 1 || metrics.ProviderCalls != 1 {
		t.Fatalf("unexpected metrics counts: %+v", metrics)
	}
	if metrics.ToolUsage["hash.sha256"] != 2 {
		t.Fatalf("expected hash.sha256 usage=2, got %v", metrics.ToolUsage)
	}
	if metrics.ObservedTokens != nil {
		t.Fatalf("expected nil ObservedTokens when provider reports none, got %v", *metrics.ObservedTokens)
	}
}

func TestEngineAuthLevelGateAndSimulatedAgentEvents(t *testing.T) {
	t.Parallel()

	store := task.NewMemoryStore()
	ctx := context.Background()

	// Tarefa com nível N3 acima do máximo autorizado N2 -> AwaitingApproval.
	if err := store.Create(ctx, task.Task{
		ID:          "needs-approval",
		ProjectID:   "praxis",
		Title:       "Needs N3",
		Objective:   "Should pause awaiting approval",
		Kind:        task.KindDeterministic,
		Priority:    task.PriorityCritical,
		AuthLevel:   task.AuthLevelGitRemote,
		State:       task.StateReady,
		MaxAttempts: 1,
		Timeout:     5 * time.Second,
		ToolID:      "exec.measure",
	}); err != nil {
		t.Fatalf("create needs-approval: %v", err)
	}

	// Tarefa de agente simulado com eventos progressivos.
	if err := store.Create(ctx, task.Task{
		ID:          "agent-ok",
		ProjectID:   "praxis",
		Title:       "Simulated progressive task",
		Objective:   "Emit progressive events",
		Kind:        task.KindAgent,
		Priority:    task.PriorityNormal,
		AuthLevel:   task.AuthLevelPlan,
		State:       task.StateReady,
		MaxAttempts: 1,
		Timeout:     5 * time.Second,
		AgentRequest: &provider.ExecutionRequest{
			TaskID: "agent-ok",
			Prompt: "analyze module",
		},
	}); err != nil {
		t.Fatalf("create agent-ok: %v", err)
	}

	var receivedEvents int
	sim := provider.NewSimulatedProvider(provider.SimulatedConfig{
		Scenario:      provider.ScenarioProgressiveEvents,
		ProgressSteps: []string{"step-a", "step-b"},
	})

	eng, err := New(Config{
		Store:        store,
		Provider:     sim,
		WorkDir:      t.TempDir(),
		MaxAuthLevel: task.AuthLevelDevLocal,
		OnAgentEvent: func(_ string, _ provider.Event) {
			receivedEvents++
		},
	})
	if err != nil {
		t.Fatalf("new engine: %v", err)
	}

	if err := eng.RunAll(ctx); err != nil {
		t.Fatalf("RunAll error: %v", err)
	}

	tApproval, _ := store.Get(ctx, "needs-approval")
	tAgent, _ := store.Get(ctx, "agent-ok")

	if tApproval.State != task.StateAwaitingApproval {
		t.Fatalf("expected needs-approval in AwaitingApproval, got %q", tApproval.State)
	}
	if tAgent.State != task.StateSucceeded {
		t.Fatalf("expected agent-ok Succeeded, got %q (reason: %s)", tAgent.State, tAgent.BlockReason)
	}
	if receivedEvents != 4 {
		t.Fatalf("expected 4 agent events (started + 2 progress + completed), got %d", receivedEvents)
	}
}
