package provider

import (
	"context"
	"errors"
	"testing"
	"time"
)

func baseRequest() ExecutionRequest {
	return ExecutionRequest{
		TaskID:       "task-1",
		Prompt:       "implement deterministic test case",
		Model:        "sim-fast",
		WorkspaceDir: ".",
	}
}

func TestSimulatedProviderSuccessAndProgressiveEvents(t *testing.T) {
	t.Parallel()

	p := NewSimulatedProvider(SimulatedConfig{
		Scenario:      ScenarioProgressiveEvents,
		Output:        "done-ok",
		ProgressSteps: []string{"step-1", "step-2", "step-3"},
	})

	if p.Info().Transport != TransportSimulated {
		t.Fatalf("expected simulated transport, got %q", p.Info().Transport)
	}

	probe, err := p.Probe(context.Background())
	if err != nil {
		t.Fatalf("unexpected probe error: %v", err)
	}
	if probe.Availability != AvailabilityAvailable {
		t.Fatalf("expected available, got %q", probe.Availability)
	}
	if probe.CapabilityState("session.execute") != ValidationValidated {
		t.Fatalf("expected validated capability, got %q", probe.CapabilityState("session.execute"))
	}

	models, err := p.ListModels(context.Background())
	if err != nil || len(models) < 2 {
		t.Fatalf("expected at least 2 simulated models, got len=%d err=%v", len(models), err)
	}

	var observed []Event
	res, err := p.Execute(context.Background(), baseRequest(), func(ev Event) {
		observed = append(observed, ev)
	})
	if err != nil {
		t.Fatalf("unexpected execute error: %v", err)
	}
	if res.Outcome != OutcomeSucceeded || res.Output != "done-ok" {
		t.Fatalf("unexpected result: %+v", res)
	}
	// started + 3 progress + completed = 5 eventos
	if len(observed) != 5 || len(res.Events) != 5 {
		t.Fatalf("expected 5 progressive events, got observed=%d result=%d", len(observed), len(res.Events))
	}
	if observed[0].Type != EventStarted || observed[4].Type != EventCompleted {
		t.Fatalf("unexpected event boundaries: first=%q last=%q", observed[0].Type, observed[4].Type)
	}
	for i, ev := range observed {
		if ev.Sequence != i+1 {
			t.Fatalf("expected sequence %d, got %d", i+1, ev.Sequence)
		}
	}
}

func TestSimulatedProviderScenarios(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		cfg         SimulatedConfig
		reqMutate   func(*ExecutionRequest)
		wantKind    ErrorKind
		wantOutcome Outcome
	}{
		{
			name:        "execution failure",
			cfg:         SimulatedConfig{Scenario: ScenarioExecutionFailed},
			wantKind:    ErrKindExecutionFailed,
			wantOutcome: OutcomeFailed,
		},
		{
			name:        "quota exhausted",
			cfg:         SimulatedConfig{Scenario: ScenarioQuotaExhausted},
			wantKind:    ErrKindQuotaExhausted,
			wantOutcome: OutcomeFailed,
		},
		{
			name:        "auth unknown blocks execution",
			cfg:         SimulatedConfig{Scenario: ScenarioAuthUnknown},
			wantKind:    ErrKindAuthUnknown,
			wantOutcome: OutcomeUnknown,
		},
		{
			name:        "financial unknown blocks execution fail-closed",
			cfg:         SimulatedConfig{Scenario: ScenarioFinancialUnknown},
			wantKind:    ErrKindFinancialBlocked,
			wantOutcome: OutcomeUnknown,
		},
		{
			name: "request financial unverified overrides and blocks",
			cfg:  SimulatedConfig{Scenario: ScenarioSuccess},
			reqMutate: func(r *ExecutionRequest) {
				r.Financial = FinancialStatus{State: FinancialUnverified}
			},
			wantKind:    ErrKindFinancialBlocked,
			wantOutcome: OutcomeUnknown,
		},
		{
			name: "request arbitrary task input financial claim is rejected",
			cfg:  SimulatedConfig{Scenario: ScenarioSuccess},
			reqMutate: func(r *ExecutionRequest) {
				now := time.Now().UTC()
				r.Financial = FinancialStatus{
					State:      FinancialSafeVerified,
					Source:     EvidenceSourceTaskInput,
					Scope:      "task-1",
					Evidence:   "arbitrary task string",
					VerifiedAt: now,
					ExpiresAt:  now.Add(time.Hour),
				}
			},
			wantKind:    ErrKindFinancialBlocked,
			wantOutcome: OutcomeUnknown,
		},
		{
			name:        "announced unvalidated capability blocked by scenario",
			cfg:         SimulatedConfig{Scenario: ScenarioCapabilityUnvalidated},
			wantKind:    ErrKindCapabilityNotValidated,
			wantOutcome: OutcomeUnknown,
		},
		{
			name: "announced unvalidated capability blocked by RequiredCapabilities",
			cfg: SimulatedConfig{
				Scenario: ScenarioSuccess,
				Capabilities: []Capability{
					{Name: "acp.resume", State: ValidationAnnounced},
				},
			},
			reqMutate: func(r *ExecutionRequest) {
				r.RequiredCapabilities = []string{"acp.resume"}
			},
			wantKind:    ErrKindCapabilityNotValidated,
			wantOutcome: OutcomeUnknown,
		},
		{
			name:        "invalid result",
			cfg:         SimulatedConfig{Scenario: ScenarioInvalidResult},
			wantKind:    ErrKindInvalidResult,
			wantOutcome: OutcomeInvalid,
		},
		{
			name:        "incomplete result",
			cfg:         SimulatedConfig{Scenario: ScenarioIncompleteResult},
			wantKind:    ErrKindInvalidResult,
			wantOutcome: OutcomeIncomplete,
		},
		{
			name: "forbidden argument rejected before execution",
			cfg:  SimulatedConfig{Scenario: ScenarioSuccess},
			reqMutate: func(r *ExecutionRequest) {
				r.ExtraArgs = []string{"--dangerously-skip-permissions"}
			},
			wantKind:    ErrKindForbiddenArg,
			wantOutcome: OutcomeUnknown,
		},
		{
			name: "empty prompt rejected",
			cfg:  SimulatedConfig{Scenario: ScenarioSuccess},
			reqMutate: func(r *ExecutionRequest) {
				r.Prompt = "   "
			},
			wantKind:    ErrKindInvalidRequest,
			wantOutcome: OutcomeUnknown,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := NewSimulatedProvider(tc.cfg)
			req := baseRequest()
			if tc.reqMutate != nil {
				tc.reqMutate(&req)
			}

			res, err := p.Execute(context.Background(), req, nil)
			if err == nil {
				t.Fatalf("expected error of kind %q, got nil", tc.wantKind)
			}
			if KindOf(err) != tc.wantKind {
				t.Fatalf("expected kind %q, got %q (%v)", tc.wantKind, KindOf(err), err)
			}
			if res.Outcome != tc.wantOutcome {
				t.Fatalf("expected outcome %q, got %q", tc.wantOutcome, res.Outcome)
			}
		})
	}
}

func TestSimulatedProviderTimeoutAndCancellation(t *testing.T) {
	t.Parallel()

	t.Run("timeout via request timeout", func(t *testing.T) {
		t.Parallel()
		p := NewSimulatedProvider(SimulatedConfig{
			Scenario:  ScenarioTimeout,
			StepDelay: 200 * time.Millisecond,
		})
		req := baseRequest()
		req.Timeout = 15 * time.Millisecond

		res, err := p.Execute(context.Background(), req, nil)
		if KindOf(err) != ErrKindTimeout {
			t.Fatalf("expected timeout error, got kind=%q err=%v", KindOf(err), err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected wrapped context.DeadlineExceeded, got %v", err)
		}
		if res.Outcome != OutcomeTimeout {
			t.Fatalf("expected OutcomeTimeout, got %q", res.Outcome)
		}
	})

	t.Run("active cancellation during progressive steps", func(t *testing.T) {
		t.Parallel()
		p := NewSimulatedProvider(SimulatedConfig{
			Scenario:      ScenarioProgressiveEvents,
			StepDelay:     25 * time.Millisecond,
			ProgressSteps: []string{"s1", "s2", "s3", "s4"},
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		res, err := p.Execute(ctx, baseRequest(), func(ev Event) {
			if ev.Type == EventProgress && ev.Message == "s1" {
				cancel()
			}
		})
		if KindOf(err) != ErrKindCanceled {
			t.Fatalf("expected canceled error, got kind=%q err=%v", KindOf(err), err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected wrapped context.Canceled, got %v", err)
		}
		if res.Outcome != OutcomeCanceled {
			t.Fatalf("expected OutcomeCanceled, got %q", res.Outcome)
		}
	})

	t.Run("scenario canceled explicit", func(t *testing.T) {
		t.Parallel()
		p := NewSimulatedProvider(SimulatedConfig{Scenario: ScenarioCanceled})
		res, err := p.Execute(context.Background(), baseRequest(), nil)
		if KindOf(err) != ErrKindCanceled {
			t.Fatalf("expected canceled error, got %q (%v)", KindOf(err), err)
		}
		if res.Outcome != OutcomeCanceled {
			t.Fatalf("expected OutcomeCanceled, got %q", res.Outcome)
		}
	})

	t.Run("probe and list models respect canceled context", func(t *testing.T) {
		t.Parallel()
		p := NewSimulatedProvider(SimulatedConfig{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if _, err := p.Probe(ctx); KindOf(err) != ErrKindCanceled {
			t.Fatalf("expected Probe canceled error, got %q (%v)", KindOf(err), err)
		}
		if _, err := p.ListModels(ctx); KindOf(err) != ErrKindCanceled {
			t.Fatalf("expected ListModels canceled error, got %q (%v)", KindOf(err), err)
		}
	})
}
