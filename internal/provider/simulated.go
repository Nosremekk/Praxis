package provider

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// SimulationScenario define os comportamentos determinísticos suportados pelo SimulatedProvider.
type SimulationScenario string

const (
	ScenarioSuccess               SimulationScenario = "success"
	ScenarioExecutionFailed       SimulationScenario = "execution_failed"
	ScenarioTimeout               SimulationScenario = "timeout"
	ScenarioCanceled              SimulationScenario = "canceled"
	ScenarioQuotaExhausted        SimulationScenario = "quota_exhausted"
	ScenarioAuthUnknown           SimulationScenario = "auth_unknown"
	ScenarioFinancialUnknown      SimulationScenario = "financial_unknown"
	ScenarioCapabilityUnvalidated SimulationScenario = "capability_unvalidated"
	ScenarioProgressiveEvents     SimulationScenario = "progressive_events"
	ScenarioInvalidResult         SimulationScenario = "invalid_result"
	ScenarioIncompleteResult      SimulationScenario = "incomplete_result"
)

// SimulatedConfig configura o comportamento determinístico do fornecedor simulado.
type SimulatedConfig struct {
	ID            string
	Name          string
	Version       string
	Scenario      SimulationScenario
	Output        string
	StepDelay     time.Duration
	ProgressSteps []string
	Models        []ModelInfo
	Capabilities  []Capability
	Auth          AuthStatus
	Financial     FinancialStatus
	Availability  AvailabilityState
}

// SimulatedProvider implementa Provider localmente sem rede nem subprocessos externos.
type SimulatedProvider struct {
	cfg SimulatedConfig
}

// NewSimulatedProvider cria um fornecedor simulado com defaults seguros e determinísticos.
func NewSimulatedProvider(cfg SimulatedConfig) *SimulatedProvider {
	if cfg.ID == "" {
		cfg.ID = "simulated"
	}
	if cfg.Name == "" {
		cfg.Name = "Simulated Deterministic Provider"
	}
	if cfg.Version == "" {
		cfg.Version = "0.1.0-sim"
	}
	if cfg.Scenario == "" {
		cfg.Scenario = ScenarioSuccess
	}
	if cfg.Availability == "" {
		cfg.Availability = AvailabilityAvailable
	}
	if cfg.Auth.State == "" {
		if cfg.Scenario == ScenarioAuthUnknown {
			cfg.Auth = AuthStatus{
				State:  AuthUnknown,
				Detail: "authentication status could not be verified",
			}
		} else {
			cfg.Auth = AuthStatus{
				State:  AuthAuthenticated,
				Method: "simulated-local",
				Detail: "deterministic local test session",
			}
		}
	}
	if cfg.Financial.State == "" {
		if cfg.Scenario == ScenarioFinancialUnknown {
			cfg.Financial = FinancialStatus{
				State:  FinancialUnknown,
				Source: EvidenceSourceUnknown,
			}
		} else {
			now := time.Now().UTC()
			cfg.Financial = FinancialStatus{
				State:      FinancialSafeVerified,
				Source:     EvidenceSourceSimulated,
				Scope:      "simulated:" + cfg.ID,
				Evidence:   "simulated provider performs zero network calls and zero billing",
				VerifiedAt: now,
				ExpiresAt:  now.Add(1 * time.Hour),
			}
		}
	}
	if len(cfg.Capabilities) == 0 {
		capState := ValidationValidated
		if cfg.Scenario == ScenarioCapabilityUnvalidated {
			capState = ValidationAnnounced
		}
		cfg.Capabilities = []Capability{
			{Name: "session.execute", State: capState, Note: "simulated execution capability"},
			{Name: "events.stream", State: ValidationValidated, Note: "simulated progressive events"},
		}
	}
	if len(cfg.Models) == 0 {
		cfg.Models = []ModelInfo{
			{
				ID:              "sim-fast",
				DisplayName:     "Simulated Fast Model",
				Availability:    AvailabilityAvailable,
				ValidationState: ValidationValidated,
			},
			{
				ID:              "sim-announced-only",
				DisplayName:     "Simulated Announced Model",
				Availability:    AvailabilityUnknown,
				ValidationState: ValidationAnnounced,
			},
		}
	}
	if len(cfg.ProgressSteps) == 0 {
		cfg.ProgressSteps = []string{
			"preparing isolated prompt",
			"simulating reasoning step",
			"finalizing deterministic output",
		}
	}
	return &SimulatedProvider{cfg: cfg}
}

func (s *SimulatedProvider) Info() Info {
	return Info{
		ID:        s.cfg.ID,
		Name:      s.cfg.Name,
		Transport: TransportSimulated,
		Version:   s.cfg.Version,
	}
}

func (s *SimulatedProvider) Probe(ctx context.Context) (ProbeResult, error) {
	if err := ctx.Err(); err != nil {
		return ProbeResult{}, wrapContextError(s.cfg.ID, err)
	}

	caps := make([]Capability, len(s.cfg.Capabilities))
	copy(caps, s.cfg.Capabilities)

	return ProbeResult{
		Info:         s.Info(),
		Availability: s.cfg.Availability,
		Auth:         s.cfg.Auth,
		Financial:    s.cfg.Financial,
		Capabilities: caps,
		CheckedAt:    time.Now().UTC(),
	}, nil
}

func (s *SimulatedProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, wrapContextError(s.cfg.ID, err)
	}
	models := make([]ModelInfo, len(s.cfg.Models))
	copy(models, s.cfg.Models)
	return models, nil
}

func (s *SimulatedProvider) Execute(ctx context.Context, req ExecutionRequest, onEvent EventSink) (ExecutionResult, error) {
	start := time.Now()
	result := ExecutionResult{
		TaskID:  req.TaskID,
		Outcome: OutcomeUnknown,
	}

	if strings.TrimSpace(req.Prompt) == "" {
		return result, &ProviderError{
			Kind:       ErrKindInvalidRequest,
			ProviderID: s.cfg.ID,
			Message:    "execution request prompt cannot be empty",
		}
	}

	if err := ValidateArgs(s.cfg.ID, req.ExtraArgs); err != nil {
		return result, err
	}

	// Política fail-closed: exige condição financeira comprovada tanto na requisição
	// (quando informada) quanto no estado do provedor.
	effectiveFinancial := s.cfg.Financial
	if req.Financial.State != "" || req.Financial.Source != "" {
		effectiveFinancial = req.Financial
	}
	if err := CheckFinancialSafety(s.cfg.ID, TransportSimulated, effectiveFinancial, time.Now().UTC()); err != nil {
		return result, err
	}
	if s.cfg.Scenario == ScenarioFinancialUnknown {
		return result, CheckFinancialSafety(s.cfg.ID, TransportSimulated, FinancialStatus{State: FinancialUnknown}, time.Now().UTC())
	}

	if s.cfg.Auth.State == AuthUnknown || s.cfg.Scenario == ScenarioAuthUnknown {
		return result, &ProviderError{
			Kind:       ErrKindAuthUnknown,
			ProviderID: s.cfg.ID,
			Message:    "cannot execute while authentication state is unknown",
		}
	}
	if s.cfg.Auth.State == AuthUnauthenticated || s.cfg.Auth.State == AuthAmbiguous {
		return result, &ProviderError{
			Kind:       ErrKindAuthRequired,
			ProviderID: s.cfg.ID,
			Message:    fmt.Sprintf("authentication state %q does not allow execution", s.cfg.Auth.State),
		}
	}

	probe, err := s.Probe(ctx)
	if err != nil {
		return result, err
	}
	for _, capName := range req.RequiredCapabilities {
		state := probe.CapabilityState(capName)
		if state != ValidationValidated {
			return result, &ProviderError{
				Kind:       ErrKindCapabilityNotValidated,
				ProviderID: s.cfg.ID,
				Message:    fmt.Sprintf("required capability %q is %q (must be %q)", capName, state, ValidationValidated),
			}
		}
	}
	if s.cfg.Scenario == ScenarioCapabilityUnvalidated {
		return result, &ProviderError{
			Kind:       ErrKindCapabilityNotValidated,
			ProviderID: s.cfg.ID,
			Message:    "execution capability is announced but not experimentally validated",
		}
	}

	execCtx := ctx
	var cancel context.CancelFunc
	if req.Timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	seq := 0
	emit := func(typ EventType, msg string) {
		seq++
		ev := Event{
			Type:      typ,
			Timestamp: time.Now().UTC(),
			Sequence:  seq,
			Message:   msg,
		}
		result.Events = append(result.Events, ev)
		if onEvent != nil {
			onEvent(ev)
		}
	}

	emit(EventStarted, "simulated execution started")

	switch s.cfg.Scenario {
	case ScenarioQuotaExhausted:
		emit(EventFailed, "quota exhausted for selected model pool")
		result.Outcome = OutcomeFailed
		result.Duration = time.Since(start)
		return result, &ProviderError{
			Kind:       ErrKindQuotaExhausted,
			ProviderID: s.cfg.ID,
			Message:    "provider quota exhausted; pause and resume after window reset",
		}

	case ScenarioExecutionFailed:
		emit(EventFailed, "simulated provider reported execution error")
		result.Outcome = OutcomeFailed
		result.Duration = time.Since(start)
		return result, &ProviderError{
			Kind:       ErrKindExecutionFailed,
			ProviderID: s.cfg.ID,
			Message:    "simulated execution failure",
		}

	case ScenarioTimeout:
		delay := s.cfg.StepDelay
		if delay <= 0 {
			delay = 50 * time.Millisecond
		}
		if err := waitWithContext(execCtx, delay); err != nil {
			result.Duration = time.Since(start)
			if KindOf(err) == ErrKindCanceled {
				emit(EventCanceled, "execution canceled before timeout")
				result.Outcome = OutcomeCanceled
			} else {
				emit(EventFailed, "execution timed out")
				result.Outcome = OutcomeTimeout
			}
			return result, wrapContextError(s.cfg.ID, err)
		}
		emit(EventFailed, "simulated timeout reached")
		result.Outcome = OutcomeTimeout
		result.Duration = time.Since(start)
		return result, &ProviderError{
			Kind:       ErrKindTimeout,
			ProviderID: s.cfg.ID,
			Message:    "simulated execution timed out",
			Err:        context.DeadlineExceeded,
		}

	case ScenarioCanceled:
		// Aguarda cancelamento do contexto se ainda não cancelado, ou retorna cancelado de imediato.
		if execCtx.Err() == nil && s.cfg.StepDelay > 0 {
			_ = waitWithContext(execCtx, s.cfg.StepDelay)
		}
		emit(EventCanceled, "simulated execution canceled")
		result.Outcome = OutcomeCanceled
		result.Duration = time.Since(start)
		errCause := execCtx.Err()
		if errCause == nil {
			errCause = context.Canceled
		}
		return result, &ProviderError{
			Kind:       ErrKindCanceled,
			ProviderID: s.cfg.ID,
			Message:    "execution canceled",
			Err:        errCause,
		}

	case ScenarioInvalidResult:
		emit(EventWarning, "provider emitted malformed payload")
		result.Outcome = OutcomeInvalid
		result.Output = "{malformed-json"
		result.Note = "malformed result payload"
		result.Duration = time.Since(start)
		return result, &ProviderError{
			Kind:       ErrKindInvalidResult,
			ProviderID: s.cfg.ID,
			Message:    "provider returned invalid result payload",
		}

	case ScenarioIncompleteResult:
		emit(EventProgress, "partial output emitted before stream ended")
		result.Outcome = OutcomeIncomplete
		result.Output = "partial-output..."
		result.Note = "stream closed before completion marker"
		result.Duration = time.Since(start)
		return result, &ProviderError{
			Kind:       ErrKindInvalidResult,
			ProviderID: s.cfg.ID,
			Message:    "provider returned incomplete result",
		}

	case ScenarioProgressiveEvents, ScenarioSuccess:
		steps := s.cfg.ProgressSteps
		if s.cfg.Scenario == ScenarioSuccess {
			steps = steps[:1]
		}
		for _, step := range steps {
			if s.cfg.StepDelay > 0 {
				if err := waitWithContext(execCtx, s.cfg.StepDelay); err != nil {
					result.Duration = time.Since(start)
					if KindOf(err) == ErrKindTimeout {
						emit(EventFailed, "execution timed out during progress")
						result.Outcome = OutcomeTimeout
					} else {
						emit(EventCanceled, "execution canceled during progress")
						result.Outcome = OutcomeCanceled
					}
					return result, wrapContextError(s.cfg.ID, err)
				}
			} else if err := execCtx.Err(); err != nil {
				result.Duration = time.Since(start)
				if KindOf(err) == ErrKindTimeout {
					emit(EventFailed, "execution timed out")
					result.Outcome = OutcomeTimeout
				} else {
					emit(EventCanceled, "execution canceled")
					result.Outcome = OutcomeCanceled
				}
				return result, wrapContextError(s.cfg.ID, err)
			}
			emit(EventProgress, step)
		}

		out := s.cfg.Output
		if out == "" {
			out = fmt.Sprintf("simulated result for task %s", req.TaskID)
		}
		emit(EventCompleted, "simulated execution completed")
		result.Outcome = OutcomeSucceeded
		result.Output = out
		result.Duration = time.Since(start)
		return result, nil

	default:
		return result, &ProviderError{
			Kind:       ErrKindInvalidRequest,
			ProviderID: s.cfg.ID,
			Message:    fmt.Sprintf("unsupported simulation scenario %q", s.cfg.Scenario),
		}
	}
}

func waitWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func wrapContextError(providerID string, err error) error {
	if err == nil {
		return nil
	}
	if KindOf(err) == ErrKindTimeout {
		return &ProviderError{
			Kind:       ErrKindTimeout,
			ProviderID: providerID,
			Message:    "operation timed out",
			Err:        err,
		}
	}
	return &ProviderError{
		Kind:       ErrKindCanceled,
		ProviderID: providerID,
		Message:    "operation canceled",
		Err:        err,
	}
}
