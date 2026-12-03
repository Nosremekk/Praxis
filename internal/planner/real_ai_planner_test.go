package planner

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"praxis/internal/provider"
	"praxis/internal/selector"
	"praxis/internal/task"
	"praxis/internal/tools"
)

type stubPlanProvider struct {
	id  string
	out string
}

func (s *stubPlanProvider) Info() provider.Info {
	return provider.Info{ID: s.id, Name: s.id, Transport: provider.TransportSimulated, Version: "sim"}
}
func (s *stubPlanProvider) Probe(_ context.Context) (provider.ProbeResult, error) {
	return provider.ProbeResult{Info: s.Info(), Availability: provider.AvailabilityAvailable}, nil
}
func (s *stubPlanProvider) ListModels(_ context.Context) ([]provider.ModelInfo, error) {
	return nil, nil
}
func (s *stubPlanProvider) Execute(_ context.Context, req provider.ExecutionRequest, _ provider.EventSink) (provider.ExecutionResult, error) {
	return provider.ExecutionResult{TaskID: req.TaskID, Outcome: provider.OutcomeSucceeded, Output: s.out}, nil
}

func TestProviderAIPlanner_WithSimulatedProvider(t *testing.T) {
	proj := testProject()
	validProposal := Plan{
		ID:                "ai-prop-1",
		ProjectID:         proj.ID,
		OriginalObjective: "Add safe helper",
		Limits:            DefaultPlanLimits(),
		Subtasks: []Subtask{
			{ID: "s1", Title: "Inv", Objective: "Inv", ToolID: "git.repo.inventory", Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve},
			{ID: "s2", Title: "Impl", Objective: "Implement helper", NeedsAI: true, ModifiesCode: true, Category: selector.CategoryT2, AuthLevel: task.AuthLevelDevLocal, Scope: []string{"internal/"}, Dependencies: []string{"s1"}},
		},
	}
	rawValid, _ := json.Marshal(validProposal)

	p := &ProviderAIPlanner{
		Provider:     &stubPlanProvider{id: "sim-ai-planner", out: string(rawValid)},
		Model:        "sim-model",
		WorkspaceDir: t.TempDir(),
		ToolRegistry: tools.NewDefaultRegistry(),
	}
	out, err := p.ProposePlan(context.Background(), AIPlanRequest{
		Objective:      "Add safe helper",
		Project:        proj,
		Limits:         DefaultPlanLimits(),
		AvailableTools: []string{"git.repo.inventory"},
		OutputSchema:   PlanOutputSchemaVersion,
	})
	if err != nil {
		t.Fatalf("ProviderAIPlanner valid failed: %v", err)
	}
	if out.State != PlanNeedsHumanReview || out.PlanHash == "" {
		t.Fatalf("expected PlanNeedsHumanReview with hash, got %+v", out)
	}

	// Proposta maliciosa tentando tocar escopo protegido deve ser rejeitada fail-closed!
	badProposal := validProposal
	badProposal.Subtasks[1].Scope = []string{"secrets/key.pem"}
	rawBad, _ := json.Marshal(badProposal)
	pBad := &ProviderAIPlanner{Provider: &stubPlanProvider{id: "sim-ai-bad", out: string(rawBad)}, WorkspaceDir: t.TempDir(), ToolRegistry: tools.NewDefaultRegistry()}
	if _, err := pBad.ProposePlan(context.Background(), AIPlanRequest{Objective: "Bad", Project: proj, Limits: DefaultPlanLimits()}); !errors.Is(err, ErrPlanPolicyDenied) {
		t.Fatalf("expected ErrPlanPolicyDenied for malicious AI proposal, got: %v", err)
	}
}
