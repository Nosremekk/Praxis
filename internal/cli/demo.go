package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"praxis/internal/engine"
	"praxis/internal/provider"
	"praxis/internal/task"
	"praxis/internal/tools"
)

type demoReport struct {
	Mode          string                 `json:"mode"`
	Tasks         []demoTaskSummary      `json:"tasks"`
	AgentEvents   []string               `json:"agent_events"`
	Metrics       engine.MetricsSnapshot `json:"metrics"`
	ObservedNotes []string               `json:"observed_notes"`
}

type demoTaskSummary struct {
	ID          string     `json:"id"`
	Kind        task.Kind  `json:"kind"`
	State       task.State `json:"state"`
	Attempts    int        `json:"attempts"`
	Summary     string     `json:"summary,omitempty"`
	BlockReason string     `json:"block_reason,omitempty"`
}

func runDemo(args []string, stdout, stderr io.Writer, logger *slog.Logger) int {
	fs := flag.NewFlagSet("praxis demo", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "exibe o relatório da demonstração em JSON")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeDemoTopicHelp(stdout)
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis demo: %v\n", err)
		return ExitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "praxis demo: argumentos inesperados\n")
		return ExitUsage
	}

	report, err := executeOfflineDemo(context.Background(), logger)
	if err != nil {
		logger.Error("demo failed", "error", err)
		fmt.Fprintf(stderr, "praxis demo: %v\n", err)
		return ExitError
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			logger.Error("failed to encode demo report", "error", err)
			return ExitError
		}
		return ExitOK
	}

	fmt.Fprintln(stdout, "=== Praxis Phase 1.2 — Demonstração Híbrida Offline (Zero Rede / Zero Tokens) ===")
	for _, t := range report.Tasks {
		line := fmt.Sprintf("  [%s] %-16s kind=%-13s attempts=%d", t.State, t.ID, t.Kind, t.Attempts)
		if t.Summary != "" {
			line += " summary=" + t.Summary
		}
		if t.BlockReason != "" {
			line += " reason=" + t.BlockReason
		}
		fmt.Fprintln(stdout, line)
	}
	fmt.Fprintf(stdout, "\nEventos do agente simulado (%d):\n", len(report.AgentEvents))
	for _, ev := range report.AgentEvents {
		fmt.Fprintf(stdout, "  - %s\n", ev)
	}
	fmt.Fprintf(stdout, "\nMétricas factuais: determinísticas=%d agentes=%d chamadas_provedor=%d sucessos=%d bloqueios=%d ferramentas=%v\n",
		report.Metrics.DeterministicTasks,
		report.Metrics.AgentTasks,
		report.Metrics.ProviderCalls,
		report.Metrics.Succeeded,
		report.Metrics.Blocked,
		report.Metrics.ToolUsage,
	)
	return ExitOK
}

// executeOfflineDemo executa em diretório temporário descartável as etapas da Seção 14
// sem acessar rede, sem consumir tokens e sem alterar projetos reais.
func executeOfflineDemo(ctx context.Context, logger *slog.Logger) (demoReport, error) {
	tmpDir, err := os.MkdirTemp("", "praxis-demo-*")
	if err != nil {
		return demoReport{}, fmt.Errorf("create temp workspace: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	fixtureFile := filepath.Join(tmpDir, "fixture.txt")
	if err := os.WriteFile(fixtureFile, []byte("praxis deterministic-first demo fixture\n"), 0o600); err != nil {
		return demoReport{}, fmt.Errorf("write fixture: %w", err)
	}

	store := task.NewMemoryStore()

	// 1. Tarefa determinística: calcula SHA-256 do fixture descartável.
	if err := store.Create(ctx, task.Task{
		ID:          "demo-det-1",
		ProjectID:   "praxis-demo",
		Title:       "Hash do arquivo fixture",
		Objective:   "Calcular SHA-256 deterministicamente sem usar IA",
		Kind:        task.KindDeterministic,
		Priority:    task.PriorityHigh,
		AuthLevel:   task.AuthLevelObserve,
		State:       task.StateReady,
		MaxAttempts: 1,
		Timeout:     5 * time.Second,
		ToolID:      "hash.sha256",
		ToolInput:   map[string]any{"path": "fixture.txt"},
	}); err != nil {
		return demoReport{}, err
	}

	// 2. Tarefa de agente simulado bem-sucedida com eventos progressivos.
	if err := store.Create(ctx, task.Task{
		ID:           "demo-agent-1",
		ProjectID:    "praxis-demo",
		Title:        "Planejamento simulado",
		Objective:    "Demonstrar despacho e eventos progressivos sem inferência real",
		Kind:         task.KindAgent,
		Priority:     task.PriorityNormal,
		AuthLevel:    task.AuthLevelPlan,
		Dependencies: []string{"demo-det-1"},
		State:        task.StatePending,
		MaxAttempts:  1,
		Timeout:      5 * time.Second,
		AgentRequest: &provider.ExecutionRequest{
			TaskID: "demo-agent-1",
			Prompt: "simulate structured planning",
		},
	}); err != nil {
		return demoReport{}, err
	}

	// 3. Tarefa de agente simulado bloqueada por condição financeira desconhecida (sem retry).
	if err := store.Create(ctx, task.Task{
		ID:           "demo-agent-2",
		ProjectID:    "praxis-demo",
		Title:        "Agente bloqueado financeiramente",
		Objective:    "Demonstrar bloqueio fail-closed sem repetição automática",
		Kind:         task.KindAgent,
		Priority:     task.PriorityCritical,
		AuthLevel:    task.AuthLevelPlan,
		Dependencies: []string{"demo-agent-1"},
		State:        task.StatePending,
		MaxAttempts:  3,
		Timeout:      5 * time.Second,
		AgentRequest: &provider.ExecutionRequest{
			TaskID:    "demo-agent-2",
			Prompt:    "attempt execution without verified financial safety",
			Financial: provider.FinancialStatus{State: provider.FinancialUnknown},
		},
	}); err != nil {
		return demoReport{}, err
	}

	// 4. Outra tarefa determinística elegível que continua executando mesmo após o bloqueio do agente.
	if err := store.Create(ctx, task.Task{
		ID:           "demo-det-2",
		ProjectID:    "praxis-demo",
		Title:        "Consolidação de medição determinística",
		Objective:    "Demonstrar continuidade determinística quando tarefa de IA está bloqueada",
		Kind:         task.KindDeterministic,
		Priority:     task.PriorityLow,
		AuthLevel:    task.AuthLevelObserve,
		Dependencies: []string{"demo-det-1"},
		State:        task.StatePending,
		MaxAttempts:  1,
		Timeout:      5 * time.Second,
		ToolID:       "exec.measure",
		ToolInput: map[string]any{
			"label":        "demo-summary",
			"durations_ms": []int64{1, 2},
			"exit_codes":   []int{0, 0},
		},
	}); err != nil {
		return demoReport{}, err
	}

	var events []string
	sim := provider.NewSimulatedProvider(provider.SimulatedConfig{
		Scenario:      provider.ScenarioProgressiveEvents,
		Output:        "simulated-plan-ok",
		ProgressSteps: []string{"reading fixture summary", "producing simulated plan"},
	})

	eng, err := engine.New(engine.Config{
		Store:        store,
		Tools:        tools.NewDefaultRegistry(),
		Provider:     sim,
		WorkDir:      tmpDir,
		MaxAuthLevel: task.AuthLevelDevLocal,
		Concurrency:  1,
		OnAgentEvent: func(taskID string, ev provider.Event) {
			events = append(events, fmt.Sprintf("%s#%d [%s] %s", taskID, ev.Sequence, ev.Type, ev.Message))
		},
	})
	if err != nil {
		return demoReport{}, err
	}

	logger.Debug("starting offline phase 1.2 demo")
	if err := eng.RunAll(ctx); err != nil {
		return demoReport{}, err
	}

	allTasks, err := store.List(ctx)
	if err != nil {
		return demoReport{}, err
	}

	summaries := make([]demoTaskSummary, 0, len(allTasks))
	for _, t := range allTasks {
		s := demoTaskSummary{
			ID:          t.ID,
			Kind:        t.Kind,
			State:       t.State,
			Attempts:    t.Attempts,
			BlockReason: t.BlockReason,
		}
		if t.Result != nil {
			s.Summary = t.Result.Summary
		}
		summaries = append(summaries, s)
	}

	return demoReport{
		Mode:        "offline-simulated",
		Tasks:       summaries,
		AgentEvents: events,
		Metrics:     eng.Metrics(),
		ObservedNotes: []string{
			"zero network calls",
			"zero AI tokens consumed",
			"disposable temp workspace cleaned up",
		},
	}, nil
}

func writeDemoTopicHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis demo [-json]

Executa uma demonstração offline reproduzível do motor híbrido em diretório
temporário descartável (ferramentas determinísticas + SimulatedProvider).

Opções:
  -json   Formata o relatório factual da demonstração como JSON
`)
}
