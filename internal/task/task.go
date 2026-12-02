// Package task define o modelo de domínio de tarefas, sua máquina de estados
// explícita e o contrato mínimo de persistência.
package task

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"praxis/internal/provider"
)

// Kind separa explicitamente tarefas determinísticas de tarefas de agentes de IA.
type Kind string

const (
	KindDeterministic Kind = "deterministic"
	KindAgent         Kind = "agent"
)

// State representa o estado explícito de uma tarefa na máquina de estados.
type State string

const (
	StatePending          State = "pending"
	StateReady            State = "ready"
	StateRunning          State = "running"
	StateSucceeded        State = "succeeded"
	StateFailed           State = "failed"
	StateBlocked          State = "blocked"
	StateCanceled         State = "canceled"
	StateInterrupted      State = "interrupted"
	StateAwaitingApproval State = "awaiting_approval"
)

// Priority influencia apenas a ordenação na fila, nunca o nível de autorização.
type Priority int

const (
	PriorityLow                Priority = 1
	PriorityNormal             Priority = 2
	PriorityHigh               Priority = 3
	PriorityCritical           Priority = 4
	PriorityUrgent             Priority = 5
	DefaultOperationalPriority Priority = 4
)

// AuthLevel representa os níveis graduais de autorização N0..N5.
type AuthLevel int

const (
	AuthLevelObserve   AuthLevel = 0
	AuthLevelPlan      AuthLevel = 1
	AuthLevelDevLocal  AuthLevel = 2
	AuthLevelGitRemote AuthLevel = 3
	AuthLevelMerge     AuthLevel = 4
	AuthLevelDeploy    AuthLevel = 5
)

var (
	ErrInvalidTask        = errors.New("invalid task")
	ErrTaskNotFound       = errors.New("task not found")
	ErrDuplicateTask      = errors.New("duplicate task id")
	ErrIllegalTransition  = errors.New("illegal state transition")
	ErrAlreadyRunning     = errors.New("task already running")
	ErrMaxAttemptsReached = errors.New("max attempts reached")
	ErrKindImmutable      = errors.New("task kind cannot be changed")
	ErrCircularDependency = errors.New("circular task dependency detected")
)

// Result registra o desfecho factual da última execução concluída de uma tarefa.
type Result struct {
	Summary  string         `json:"summary"`
	ExitCode int            `json:"exit_code"`
	Output   string         `json:"output,omitempty"`
	Stderr   string         `json:"stderr,omitempty"`
	Duration time.Duration  `json:"duration"`
	Data     map[string]any `json:"data,omitempty"`
}

// Task representa uma unidade rastreável de trabalho no Praxis.
type Task struct {
	ID                 string                     `json:"id"`
	ProjectID          string                     `json:"project_id"`
	Title              string                     `json:"title"`
	Objective          string                     `json:"objective"`
	Kind               Kind                       `json:"kind"`
	Priority           Priority                   `json:"priority"`
	AuthLevel          AuthLevel                  `json:"auth_level"`
	Scope              []string                   `json:"scope,omitempty"`
	ValidationProfile  string                     `json:"validation_profile,omitempty"`
	RequestedModel     string                     `json:"requested_model,omitempty"`
	Dependencies       []string                   `json:"dependencies,omitempty"`
	State              State                      `json:"state"`
	Attempts           int                        `json:"attempts"`
	MaxAttempts        int                        `json:"max_attempts"`
	Timeout            time.Duration              `json:"timeout"`
	CreatedAt          time.Time                  `json:"created_at"`
	UpdatedAt          time.Time                  `json:"updated_at"`
	StartedAt          *time.Time                 `json:"started_at,omitempty"`
	CompletedAt        *time.Time                 `json:"completed_at,omitempty"`
	ToolID             string                     `json:"tool_id,omitempty"`
	ToolInput          map[string]any             `json:"tool_input,omitempty"`
	AgentRequest       *provider.ExecutionRequest `json:"agent_request,omitempty"`
	Result             *Result                    `json:"result,omitempty"`
	OperationalOutcome string                     `json:"operational_outcome,omitempty"`
	EvidenceRefs       []string                   `json:"evidence_refs,omitempty"`
	BlockReason        string                     `json:"block_reason,omitempty"`
}

// Validate verifica invariantes estruturais obrigatórias da tarefa.
func (t Task) Validate() error {
	if strings.TrimSpace(t.ID) == "" {
		return fmt.Errorf("%w: id cannot be empty", ErrInvalidTask)
	}
	if strings.TrimSpace(t.ProjectID) == "" {
		return fmt.Errorf("%w: project_id cannot be empty", ErrInvalidTask)
	}
	if strings.TrimSpace(t.Title) == "" {
		return fmt.Errorf("%w: title cannot be empty", ErrInvalidTask)
	}
	if strings.TrimSpace(t.Objective) == "" {
		return fmt.Errorf("%w: objective cannot be empty", ErrInvalidTask)
	}
	if t.AuthLevel < AuthLevelObserve || t.AuthLevel > AuthLevelDeploy {
		return fmt.Errorf("%w: auth_level %d out of range [0..5]", ErrInvalidTask, t.AuthLevel)
	}
	if t.MaxAttempts <= 0 {
		return fmt.Errorf("%w: max_attempts must be > 0", ErrInvalidTask)
	}
	if t.Attempts < 0 || t.Attempts > t.MaxAttempts {
		return fmt.Errorf("%w: attempts %d out of range [0..%d]", ErrInvalidTask, t.Attempts, t.MaxAttempts)
	}
	if t.Timeout <= 0 {
		return fmt.Errorf("%w: timeout must be > 0", ErrInvalidTask)
	}
	switch t.Kind {
	case KindDeterministic:
		if strings.TrimSpace(t.ToolID) == "" {
			return fmt.Errorf("%w: deterministic task requires tool_id", ErrInvalidTask)
		}
		if t.AgentRequest != nil {
			return fmt.Errorf("%w: deterministic task cannot carry agent_request", ErrInvalidTask)
		}
	case KindAgent:
		if t.AgentRequest == nil && t.State != StatePending && t.State != StateBlocked && t.State != StateCanceled {
			return fmt.Errorf("%w: agent task requires agent_request when state=%s", ErrInvalidTask, t.State)
		}
		if strings.TrimSpace(t.ToolID) != "" {
			return fmt.Errorf("%w: agent task cannot carry deterministic tool_id", ErrInvalidTask)
		}
	default:
		return fmt.Errorf("%w: unsupported task kind %q", ErrInvalidTask, t.Kind)
	}
	for _, dep := range t.Dependencies {
		if dep == t.ID {
			return fmt.Errorf("%w: task %q cannot depend on itself", ErrInvalidTask, t.ID)
		}
	}
	return nil
}

// Clone devolve uma cópia profunda segura da tarefa para isolamento entre chamadas.
func (t Task) Clone() Task {
	cp := t
	if len(t.Dependencies) > 0 {
		cp.Dependencies = append([]string(nil), t.Dependencies...)
	}
	if len(t.Scope) > 0 {
		cp.Scope = append([]string(nil), t.Scope...)
	}
	if t.StartedAt != nil {
		ts := *t.StartedAt
		cp.StartedAt = &ts
	}
	if t.CompletedAt != nil {
		ts := *t.CompletedAt
		cp.CompletedAt = &ts
	}
	if len(t.EvidenceRefs) > 0 {
		cp.EvidenceRefs = append([]string(nil), t.EvidenceRefs...)
	}
	if len(t.ToolInput) > 0 {
		cp.ToolInput = make(map[string]any, len(t.ToolInput))
		for k, v := range t.ToolInput {
			cp.ToolInput[k] = v
		}
	}
	if t.AgentRequest != nil {
		reqCopy := *t.AgentRequest
		if len(t.AgentRequest.ExtraArgs) > 0 {
			reqCopy.ExtraArgs = append([]string(nil), t.AgentRequest.ExtraArgs...)
		}
		if len(t.AgentRequest.RequiredCapabilities) > 0 {
			reqCopy.RequiredCapabilities = append([]string(nil), t.AgentRequest.RequiredCapabilities...)
		}
		cp.AgentRequest = &reqCopy
	}
	if t.Result != nil {
		resCopy := *t.Result
		if len(t.Result.Data) > 0 {
			resCopy.Data = make(map[string]any, len(t.Result.Data))
			for k, v := range t.Result.Data {
				resCopy.Data[k] = v
			}
		}
		cp.Result = &resCopy
	}
	return cp
}
