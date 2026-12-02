package planner

import (
	"context"
	"fmt"
	"strings"
	"time"

	"praxis/internal/project"
	"praxis/internal/selector"
	"praxis/internal/tools"
)

// PlanOutputSchemaVersion identifica o schema estruturado obrigatório para propostas de IA.
const PlanOutputSchemaVersion = "praxis.ai_plan_output.v1"

// AIPlanRequest encapsula exclusivamente entradas seguras e delimitadas para um planejador assistido.
type AIPlanRequest struct {
	Objective        string                      `json:"objective"`
	Project          project.Project             `json:"project"`
	BaselineCommit   string                      `json:"baseline_commit,omitempty"`
	InventorySummary map[string]any              `json:"inventory_summary,omitempty"`
	ContextBundle    *tools.ContextBundle        `json:"context_bundle,omitempty"`
	AvailableTools   []string                    `json:"available_tools"`
	Constraints      []string                    `json:"constraints"`
	Limits           PlanLimits                  `json:"limits"`
	OutputSchema     string                      `json:"output_schema"`
	Strategy         selector.OperationalProfile `json:"strategy"`
}

// AIPlanner define o contrato agnóstico de fornecedor para planejamento assistido.
// Toda saída é tratada como proposta não confiável até passar por ValidateAndSanitizeProposedPlan.
type AIPlanner interface {
	PlannerID() string
	ProposePlan(ctx context.Context, req AIPlanRequest) (Plan, error)
}

// ValidateAndSanitizeProposedPlan aplica validação determinística fail-closed sobre qualquer
// plano proposto por IA, garantindo que o planejador nunca amplie escopo, permissões,
// políticas, ferramentas, projeto-alvo ou auto-aprove alterações.
func ValidateAndSanitizeProposedPlan(proposed Plan, proj project.Project, reg *tools.Registry) (Plan, error) {
	// Um planejador de IA nunca pode entregar um plano já aprovado ou em execução.
	if proposed.State == PlanApproved || proposed.State == PlanEnqueued || proposed.State == PlanRunning || proposed.State == PlanCompleted {
		return Plan{}, fmt.Errorf("%w: AI planner cannot self-approve or enqueue plans (got state=%s)", ErrPlanPolicyDenied, proposed.State)
	}
	if strings.TrimSpace(proposed.ApprovedBy) != "" || proposed.ApprovedAt != nil {
		return Plan{}, fmt.Errorf("%w: AI planner cannot populate approval metadata", ErrPlanPolicyDenied)
	}
	if proposed.SchemaVersion == "" {
		proposed.SchemaVersion = PlanSchemaVersion
	}
	proposed.State = PlanDraft

	if err := ValidatePlan(proposed, proj, reg); err != nil {
		return Plan{}, err
	}
	proposed.State = PlanNeedsHumanReview
	proposed.StateReason = "AI-proposed plan passed deterministic validation and awaits explicit human approval"
	proposed.PlanHash = ComputePlanHash(proposed)
	return proposed, nil
}

// SimulatedAIPlanner implementa AIPlanner de forma 100% determinística para testes (zero inferência real).
type SimulatedAIPlanner struct {
	ID           string
	ProposedPlan Plan
	Err          error
}

func (s *SimulatedAIPlanner) PlannerID() string {
	if strings.TrimSpace(s.ID) == "" {
		return "simulated-ai-planner"
	}
	return s.ID
}

func (s *SimulatedAIPlanner) ProposePlan(_ context.Context, req AIPlanRequest) (Plan, error) {
	if s.Err != nil {
		return Plan{}, s.Err
	}
	p := s.ProposedPlan
	if p.SchemaVersion == "" {
		p.SchemaVersion = PlanSchemaVersion
	}
	if p.ID == "" {
		p.ID = fmt.Sprintf("aiplan-%s-%d", req.Project.ID, time.Now().UTC().UnixNano())
	}
	if p.Provenance == "" {
		p.Provenance = "ai_planner:" + s.PlannerID()
	}
	return p, nil
}
