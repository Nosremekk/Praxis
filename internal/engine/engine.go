package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"praxis/internal/provider"
	"praxis/internal/task"
	"praxis/internal/tools"
)

var (
	ErrRealProviderNotAllowed = errors.New("real inference provider is blocked in phase 1.2")
)

// Config configura o motor híbrido de execução.
type Config struct {
	Store        task.Store
	Tools        *tools.Registry
	Provider     provider.Provider
	WorkDir      string
	MaxAuthLevel task.AuthLevel
	Concurrency  int
	OnAgentEvent func(taskID string, ev provider.Event)
}

// Engine coordena a fila híbrida de tarefas determinísticas e de agentes simulados.
// A FinancialAuthority pertence exclusivamente à instância do supervisor e não pode
// ser substituída por tarefas ou agentes.
type Engine struct {
	store              task.Store
	tools              *tools.Registry
	provider           provider.Provider
	financialAuthority *provider.FinancialAuthority
	workDir            string
	maxAuthLevel       task.AuthLevel
	concurrency        int
	onAgentEvent       func(taskID string, ev provider.Event)
	metrics            *MetricsCollector
}

// New cria um Engine validado. Nesta fase, aceita apenas TransportSimulated para Provider.
func New(cfg Config) (*Engine, error) {
	if cfg.Store == nil {
		return nil, errors.New("engine requires a non-nil task.Store")
	}
	if cfg.Tools == nil {
		cfg.Tools = tools.NewDefaultRegistry()
	}
	if cfg.WorkDir == "" {
		cfg.WorkDir = "."
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 1
	}
	if cfg.Provider != nil && cfg.Provider.Info().Transport != provider.TransportSimulated {
		return nil, fmt.Errorf("%w: got transport %q", ErrRealProviderNotAllowed, cfg.Provider.Info().Transport)
	}
	auth, err := provider.NewFinancialAuthority()
	if err != nil {
		return nil, fmt.Errorf("init supervisor financial authority: %w", err)
	}

	return &Engine{
		store:              cfg.Store,
		tools:              cfg.Tools,
		provider:           cfg.Provider,
		financialAuthority: auth,
		workDir:            cfg.WorkDir,
		maxAuthLevel:       cfg.MaxAuthLevel,
		concurrency:        cfg.Concurrency,
		onAgentEvent:       cfg.OnAgentEvent,
		metrics:            NewMetricsCollector(),
	}, nil
}

// Metrics retorna um snapshot factual das execuções realizadas.
func (e *Engine) Metrics() MetricsSnapshot {
	return e.metrics.Snapshot()
}

// RunAll processa a fila híbrida até que não haja mais tarefas elegíveis ou o contexto seja cancelado.
// Tarefas determinísticas elegíveis continuam executando mesmo quando tarefas de IA ficam bloqueadas.
func (e *Engine) RunAll(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := e.promoteEligiblePending(ctx); err != nil {
			return err
		}

		next, found, err := e.selectNextReady(ctx)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}

		if err := e.executeOne(ctx, next); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			return err
		}
	}
}

// promoteEligiblePending promove tarefas Pending para Ready somente quando todas as
// dependências existem e estão em StateSucceeded.
func (e *Engine) promoteEligiblePending(ctx context.Context) error {
	all, err := e.store.List(ctx)
	if err != nil {
		return err
	}

	byID := make(map[string]task.Task, len(all))
	for _, t := range all {
		byID[t.ID] = t
	}

	now := time.Now().UTC()
	for _, t := range all {
		if t.State != task.StatePending {
			continue
		}
		allSatisfied := true
		for _, depID := range t.Dependencies {
			dep, ok := byID[depID]
			if !ok || dep.State != task.StateSucceeded {
				allSatisfied = false
				break
			}
		}
		if !allSatisfied {
			continue
		}
		if err := task.Transition(&t, task.StateReady, "", now); err != nil {
			return err
		}
		if err := e.store.Update(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) selectNextReady(ctx context.Context) (task.Task, bool, error) {
	all, err := e.store.List(ctx)
	if err != nil {
		return task.Task{}, false, err
	}

	byID := make(map[string]task.Task, len(all))
	for _, t := range all {
		byID[t.ID] = t
	}

	var candidates []task.Task
	now := time.Now().UTC()

	for _, t := range all {
		if t.State != task.StateReady {
			continue
		}

		// Garante novamente que nenhuma dependência foi ignorada.
		depsOK := true
		for _, depID := range t.Dependencies {
			dep, ok := byID[depID]
			if !ok || dep.State != task.StateSucceeded {
				depsOK = false
				break
			}
		}
		if !depsOK {
			continue
		}

		if t.AuthLevel > e.maxAuthLevel {
			if err := task.Transition(&t, task.StateAwaitingApproval, fmt.Sprintf("requires auth level %d (max authorized: %d)", t.AuthLevel, e.maxAuthLevel), now); err == nil {
				_ = e.store.Update(ctx, t)
			}
			continue
		}

		if t.Attempts >= t.MaxAttempts {
			if err := task.Transition(&t, task.StateBlocked, "max attempts already exhausted", now); err == nil {
				_ = e.store.Update(ctx, t)
			}
			continue
		}

		candidates = append(candidates, t)
	}

	if len(candidates) == 0 {
		return task.Task{}, false, nil
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Priority != candidates[j].Priority {
			return candidates[i].Priority > candidates[j].Priority
		}
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].ID < candidates[j].ID
	})

	return candidates[0], true, nil
}

func (e *Engine) executeOne(ctx context.Context, candidate task.Task) error {
	now := time.Now().UTC()
	claimed, err := e.store.ClaimForExecution(ctx, candidate.ID, now)
	if err != nil {
		if errors.Is(err, task.ErrAlreadyRunning) || errors.Is(err, task.ErrIllegalTransition) {
			return nil
		}
		return err
	}

	switch claimed.Kind {
	case task.KindDeterministic:
		return e.runDeterministic(ctx, claimed)
	case task.KindAgent:
		return e.runAgent(ctx, claimed)
	default:
		_ = task.Transition(&claimed, task.StateBlocked, fmt.Sprintf("unsupported task kind %q", claimed.Kind), time.Now().UTC())
		return e.store.Update(ctx, claimed)
	}
}

func (e *Engine) runDeterministic(ctx context.Context, t task.Task) error {
	start := time.Now()
	out, execErr := e.tools.Execute(ctx, t.ToolID, t.AuthLevel, e.workDir, t.Timeout, t.ToolInput)
	dur := time.Since(start)
	if out.Duration > 0 {
		dur = out.Duration
	}

	t.Result = &task.Result{
		Summary:  out.Summary,
		ExitCode: out.ExitCode,
		Output:   out.Stdout,
		Stderr:   out.Stderr,
		Duration: dur,
		Data:     out.Data,
	}

	now := time.Now().UTC()
	if execErr == nil {
		_ = task.Transition(&t, task.StateSucceeded, "", now)
		t.EvidenceRefs = append(t.EvidenceRefs, fmt.Sprintf("tool:%s:attempt-%d", t.ToolID, t.Attempts))
		e.metrics.RecordExecution(ExecutionMetric{
			TaskID:     t.ID,
			Kind:       t.Kind,
			ToolID:     t.ToolID,
			Attempt:    t.Attempts,
			FinalState: t.State,
			Duration:   dur,
		})
		return e.store.Update(ctx, t)
	}

	// Nunca converte falha determinística em chamada de IA.
	switch {
	case errors.Is(execErr, tools.ErrCommandCanceled) || errors.Is(ctx.Err(), context.Canceled):
		_ = task.Transition(&t, task.StateCanceled, execErr.Error(), now)
	case errors.Is(execErr, tools.ErrToolNotRegistered) ||
		errors.Is(execErr, tools.ErrToolUnauthorized) ||
		errors.Is(execErr, tools.ErrExecutableNotAllowed) ||
		errors.Is(execErr, tools.ErrPathOutOfScope) ||
		provider.KindOf(execErr) == provider.ErrKindForbiddenArg:
		_ = task.Transition(&t, task.StateBlocked, execErr.Error(), now)
	default:
		_ = task.Transition(&t, task.StateFailed, execErr.Error(), now)
		if t.Attempts < t.MaxAttempts {
			_ = task.Transition(&t, task.StateReady, "", now)
		}
	}

	e.metrics.RecordExecution(ExecutionMetric{
		TaskID:     t.ID,
		Kind:       t.Kind,
		ToolID:     t.ToolID,
		Attempt:    t.Attempts,
		FinalState: t.State,
		Duration:   dur,
	})
	return e.store.Update(ctx, t)
}

func (e *Engine) runAgent(ctx context.Context, t task.Task) error {
	now := time.Now().UTC()
	if e.provider == nil {
		_ = task.Transition(&t, task.StateBlocked, "no provider configured for agent task", now)
		e.metrics.RecordExecution(ExecutionMetric{
			TaskID:     t.ID,
			Kind:       t.Kind,
			Attempt:    t.Attempts,
			FinalState: t.State,
		})
		return e.store.Update(ctx, t)
	}

	req := *t.AgentRequest
	if req.TaskID == "" {
		req.TaskID = t.ID
	}
	if req.WorkspaceDir == "" {
		req.WorkspaceDir = e.workDir
	}
	if req.Timeout <= 0 {
		req.Timeout = t.Timeout
	}

	var sink provider.EventSink
	if e.onAgentEvent != nil {
		taskID := t.ID
		sink = func(ev provider.Event) {
			e.onAgentEvent(taskID, ev)
		}
	}

	start := time.Now()
	res, execErr := e.provider.Execute(ctx, req, sink)
	dur := time.Since(start)
	if res.Duration > 0 {
		dur = res.Duration
	}

	t.Result = &task.Result{
		Summary:  fmt.Sprintf("provider=%s outcome=%s", e.provider.Info().ID, res.Outcome),
		Output:   res.Output,
		Duration: dur,
		Data: map[string]any{
			"outcome":     string(res.Outcome),
			"event_count": len(res.Events),
		},
	}

	now = time.Now().UTC()
	if execErr == nil && res.Outcome == provider.OutcomeSucceeded {
		_ = task.Transition(&t, task.StateSucceeded, "", now)
		t.EvidenceRefs = append(t.EvidenceRefs, fmt.Sprintf("provider:%s:attempt-%d", e.provider.Info().ID, t.Attempts))
		e.metrics.RecordExecution(ExecutionMetric{
			TaskID:     t.ID,
			Kind:       t.Kind,
			ProviderID: e.provider.Info().ID,
			Attempt:    t.Attempts,
			FinalState: t.State,
			Duration:   dur,
		})
		return e.store.Update(ctx, t)
	}

	kind := provider.KindOf(execErr)
	switch kind {
	case provider.ErrKindCanceled:
		_ = task.Transition(&t, task.StateCanceled, execErr.Error(), now)
	case provider.ErrKindFinancialBlocked,
		provider.ErrKindQuotaExhausted,
		provider.ErrKindAuthUnknown,
		provider.ErrKindAuthRequired,
		provider.ErrKindCapabilityNotValidated,
		provider.ErrKindForbiddenArg:
		// Falhas de finanças, autenticação, cota ou capacidade não validada NÃO disparam retry.
		_ = task.Transition(&t, task.StateBlocked, execErr.Error(), now)
	default:
		reason := "agent execution failed"
		if execErr != nil {
			reason = execErr.Error()
		}
		_ = task.Transition(&t, task.StateFailed, reason, now)
		if t.Attempts < t.MaxAttempts {
			_ = task.Transition(&t, task.StateReady, "", now)
		}
	}

	e.metrics.RecordExecution(ExecutionMetric{
		TaskID:     t.ID,
		Kind:       t.Kind,
		ProviderID: e.provider.Info().ID,
		Attempt:    t.Attempts,
		FinalState: t.State,
		Duration:   dur,
	})
	return e.store.Update(ctx, t)
}
