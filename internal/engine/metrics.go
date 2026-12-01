// Package engine implementa o motor híbrido de execução (ferramentas determinísticas
// e provedores de agentes), fila priorizada com respeito a dependências e métricas factuais.
package engine

import (
	"sync"
	"time"

	"praxis/internal/task"
)

// ExecutionMetric registra uma tentativa individual executada pelo motor.
// ObservedTokens permanece nil sempre que o provedor não reportar consumo real.
type ExecutionMetric struct {
	TaskID         string        `json:"task_id"`
	Kind           task.Kind     `json:"kind"`
	ToolID         string        `json:"tool_id,omitempty"`
	ProviderID     string        `json:"provider_id,omitempty"`
	Attempt        int           `json:"attempt"`
	FinalState     task.State    `json:"final_state"`
	Duration       time.Duration `json:"duration"`
	ObservedTokens *int64        `json:"observed_tokens,omitempty"`
}

// MetricsSnapshot consolida métricas factuais observadas durante a execução.
type MetricsSnapshot struct {
	DeterministicTasks int               `json:"deterministic_tasks"`
	AgentTasks         int               `json:"agent_tasks"`
	ProviderCalls      int               `json:"provider_calls"`
	Succeeded          int               `json:"succeeded"`
	Failed             int               `json:"failed"`
	Blocked            int               `json:"blocked"`
	Canceled           int               `json:"canceled"`
	AwaitingApproval   int               `json:"awaiting_approval"`
	TotalAttempts      int               `json:"total_attempts"`
	TotalDuration      time.Duration     `json:"total_duration"`
	ToolUsage          map[string]int    `json:"tool_usage"`
	ObservedTokens     *int64            `json:"observed_tokens,omitempty"`
	Records            []ExecutionMetric `json:"records"`
}

// MetricsCollector coleta métricas determinísticas de forma segura para concorrência.
type MetricsCollector struct {
	mu           sync.Mutex
	seenDetTasks map[string]struct{}
	seenAgtTasks map[string]struct{}
	snapshot     MetricsSnapshot
}

func NewMetricsCollector() *MetricsCollector {
	return &MetricsCollector{
		seenDetTasks: make(map[string]struct{}),
		seenAgtTasks: make(map[string]struct{}),
		snapshot: MetricsSnapshot{
			ToolUsage: make(map[string]int),
		},
	}
}

func (m *MetricsCollector) RecordExecution(rec ExecutionMetric) {
	m.mu.Lock()
	defer m.mu.Unlock()

	switch rec.Kind {
	case task.KindDeterministic:
		m.seenDetTasks[rec.TaskID] = struct{}{}
		m.snapshot.DeterministicTasks = len(m.seenDetTasks)
		if rec.ToolID != "" {
			m.snapshot.ToolUsage[rec.ToolID]++
		}
	case task.KindAgent:
		m.seenAgtTasks[rec.TaskID] = struct{}{}
		m.snapshot.AgentTasks = len(m.seenAgtTasks)
		if rec.ProviderID != "" {
			m.snapshot.ProviderCalls++
		}
	}

	m.snapshot.TotalAttempts++
	m.snapshot.TotalDuration += rec.Duration

	if rec.ObservedTokens != nil {
		if m.snapshot.ObservedTokens == nil {
			v := *rec.ObservedTokens
			m.snapshot.ObservedTokens = &v
		} else {
			*m.snapshot.ObservedTokens += *rec.ObservedTokens
		}
	}

	switch rec.FinalState {
	case task.StateSucceeded:
		m.snapshot.Succeeded++
	case task.StateFailed:
		m.snapshot.Failed++
	case task.StateBlocked:
		m.snapshot.Blocked++
	case task.StateCanceled:
		m.snapshot.Canceled++
	case task.StateAwaitingApproval:
		m.snapshot.AwaitingApproval++
	}

	m.snapshot.Records = append(m.snapshot.Records, rec)
}

func (m *MetricsCollector) Snapshot() MetricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	cp := m.snapshot
	cp.ToolUsage = make(map[string]int, len(m.snapshot.ToolUsage))
	for k, v := range m.snapshot.ToolUsage {
		cp.ToolUsage[k] = v
	}
	cp.Records = append([]ExecutionMetric(nil), m.snapshot.Records...)
	if m.snapshot.ObservedTokens != nil {
		v := *m.snapshot.ObservedTokens
		cp.ObservedTokens = &v
	}
	return cp
}
