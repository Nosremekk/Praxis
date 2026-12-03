package planner

import (
	"context"
	"fmt"
	"strings"
	"time"

	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/scheduler"
	"praxis/internal/selector"
	"praxis/internal/task"
	"praxis/internal/tools"
)

// TemplateSpec descreve um template determinístico reutilizável de planejamento.
type TemplateSpec struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	IncludesAI  bool   `json:"includes_ai"`
}

// BuiltinTemplates lista os 9 templates determinísticos suportados na Fase 2.3.
func BuiltinTemplates() []TemplateSpec {
	return []TemplateSpec{
		{ID: "project_inventory", Name: "Inventário e Diagnóstico", Description: "Inspeção somente leitura do repositório Git e símbolos (100% determinístico T0).", IncludesAI: false},
		{ID: "technical_documentation", Name: "Documentação Técnica", Description: "Inventário determinístico + verificação de referências + atualização documental supervisionada.", IncludesAI: true},
		{ID: "bug_investigation", Name: "Investigação de Bugs", Description: "Inventário + histórico Git + investigação localizada assistida.", IncludesAI: true},
		{ID: "localized_fix", Name: "Correção Localizada", Description: "Inventário + busca de símbolos + correção localizada com validação independente.", IncludesAI: true},
		{ID: "performance_investigation", Name: "Investigação de Desempenho", Description: "Baseline/inventário determinístico + análise estrutural + melhoria justificada por medições + verificação de regressão.", IncludesAI: true},
		{ID: "supervised_refactor", Name: "Refatoração Supervisionada", Description: "Inventário + análise estrutural + refatoração supervisionada sob escopo estrito.", IncludesAI: true},
		{ID: "code_review", Name: "Revisão de Código", Description: "Resumo de diff Git + símbolos + revisão técnica somente leitura.", IncludesAI: true},
		{ID: "security_audit", Name: "Auditoria de Segurança", Description: "Inventário + busca determinística + auditoria crítica T4 com revisão humana obrigatória.", IncludesAI: true},
		{ID: "test_execution", Name: "Execução de Testes", Description: "Inventário + medição determinística de testes (100% determinístico T0).", IncludesAI: false},
	}
}

// DeterministicPlanRequest configura a geração reproduzível de um plano a partir de um objetivo.
type DeterministicPlanRequest struct {
	PlanID              string
	Project             project.Project
	Objective           string
	BaselineCommit      string
	TemplateID          string // opcional: se vazio, detecta template quando inequívoco; se ambíguo, retorna needs_planning
	TargetScope         []string
	Strategy            selector.OperationalProfile
	Limits              PlanLimits
	ContextBundle       *tools.ContextBundle
	Catalog             []provider.CatalogModel
	Quotas              []provider.QuotaBucketObservation
	QuotaSnapshotStatus string
	Performance         map[string]provider.ModelEfficiencySummary
	FinancialMode       provider.FinancialAccessMode
	RequireEvidence     bool
	ExplicitModel       string
	ExplicitTimeout     time.Duration // opcional: override explícito do proprietário para subtarefas de IA do plano
	Now                 time.Time
}

// PlanDeterministic transforma um objetivo reconhecível em um plano DAG verificável,
// combinando ferramentas determinísticas, roteamento via selector e geração automática de prompts.
// Objetivos ambíguos retornam explicitamente PlanNeedsPlanning (nunca adivinha por regex frágil).
func PlanDeterministic(_ context.Context, req DeterministicPlanRequest) (Plan, error) {
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	strategy := req.Strategy
	if strategy == "" {
		strategy = selector.ProfileBalanced
	}
	limits := req.Limits
	if limits.MaxSubtasks <= 0 {
		limits = DefaultPlanLimits()
	}
	planID := strings.TrimSpace(req.PlanID)
	if planID == "" {
		planID = fmt.Sprintf("plan-%s-%d", req.Project.ID, now.UnixNano())
	}

	scopes := req.TargetScope
	if len(scopes) == 0 {
		scopes = append([]string(nil), req.Project.AllowedScopes...)
	}
	valProfile := req.Project.ValidationProfile
	if valProfile == "" {
		valProfile = "go"
	}

	tplID := strings.TrimSpace(req.TemplateID)
	if tplID == "" {
		tplID = detectUnambiguousTemplate(req.Objective)
	}

	basePlan := Plan{
		SchemaVersion:     PlanSchemaVersion,
		ID:                planID,
		ProjectID:         req.Project.ID,
		OriginalObjective: strings.TrimSpace(req.Objective),
		BaselineCommit:    strings.TrimSpace(req.BaselineCommit),
		TemplateID:        tplID,
		PolicySummary:     fmt.Sprintf("max_auth=N%d; promotion=%s; fail_closed=true", req.Project.MaxAuthLevel, req.Project.PromotionPolicy),
		Scopes:            scopes,
		Limits:            limits,
		Strategy:          strategy,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	if tplID == "" {
		basePlan.State = PlanNeedsPlanning
		basePlan.StateReason = "objective is ambiguous or does not match an unambiguous deterministic template; explicit template or supervised AI planning required"
		basePlan.Provenance = "deterministic_planner:ambiguous"
		basePlan.PlanHash = ComputePlanHash(basePlan)
		return basePlan, nil
	}

	subtasks, risks, criteria, err := buildTemplateSubtasks(tplID, req.Project, req.Objective, scopes, valProfile, basePlan.BaselineCommit)
	if err != nil {
		return Plan{}, err
	}

	// Aplica economia de inferências (deduplicação segura).
	subtasks, _ = DeduplicateSubtasks(subtasks)

	// Roteamento determinístico (Fase 2.2) + geração automática de prompts para cada subtarefa.
	reg := tools.NewDefaultRegistry()
	var toolIDs []string
	for _, ts := range reg.List() {
		toolIDs = append(toolIDs, ts.ID)
	}

	selPol := selector.DefaultSelectionPolicy()
	selPol.Profile = strategy
	selPol.FinancialMode = req.FinancialMode
	if selPol.FinancialMode == "" {
		selPol.FinancialMode = provider.FinancialModeUnknown
	}
	selPol.RequireObservedEvidence = req.RequireEvidence
	selPol.RequireFreshQuota = len(req.Quotas) > 0

	for i := range subtasks {
		st := &subtasks[i]
		if st.MaxAttempts <= 0 {
			st.MaxAttempts = 1
		}

		// T0 nunca seleciona IA nem gera prompt de implementação; utiliza timeout da ferramenta.
		if !st.NeedsAI {
			st.Category = selector.CategoryT0
			toolDef := scheduler.DefaultToolTimeout
			if req.Project.DefaultTimeout > 0 && req.Project.DefaultTimeout <= scheduler.MaxToolTimeout {
				toolDef = req.Project.DefaultTimeout
			}
			rt, tErr := scheduler.ResolveTaskTimeout(scheduler.TimeoutResolutionInput{
				Category:     selector.CategoryT0,
				ToolDefault:  toolDef,
				TaskOverride: st.Timeout,
			})
			if tErr != nil {
				return Plan{}, fmt.Errorf("subtask %q timeout policy: %w", st.ID, tErr)
			}
			st.Timeout = rt.Effective
			st.TimeoutSource = rt.Source

			dec := selector.SelectModel(selector.SelectionInput{
				Now:            now,
				TaskID:         st.ID,
				ProjectID:      req.Project.ID,
				Classification: selector.TaskClassification{Category: selector.CategoryT0, NeedsAI: false},
				Policy:         selPol,
			})
			st.RoutingDecision = &dec
			continue
		}

		// Classifica complexidade e roteia via selector.
		cls := selector.ClassifyTask(selector.TaskClassificationInput{
			TaskKind:          task.KindAgent,
			Title:             st.Title,
			Objective:         st.Objective,
			Scope:             st.Scope,
			ProtectedScopes:   req.Project.ProtectedScopes,
			ValidationProfile: st.ValidationProfile,
			UserOverride:      st.Category,
		})
		st.Category = cls.Category

		// Resolve timeout determinístico por categoria (T1-T4) com precedência explícita:
		// task_override > plan_override > project_override (>60s explícito) > category_default.
		// Valores legados de project.DefaultTimeout (30s/60s de projetos anteriores) não truncam
		// silenciosamente os padrões T1-T4.
		var projOverride time.Duration
		if req.Project.DefaultTimeout > 60*time.Second {
			projOverride = req.Project.DefaultTimeout
		}
		rt, tErr := scheduler.ResolveTaskTimeout(scheduler.TimeoutResolutionInput{
			Category:        st.Category,
			ProjectOverride: projOverride,
			PlanOverride:    req.ExplicitTimeout,
			TaskOverride:    st.Timeout,
		})
		if tErr != nil {
			return Plan{}, fmt.Errorf("subtask %q timeout policy: %w", st.ID, tErr)
		}
		st.Timeout = rt.Effective
		st.TimeoutSource = rt.Source

		explicitModel := strings.TrimSpace(req.ExplicitModel)
		if explicitModel == "" {
			explicitModel = strings.TrimSpace(req.Project.DefaultModel)
		}
		dec := selector.SelectModel(selector.SelectionInput{
			Now:                 now,
			TaskID:              st.ID,
			ProjectID:           req.Project.ID,
			ProviderFilter:      req.Project.DefaultProvider,
			Classification:      cls,
			ExplicitModel:       explicitModel,
			Catalog:             req.Catalog,
			Quotas:              req.Quotas,
			QuotaSnapshotStatus: req.QuotaSnapshotStatus,
			Performance:         req.Performance,
			Policy:              selPol,
			AuthLevel:           st.AuthLevel,
			MaxAuthLevel:        req.Project.MaxAuthLevel,
		})
		st.RoutingDecision = &dec
		if dec.RecommendedModel != "" {
			st.RequestedModel = dec.RecommendedModel
		} else if explicitModel != "" {
			st.RequestedModel = explicitModel
		}

		// Geração automática e determinística do prompt.
		built := BuildImplementationPrompt(PromptBuildRequest{
			OriginalObjective: req.Objective,
			Subtask:           *st,
			ContextBundle:     req.ContextBundle,
			AvailableTools:    toolIDs,
			Constraints: []string{
				fmt.Sprintf("Do not modify files outside authorized scope: %v", st.Scope),
				"Do not weaken or skip tests; independent validation will verify all changes.",
				"Do not run git commit, git push, or external network commands.",
			},
			MaxPromptBytes: limits.MaxContextBytes,
		})
		st.PromptVersion = built.Version
		st.PromptHash = built.PromptHash
		st.PromptBytes = built.ExactBytes
		st.GeneratedPrompt = built.Content
	}

	basePlan.Subtasks = subtasks
	basePlan.Risks = risks
	basePlan.AcceptanceCriteria = criteria
	basePlan.Provenance = "deterministic_template:" + tplID
	basePlan.State = PlanDraft

	if err := ValidatePlan(basePlan, req.Project, reg); err != nil {
		return basePlan, err
	}
	basePlan.State = PlanValidated
	basePlan.PlanHash = ComputePlanHash(basePlan)
	return basePlan, nil
}

// detectUnambiguousTemplate seleciona um template apenas diante de intenção clara e específica.
// Objetivos curtos, genéricos ou ambíguos retornam "" para forçar needs_planning / revisão humana.
func detectUnambiguousTemplate(objective string) string {
	lower := strings.ToLower(strings.TrimSpace(objective))
	if len(lower) < 12 {
		return ""
	}
	switch {
	case (strings.Contains(lower, "desempenho") || strings.Contains(lower, "performance") || strings.Contains(lower, "benchmark") || strings.Contains(lower, "otimiz")):
		return "performance_investigation"
	case strings.Contains(lower, "auditoria de segurança") || strings.Contains(lower, "security audit") || strings.Contains(lower, "vulnerabilid"):
		return "security_audit"
	case strings.Contains(lower, "inventário") || strings.Contains(lower, "inventory") || strings.Contains(lower, "diagnóstico do projeto"):
		return "project_inventory"
	case strings.Contains(lower, "documentação") || strings.Contains(lower, "documentation") || strings.Contains(lower, "readme"):
		return "technical_documentation"
	case strings.Contains(lower, "revisão de código") || strings.Contains(lower, "code review"):
		return "code_review"
	case strings.Contains(lower, "refator") || strings.Contains(lower, "refactor"):
		return "supervised_refactor"
	case strings.Contains(lower, "executar testes") || strings.Contains(lower, "run tests") || strings.Contains(lower, "suíte de testes"):
		return "test_execution"
	case strings.Contains(lower, "investigar bug") || strings.Contains(lower, "bug investigation") || strings.Contains(lower, "investigar falha"):
		return "bug_investigation"
	case strings.Contains(lower, "corrigir") || strings.Contains(lower, "correção localizada") || strings.Contains(lower, "fix bug"):
		return "localized_fix"
	default:
		return ""
	}
}

func buildTemplateSubtasks(tplID string, proj project.Project, objective string, scopes []string, valProfile, baselineCommit string) ([]Subtask, []string, []string, error) {
	diffBase := strings.TrimSpace(baselineCommit)
	if diffBase == "" {
		diffBase = "HEAD"
	}
	symbolTool := "go.symbols"
	symbolInput := map[string]any{}
	if valProfile == "python" {
		symbolTool = "python.symbols"
	} else if valProfile == "documentation" {
		if len(scopes) > 0 && strings.HasSuffix(strings.ToLower(scopes[0]), ".md") {
			symbolTool = "doc.references"
			symbolInput = map[string]any{"path": scopes[0]}
		} else {
			symbolTool = "git.history"
			symbolInput = map[string]any{"limit": 10}
		}
	}
	writeAuth := task.AuthLevelDevLocal
	if writeAuth > proj.MaxAuthLevel {
		writeAuth = proj.MaxAuthLevel
	}

	switch tplID {
	case "project_inventory":
		return []Subtask{
			{
				ID: "st-1-inventory", Title: "Inventário determinístico do repositório",
				Objective: "Mapear arquivos rastreados, categorias, tamanhos e baseline Git sem executar código-alvo.",
				ToolID:    "git.repo.inventory", ToolInput: map[string]any{"include_files": true, "include_hashes": true},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve,
				Priority: task.PriorityHigh, AcceptanceCriteria: []string{"Inventário JSON gerado com contagem de arquivos e baseline SHA"},
			},
			{
				ID: "st-2-symbols", Title: "Extração determinística de símbolos e dependências",
				Objective: "Extrair estrutura estática e dependências sem executar código do projeto.",
				ToolID:    symbolTool, ToolInput: symbolInput,
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve,
				Dependencies: []string{"st-1-inventory"}, Priority: task.PriorityNormal,
				AcceptanceCriteria: []string{"Mapa estático de símbolos/dependências extraído"},
			},
		}, []string{"Somente leitura (risco mínimo)"}, []string{"Inventário e estrutura estática persistidos sem inferência"}, nil

	case "technical_documentation":
		docScope := scopes
		if len(docScope) == 0 {
			docScope = []string{"docs/"}
		}
		return []Subtask{
			{
				ID: "st-1-inventory", Title: "Inventário determinístico da baseline",
				Objective: "Capturar lista verificável de arquivos rastreados na baseline Git.",
				ToolID:    "git.repo.inventory", ToolInput: map[string]any{"include_files": true},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve,
				Priority: task.PriorityHigh, AcceptanceCriteria: []string{"Lista de arquivos rastreados capturada"},
			},
			{
				ID: "st-2-doc-write", Title: "Produção/atualização de documentação técnica",
				Objective: fmt.Sprintf("Atender ao objetivo documental: %s", objective),
				NeedsAI:   true, ModifiesCode: true, Category: selector.CategoryT1, AuthLevel: writeAuth,
				Scope: docScope, Dependencies: []string{"st-1-inventory"}, ValidationProfile: "documentation",
				Priority: task.PriorityNormal, AcceptanceCriteria: []string{"Markdown válido no escopo autorizado", "Todas as referências verificadas contra a baseline Git"},
			},
		}, []string{"Alteração restrita a arquivos Markdown sob validação documental independente"}, []string{"Documentação validada com zero referências quebradas"}, nil

	case "bug_investigation":
		return []Subtask{
			{
				ID: "st-1-inventory", Title: "Inventário do repositório",
				Objective: "Mapear arquivos e baseline Git.",
				ToolID:    "git.repo.inventory", ToolInput: map[string]any{"include_files": true},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve, Priority: task.PriorityHigh,
			},
			{
				ID: "st-2-history", Title: "Histórico recente de commits",
				Objective: "Inspecionar commits recentes para correlacionar regressões.",
				ToolID:    "git.history", ToolInput: map[string]any{"limit": 15},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve,
				Dependencies: []string{"st-1-inventory"}, Priority: task.PriorityHigh,
			},
			{
				ID: "st-3-diagnose", Title: "Diagnóstico assistido da causa raiz",
				Objective: fmt.Sprintf("Investigar causa raiz sem alterar código fora do escopo: %s", objective),
				NeedsAI:   true, ModifiesCode: false, Category: selector.CategoryT2, AuthLevel: task.AuthLevelPlan,
				Scope: scopes, Dependencies: []string{"st-1-inventory", "st-2-history"}, ValidationProfile: valProfile,
				Priority: task.PriorityNormal, AcceptanceCriteria: []string{"Hipótese sustentada por arquivos e linhas verificáveis"},
			},
		}, []string{"Diagnóstico somente leitura antes de qualquer modificação"}, []string{"Relatório de causa raiz verificável"}, nil

	case "localized_fix":
		return []Subtask{
			{
				ID: "st-1-inventory", Title: "Inventário da baseline",
				Objective: "Mapear escopo e baseline Git.",
				ToolID:    "git.repo.inventory", ToolInput: map[string]any{"include_files": true},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve, Priority: task.PriorityHigh,
			},
			{
				ID: "st-2-fix", Title: "Implementação da correção localizada",
				Objective: fmt.Sprintf("Aplicar correção localizada com teste de regressão: %s", objective),
				NeedsAI:   true, ModifiesCode: true, Category: selector.CategoryT2, AuthLevel: writeAuth,
				Scope: scopes, Dependencies: []string{"st-1-inventory"}, ValidationProfile: valProfile,
				Priority: task.PriorityHigh, AcceptanceCriteria: []string{"Correção no escopo autorizado", "Validação independente aprovada sem regressões"},
			},
		}, []string{"Modificação de código sob worktree descartável e validação independente"}, []string{"Candidato tecnicamente aprovado aguardando promoção humana"}, nil

	case "performance_investigation":
		return []Subtask{
			{
				ID: "st-1-inventory", Title: "Inventário e baseline determinística",
				Objective: "Capturar inventário Git e baseline exata antes de qualquer medição ou alteração.",
				ToolID:    "git.repo.inventory", ToolInput: map[string]any{"include_files": true},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve,
				Priority: task.PriorityHigh, AcceptanceCriteria: []string{"Baseline Git e inventário registrados"},
			},
			{
				ID: "st-2-symbols", Title: "Mapeamento estático de símbolos e pontos críticos",
				Objective: "Identificar pacotes, funções e dependências relevantes deterministicamente.",
				ToolID:    symbolTool, ToolInput: symbolInput,
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve,
				Dependencies: []string{"st-1-inventory"}, Priority: task.PriorityHigh,
				AcceptanceCriteria: []string{"Símbolos e dependências extraídos sem execução arbitrária"},
			},
			{
				ID: "st-3-optimize", Title: "Implementação de melhoria justificada por medições",
				Objective: fmt.Sprintf("Implementar otimização localizada justificada por medições e validar ausência de regressões: %s", objective),
				NeedsAI:   true, ModifiesCode: true, Category: selector.CategoryT3, AuthLevel: writeAuth,
				Scope: scopes, Dependencies: []string{"st-1-inventory", "st-2-symbols"}, ValidationProfile: valProfile,
				Priority: task.PriorityHigh, AcceptanceCriteria: []string{"Alteração estritamente dentro do escopo autorizado", "Validação independente sem regressões"},
			},
			{
				ID: "st-4-diff-check", Title: "Verificação determinística pós-execução",
				Objective: "Inspecionar resumo de diff da baseline para confirmar integridade do repositório principal.",
				ToolID:    "git.diff.summary", ToolInput: map[string]any{"base": diffBase},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve,
				Dependencies: []string{"st-3-optimize"}, Priority: task.PriorityNormal,
				AcceptanceCriteria: []string{"Resumo determinístico de diff auditado"},
			},
		}, []string{"Otimizações exigem comprovação por medição e preservação integral de testes"}, []string{"Plano completo de investigação, implementação validada e checagem de regressão"}, nil

	case "supervised_refactor":
		return []Subtask{
			{
				ID: "st-1-inventory", Title: "Inventário da baseline",
				Objective: "Capturar baseline e arquivos rastreados.",
				ToolID:    "git.repo.inventory", ToolInput: map[string]any{"include_files": true},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve, Priority: task.PriorityHigh,
			},
			{
				ID: "st-2-symbols", Title: "Extração de símbolos",
				Objective: "Mapear símbolos antes da refatoração.",
				ToolID:    symbolTool, ToolInput: symbolInput,
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve,
				Dependencies: []string{"st-1-inventory"}, Priority: task.PriorityHigh,
			},
			{
				ID: "st-3-refactor", Title: "Refatoração supervisionada",
				Objective: fmt.Sprintf("Executar refatoração preservando contratos públicos e testes: %s", objective),
				NeedsAI:   true, ModifiesCode: true, Category: selector.CategoryT3, AuthLevel: writeAuth,
				Scope: scopes, Dependencies: []string{"st-1-inventory", "st-2-symbols"}, ValidationProfile: valProfile,
				Priority: task.PriorityNormal, AcceptanceCriteria: []string{"Contratos preservados", "Testes existentes aprovados sem alterações indevidas"},
			},
		}, []string{"Refatoração estrutural requer revisão humana obrigatória"}, []string{"Candidato aprovado tecnicamente"}, nil

	case "code_review":
		return []Subtask{
			{
				ID: "st-1-diff", Title: "Resumo determinístico do diff",
				Objective: "Coletar diff resumido do repositório.",
				ToolID:    "git.diff.summary", ToolInput: map[string]any{"base": diffBase},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve, Priority: task.PriorityHigh,
			},
			{
				ID: "st-2-review", Title: "Revisão técnica somente leitura",
				Objective: fmt.Sprintf("Revisar qualidade, riscos e aderência a padrões sem modificar código: %s", objective),
				NeedsAI:   true, ModifiesCode: false, Category: selector.CategoryT2, AuthLevel: task.AuthLevelPlan,
				Scope: scopes, Dependencies: []string{"st-1-diff"}, ValidationProfile: valProfile,
				Priority: task.PriorityNormal, AcceptanceCriteria: []string{"Lista priorizada de achados verificáveis"},
			},
		}, []string{"Revisão somente leitura"}, []string{"Relatório de revisão produzido"}, nil

	case "security_audit":
		return []Subtask{
			{
				ID: "st-1-inventory", Title: "Inventário de superfície de ataque",
				Objective: "Mapear todos os arquivos rastreados do projeto.",
				ToolID:    "git.repo.inventory", ToolInput: map[string]any{"include_files": true},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve, Priority: task.PriorityHigh,
			},
			{
				ID: "st-2-audit", Title: "Auditoria de segurança (T4)",
				Objective: fmt.Sprintf("Auditar fronteiras de confiança, credenciais e permissões sem modificar código: %s", objective),
				NeedsAI:   true, ModifiesCode: false, Category: selector.CategoryT4, AuthLevel: task.AuthLevelPlan,
				Scope: scopes, Dependencies: []string{"st-1-inventory"}, ValidationProfile: valProfile,
				Priority: task.PriorityCritical, AcceptanceCriteria: []string{"Revisão humana obrigatória de todos os achados críticos"},
			},
		}, []string{"Tarefa crítica T4: exige supervisão humana obrigatória"}, []string{"Relatório de auditoria de segurança"}, nil

	case "test_execution":
		return []Subtask{
			{
				ID: "st-1-inventory", Title: "Inventário da baseline",
				Objective: "Verificar estado da baseline Git antes da execução de testes.",
				ToolID:    "git.repo.inventory", ToolInput: map[string]any{"include_files": false},
				NeedsAI: false, Category: selector.CategoryT0, AuthLevel: task.AuthLevelObserve, Priority: task.PriorityHigh,
			},
		}, []string{"Execução 100% determinística sem IA"}, []string{"Baseline verificada"}, nil

	default:
		return nil, nil, nil, fmt.Errorf("%w: unknown template_id %q", ErrInvalidPlan, tplID)
	}
}
