// Package provider define os contratos agnósticos de fornecedores de agentes,
// proteções financeiras determinísticas e o fornecedor simulado para testes.
package provider

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// TransportKind identifica o mecanismo local de transporte utilizado pelo fornecedor.
type TransportKind string

const (
	TransportUnknown   TransportKind = "unknown"
	TransportACP       TransportKind = "acp"
	TransportCLI       TransportKind = "cli"
	TransportSimulated TransportKind = "simulated"
)

// ValidationState distingue explicitamente capacidades apenas anunciadas das validadas.
type ValidationState string

const (
	ValidationUnknown     ValidationState = "unknown"
	ValidationAnnounced   ValidationState = "announced_unvalidated"
	ValidationValidated   ValidationState = "validated"
	ValidationUnavailable ValidationState = "unavailable"
)

// AvailabilityState representa o estado de disponibilidade local do fornecedor ou modelo.
type AvailabilityState string

const (
	AvailabilityUnknown     AvailabilityState = "unknown"
	AvailabilityAvailable   AvailabilityState = "available"
	AvailabilityUnavailable AvailabilityState = "unavailable"
	AvailabilityDegraded    AvailabilityState = "degraded"
)

// FinancialState representa explicitamente a condição financeira verificada de execução.
// É distinto do estado de cota: cota desconhecida não implica insegurança financeira,
// mas condição financeira desconhecida ou não verificada bloqueia qualquer inferência real.
type FinancialState string

const (
	FinancialUnknown        FinancialState = "unknown"
	FinancialUnverified     FinancialState = "unverified"
	FinancialSafeVerified   FinancialState = "safe_verified"
	FinancialUnsafePaidRisk FinancialState = "unsafe_paid_risk"
)

// AuthState representa o estado observável de autenticação do fornecedor.
type AuthState string

const (
	AuthUnknown         AuthState = "unknown"
	AuthUnauthenticated AuthState = "unauthenticated"
	AuthAuthenticated   AuthState = "authenticated"
	AuthAmbiguous       AuthState = "ambiguous"
)

// Outcome representa o desfecho determinístico de uma solicitação de execução.
type Outcome string

const (
	OutcomeUnknown    Outcome = "unknown"
	OutcomeSucceeded  Outcome = "succeeded"
	OutcomeFailed     Outcome = "failed"
	OutcomeTimeout    Outcome = "timeout"
	OutcomeCanceled   Outcome = "canceled"
	OutcomeIncomplete Outcome = "incomplete"
	OutcomeInvalid    Outcome = "invalid"
)

// ErrorKind classifica falhas de fornecedor em categorias canônicas independentes de implementação.
type ErrorKind string

const (
	ErrKindUnknown                ErrorKind = "unknown"
	ErrKindFinancialBlocked       ErrorKind = "financial_blocked"
	ErrKindAuthUnknown            ErrorKind = "auth_unknown"
	ErrKindAuthRequired           ErrorKind = "auth_required"
	ErrKindQuotaExhausted         ErrorKind = "quota_exhausted"
	ErrKindCapabilityNotValidated ErrorKind = "capability_not_validated"
	ErrKindForbiddenArg           ErrorKind = "forbidden_arg"
	ErrKindInvalidRequest         ErrorKind = "invalid_request"
	ErrKindTimeout                ErrorKind = "timeout"
	ErrKindCanceled               ErrorKind = "canceled"
	ErrKindExecutionFailed        ErrorKind = "execution_failed"
	ErrKindInvalidResult          ErrorKind = "invalid_result"
	ErrKindUnavailable            ErrorKind = "unavailable"
	ErrKindModelUnavailable       ErrorKind = "model_unavailable"
	ErrKindInvalidArgument        ErrorKind = "invalid_argument"
	ErrKindSandboxInitFailed      ErrorKind = "sandbox_init_failed"
)

// ProviderError encapsula um erro classificado originado da camada de fornecedores.
type ProviderError struct {
	Kind       ErrorKind
	ProviderID string
	Message    string
	Err        error
}

func (e *ProviderError) Error() string {
	if e == nil {
		return "<nil>"
	}
	prefix := fmt.Sprintf("provider[%s] (%s)", e.ProviderID, e.Kind)
	if e.ProviderID == "" {
		prefix = fmt.Sprintf("provider (%s)", e.Kind)
	}
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", prefix, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", prefix, e.Message)
}

func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// KindOf extrai a classificação canônica de um erro de provedor.
func KindOf(err error) ErrorKind {
	if err == nil {
		return ErrKindUnknown
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Kind
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrKindTimeout
	}
	if errors.Is(err, context.Canceled) {
		return ErrKindCanceled
	}
	return ErrKindUnknown
}

// Info identifica um fornecedor de agentes sem expor detalhes proprietários.
type Info struct {
	ID        string
	Name      string
	Transport TransportKind
	Version   string
}

// Capability descreve uma funcionalidade suportada e seu grau real de validação.
type Capability struct {
	Name  string
	State ValidationState
	Note  string
}

// FinancialEvidenceSource identifica a origem da evidência usada para justificar
// a condição financeira. Evidências originadas de declarações do agente, entrada
// arbitrária de tarefas ou simulações nunca podem autorizar inferência real.
type FinancialEvidenceSource string

const (
	EvidenceSourceUnknown          FinancialEvidenceSource = "unknown"
	EvidenceSourceAgentClaim       FinancialEvidenceSource = "agent_claim"
	EvidenceSourceTaskInput        FinancialEvidenceSource = "task_input"
	EvidenceSourceSimulated        FinancialEvidenceSource = "simulated"
	EvidenceSourceHostPolicy       FinancialEvidenceSource = "host_policy"
	EvidenceSourceProviderOfficial FinancialEvidenceSource = "provider_official"
)

// FinancialStatus detalha a avaliação financeira atual de um fornecedor ou requisição.
// Campos privados/construtores não comprovam autenticidade isoladamente; para execução
// real, a autenticidade deve ser verificada criptograficamente por uma FinancialAuthority
// do supervisor via hmacTag.
type FinancialStatus struct {
	State      FinancialState
	Source     FinancialEvidenceSource
	Scope      string
	Evidence   string
	VerifiedAt time.Time
	ExpiresAt  time.Time
	attested   bool
	hmacTag    []byte
}

// IsAttested informa se o status financeiro foi emitido por um verificador interno confiável.
func (f FinancialStatus) IsAttested() bool {
	return f.attested
}

// AuthStatus detalha o estado conhecido de autenticação sem armazenar credenciais.
type AuthStatus struct {
	State  AuthState
	Method string
	Detail string
}

// ProbeResult consolida a verificação de disponibilidade, capacidades, autenticação e finanças.
type ProbeResult struct {
	Info         Info
	Availability AvailabilityState
	Auth         AuthStatus
	Financial    FinancialStatus
	Capabilities []Capability
	CheckedAt    time.Time
}

// CapabilityState consulta o estado de validação de uma capacidade pelo nome.
func (p ProbeResult) CapabilityState(name string) ValidationState {
	for _, c := range p.Capabilities {
		if c.Name == name {
			return c.State
		}
	}
	return ValidationUnknown
}

// ModelInfo representa um modelo descoberto sem inventar métricas ou custos não validados.
type ModelInfo struct {
	ID              string
	DisplayName     string
	Availability    AvailabilityState
	ValidationState ValidationState
}

// ExecutionRequest descreve uma solicitação mínima de execução ao fornecedor.
type ExecutionRequest struct {
	TaskID               string
	Prompt               string
	Model                string
	WorkspaceDir         string
	Timeout              time.Duration
	ExtraArgs            []string
	RequiredCapabilities []string
	Financial            FinancialStatus
}

// EventType classifica eventos estruturados emitidos durante a execução.
type EventType string

const (
	EventStarted   EventType = "started"
	EventProgress  EventType = "progress"
	EventWarning   EventType = "warning"
	EventCompleted EventType = "completed"
	EventFailed    EventType = "failed"
	EventCanceled  EventType = "canceled"
)

// Event representa um evento estruturado observado durante um turno de execução.
type Event struct {
	Type      EventType
	Timestamp time.Time
	Sequence  int
	Message   string
}

// EventSink recebe eventos progressivos durante Execute.
type EventSink func(Event)

// ExecutionResult consolida o resultado determinístico retornado por Execute.
type ExecutionResult struct {
	TaskID   string
	Outcome  Outcome
	Output   string
	Events   []Event
	Duration time.Duration
	Note     string
}

// Provider é o contrato mínimo e agnóstico implementado por cada adaptador de fornecedor.
type Provider interface {
	Info() Info
	Probe(ctx context.Context) (ProbeResult, error)
	ListModels(ctx context.Context) ([]ModelInfo, error)
	Execute(ctx context.Context, req ExecutionRequest, onEvent EventSink) (ExecutionResult, error)
}
