package selfcycle

import (
	"errors"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
	"praxis/internal/validator"
)

// FailureClass classifica deterministicamente a origem de uma falha no ciclo
// de contribuição, exclusivamente a partir de evidências estruturadas (sem IA).
type FailureClass string

const (
	FailureNone           FailureClass = ""
	FailureProvider       FailureClass = "provider_failure"
	FailureImplementation FailureClass = "implementation_failure"
	FailureScopeViolation FailureClass = "scope_violation"
	FailureValidation     FailureClass = "validation_failure"
	FailureInfrastructure FailureClass = "infrastructure_failure"
	FailureSupervisor     FailureClass = "supervisor_failure"
	FailureAuthorization  FailureClass = "authorization_failure"
	FailureUnknown        FailureClass = "unknown_failure"
)

// StageTimings separa explicitamente a duração de cada etapa do ciclo supervisionado.
type StageTimings struct {
	Preparation    string `json:"preparation,omitempty"`
	Implementation string `json:"implementation,omitempty"`
	Sync           string `json:"sync,omitempty"`
	Audit          string `json:"audit,omitempty"`
	Validation     string `json:"validation,omitempty"`
	Total          string `json:"total,omitempty"`
}

// ImplementerTelemetry captura telemetria de execução do container e tempos
// de implementação/sincronização sem depender de estimativas.
type ImplementerTelemetry struct {
	ContainerMetrics   *isolation.ResourceMetrics `json:"container_metrics,omitempty"`
	ContainerCleanedUp *bool                      `json:"container_cleaned_up,omitempty"`
	ImplementationDur  time.Duration              `json:"-"`
	SyncDur            time.Duration              `json:"-"`
}

// ClassifyCycleFailure classifica deterministicamente o desfecho do ciclo a partir
// do erro retornado, do relatório de validação independente e dos metadados do fornecedor.
func ClassifyCycleFailure(cycleErr error, rep *validator.ValidationReport, meta *provider.CLIExecutionMetadata) FailureClass {
	if cycleErr == nil && rep != nil && rep.Comparison.Verdict == validator.VerdictApprovedTechnical {
		return FailureNone
	}

	if cycleErr != nil {
		if provider.KindOf(cycleErr) == provider.ErrKindFinancialBlocked {
			return FailureAuthorization
		}
		if errors.Is(cycleErr, ErrAgentConfinementBlocked) ||
			errors.Is(cycleErr, isolation.ErrBackendUnavailable) ||
			errors.Is(cycleErr, isolation.ErrBackendPrepare) ||
			errors.Is(cycleErr, isolation.ErrIsolationUnavailable) {
			return FailureInfrastructure
		}
		if errors.Is(cycleErr, ErrWorkspaceSyncViolation) {
			return FailureScopeViolation
		}
		if meta != nil && meta.ExitCode != 0 {
			return FailureProvider
		}
		var provErr *provider.ProviderError
		if errors.As(cycleErr, &provErr) {
			return FailureProvider
		}
		msg := strings.ToLower(cycleErr.Error())
		if strings.Contains(msg, "sqlite") || strings.Contains(msg, "supervisor") || strings.Contains(msg, "evidence") {
			return FailureSupervisor
		}
		return FailureUnknown
	}

	if rep == nil {
		return FailureUnknown
	}
	if len(rep.Comparison.ProtectedFilesTouched) > 0 || len(rep.Comparison.ScopeViolations) > 0 {
		return FailureScopeViolation
	}
	if len(rep.Audit.Findings) > 0 {
		return FailureImplementation
	}
	if rep.CandidateRun != nil {
		cr := rep.CandidateRun
		if cr.FormatStatus == validator.CheckFailed ||
			cr.VetStatus == validator.CheckFailed ||
			cr.TestStatus == validator.CheckFailed ||
			cr.RaceStatus == validator.CheckFailed ||
			cr.BuildStatus == validator.CheckFailed {
			return FailureValidation
		}
	}
	if rep.Comparison.Verdict == validator.VerdictBlocked {
		return FailureInfrastructure
	}
	if rep.Comparison.Verdict == validator.VerdictRejected {
		return FailureValidation
	}
	return FailureUnknown
}
