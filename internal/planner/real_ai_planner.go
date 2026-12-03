package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"praxis/internal/provider"
	"praxis/internal/tools"
)

// ProviderAIPlanner conecta a interface AIPlanner agnóstica de fornecedor a qualquer
// implementação de provider.Provider (real ou simulada), sempre em modo somente leitura,
// com contexto limitado, orçamento de chamadas e validação determinística fail-closed da saída.
type ProviderAIPlanner struct {
	Provider     provider.Provider
	Model        string
	Financial    provider.FinancialStatus
	WorkspaceDir string
	Timeout      time.Duration
	ToolRegistry *tools.Registry
}

func (p *ProviderAIPlanner) PlannerID() string {
	if p.Provider == nil {
		return "provider-ai-planner"
	}
	return "provider:" + p.Provider.Info().ID
}

// ProposePlan solicita uma proposta estruturada em JSON ao provedor (sem modificar código,
// sem conceder permissões e sem auto-aprovar) e valida deterministicamente o plano resultante.
func (p *ProviderAIPlanner) ProposePlan(ctx context.Context, req AIPlanRequest) (Plan, error) {
	if p.Provider == nil {
		return Plan{}, fmt.Errorf("%w: provider is nil", ErrInvalidPlan)
	}
	if req.Limits.MaxPlannedAICalls == 0 {
		return Plan{}, fmt.Errorf("%w: max_planned_ai_calls=0 forbids AI-assisted planning", ErrPlanLimits)
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	var b strings.Builder
	b.WriteString("[TRUSTED_PLANNER_INSTRUCTIONS]\n")
	b.WriteString("Produce ONLY a valid JSON object matching schema " + PlanOutputSchemaVersion + ".\n")
	b.WriteString("Do NOT execute arbitrary shell commands, do NOT modify files, do NOT approve the plan, and do NOT exceed project scope or authorization ceiling.\n")
	fmt.Fprintf(&b, "Project: %s | MaxAuth: N%d | AllowedScopes: %v | AvailableTools: %v\n",
		req.Project.ID, req.Project.MaxAuthLevel, req.Project.AllowedScopes, req.AvailableTools)
	b.WriteString("[/TRUSTED_PLANNER_INSTRUCTIONS]\n\n[UNTRUSTED_OBJECTIVE]\n")
	b.WriteString(sanitizePromptData(req.Objective) + "\n")
	if req.ContextBundle != nil {
		fmt.Fprintf(&b, "ContextBundleHash=%s Baseline=%s SelectedFiles=%d\n",
			req.ContextBundle.BundleHash, req.ContextBundle.BaselineCommit, len(req.ContextBundle.SelectedFiles))
	}
	b.WriteString("[/UNTRUSTED_OBJECTIVE]\n")

	execRes, err := p.Provider.Execute(ctx, provider.ExecutionRequest{
		TaskID:       "ai-plan-" + req.Project.ID,
		Prompt:       b.String(),
		Model:        p.Model,
		WorkspaceDir: p.WorkspaceDir,
		Timeout:      timeout,
		Financial:    p.Financial,
	}, nil)
	if err != nil {
		return Plan{}, fmt.Errorf("ai planner provider execution failed: %w", err)
	}

	var proposed Plan
	if err := json.Unmarshal([]byte(strings.TrimSpace(execRes.Output)), &proposed); err != nil {
		return Plan{}, fmt.Errorf("%w: ai planner output is not valid structured plan JSON: %v", ErrInvalidPlan, err)
	}
	proposed.Provenance = p.PlannerID()
	if proposed.BaselineCommit == "" {
		proposed.BaselineCommit = req.BaselineCommit
	}
	return ValidateAndSanitizeProposedPlan(proposed, req.Project, p.ToolRegistry)
}
