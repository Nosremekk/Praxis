package selector

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"praxis/internal/provider"
	"praxis/internal/task"
)

// OperationalProfile configura a prioridade operacional da seleção determinística.
type OperationalProfile string

const (
	ProfileEconomy        OperationalProfile = "economy"
	ProfileBalanced       OperationalProfile = "balanced"
	ProfilePerformance    OperationalProfile = "performance"
	ProfileMaximumQuality OperationalProfile = "maximum_quality"
	ProfileOvernight      OperationalProfile = "overnight"
)

// ParseOperationalProfile valida e normaliza o perfil operacional.
func ParseOperationalProfile(raw string) (OperationalProfile, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "balanced":
		return ProfileBalanced, nil
	case "economy":
		return ProfileEconomy, nil
	case "performance":
		return ProfilePerformance, nil
	case "maximum_quality", "maximumquality", "max_quality":
		return ProfileMaximumQuality, nil
	case "overnight":
		return ProfileOvernight, nil
	default:
		return "", fmt.Errorf("invalid operational profile %q (expected economy|balanced|performance|maximum_quality|overnight)", raw)
	}
}

// SelectionPolicy define as barreiras financeiras, de cota e de evidência aplicadas pelo seletor.
type SelectionPolicy struct {
	Profile                 OperationalProfile           `json:"profile"`
	FinancialMode           provider.FinancialAccessMode `json:"financial_mode"`
	AllowPaidFallback       bool                         `json:"allow_paid_fallback"` // sempre bloqueado se true
	MaxQuotaAge             time.Duration                `json:"max_quota_age"`
	RequireFreshQuota       bool                         `json:"require_fresh_quota"`
	RequireObservedEvidence bool                         `json:"require_observed_evidence"`
	RequireIsolatedCompat   bool                         `json:"require_isolated_compat"`
	ExplicitEffort          string                       `json:"explicit_effort,omitempty"`
}

// DefaultSelectionPolicy retorna a política conservadora fail-closed padrão.
func DefaultSelectionPolicy() SelectionPolicy {
	return SelectionPolicy{
		Profile:                 ProfileBalanced,
		FinancialMode:           provider.FinancialModeUnknown, // fail-closed até confirmação explícita
		AllowPaidFallback:       false,
		MaxQuotaAge:             15 * time.Minute,
		RequireFreshQuota:       true,
		RequireObservedEvidence: true,
		RequireIsolatedCompat:   false,
	}
}

// SelectionInput reúne todas as entradas determinísticas necessárias para a seleção de modelo.
type SelectionInput struct {
	Now                 time.Time                                  `json:"now"`
	TaskID              string                                     `json:"task_id,omitempty"`
	ProjectID           string                                     `json:"project_id,omitempty"`
	ProviderFilter      string                                     `json:"provider_filter,omitempty"`
	Classification      TaskClassification                         `json:"classification"`
	ExplicitModel       string                                     `json:"explicit_model,omitempty"`
	ExplicitModelSource string                                     `json:"explicit_model_source,omitempty"` // "task"|"project"
	ContextHash         string                                     `json:"context_hash,omitempty"`
	ContextBytes        int                                        `json:"context_bytes,omitempty"`
	Catalog             []provider.CatalogModel                    `json:"catalog"`
	Quotas              []provider.QuotaBucketObservation          `json:"quotas"`
	QuotaSnapshotStatus string                                     `json:"quota_snapshot_status,omitempty"` // "ok"|"incompatible"|"error"|""
	Performance         map[string]provider.ModelEfficiencySummary `json:"performance,omitempty"`
	Policy              SelectionPolicy                            `json:"policy"`
	AuthLevel           task.AuthLevel                             `json:"auth_level"`
	MaxAuthLevel        task.AuthLevel                             `json:"max_auth_level"`
}

// ExcludedModel registra um modelo descartado e os motivos objetivos da exclusão.
type ExcludedModel struct {
	ProviderID string   `json:"provider_id"`
	ModelID    string   `json:"model_id"`
	Reasons    []string `json:"reasons"`
}

// EligibleModel representa um modelo elegível com sua evidência observada (sem pontuações inventadas).
type EligibleModel struct {
	ProviderID                string                   `json:"provider_id"`
	ModelID                   string                   `json:"model_id"`
	QuotaGroup                string                   `json:"quota_group,omitempty"`
	Confidence                provider.ConfidenceLevel `json:"confidence"`
	ConfirmedRuns             int                      `json:"confirmed_runs"`
	ApprovedTechnicalRuns     int                      `json:"approved_technical_runs"`
	ApprovalRate              float64                  `json:"approval_rate"`
	AvgTotalTokensPerApproved float64                  `json:"avg_total_tokens_per_approved,omitempty"`
	AvgAttemptsPerApproved    float64                  `json:"avg_attempts_per_approved,omitempty"`
	AvgDurationMS             float64                  `json:"avg_duration_ms,omitempty"`
	HumanInterventionCount    int                      `json:"human_intervention_count,omitempty"`
	Notes                     []string                 `json:"notes,omitempty"`
}

// SelectionDecision representa a saída reproduzível, explicável e auditável do motor de seleção.
type SelectionDecision struct {
	Category              TaskCategory             `json:"category"`
	Profile               OperationalProfile       `json:"profile"`
	NeedsAI               bool                     `json:"needs_ai"`
	ExplicitModel         string                   `json:"explicit_model,omitempty"`
	EligibleModels        []EligibleModel          `json:"eligible_models,omitempty"`
	ExcludedModels        []ExcludedModel          `json:"excluded_models,omitempty"`
	RecommendedProvider   string                   `json:"recommended_provider,omitempty"`
	RecommendedModel      string                   `json:"recommended_model,omitempty"`
	Alternatives          []string                 `json:"alternatives,omitempty"`
	Confidence            provider.ConfidenceLevel `json:"confidence"`
	Reason                string                   `json:"reason"`
	BlockingConditions    []string                 `json:"blocking_conditions,omitempty"`
	RequiresHumanApproval bool                     `json:"requires_human_approval"`
	DecisionHash          string                   `json:"decision_hash"`
}

// SelectModel executa a seleção determinística de modelos sem realizar inferências
// e sem inventar pontuações para modelos sem histórico confirmado.
func SelectModel(in SelectionInput) SelectionDecision {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	prof := in.Policy.Profile
	if prof == "" {
		prof = ProfileBalanced
	}
	maxQuotaAge := in.Policy.MaxQuotaAge
	if maxQuotaAge <= 0 {
		maxQuotaAge = 15 * time.Minute
	}

	dec := SelectionDecision{
		Category:      in.Classification.Category,
		Profile:       prof,
		NeedsAI:       in.Classification.NeedsAI,
		ExplicitModel: strings.TrimSpace(in.ExplicitModel),
		Confidence:    provider.ConfidenceNone,
	}

	// 1. Tarefas T0 / determinísticas nunca selecionam modelos de IA.
	if !in.Classification.NeedsAI || in.Classification.Category == CategoryT0 {
		dec.NeedsAI = false
		dec.Confidence = provider.ConfidenceHigh
		dec.Reason = "deterministic task (T0) executes conventional tools without AI model selection"
		dec.DecisionHash = computeDecisionHash(dec)
		return dec
	}

	// 2. Barreiras globais fail-closed (autorização e proteção financeira).
	if in.AuthLevel > in.MaxAuthLevel {
		dec.BlockingConditions = append(dec.BlockingConditions,
			fmt.Sprintf("authorization_exceeded: requested N%d > project max N%d", in.AuthLevel, in.MaxAuthLevel))
	}
	if in.Policy.AllowPaidFallback {
		dec.BlockingConditions = append(dec.BlockingConditions,
			"paid_fallback_forbidden: paid fallback is strictly prohibited by fail-closed financial policy")
	}
	if !in.Policy.FinancialMode.IsFailClosedAllowed() {
		dec.BlockingConditions = append(dec.BlockingConditions,
			fmt.Sprintf("financial_blocked: access mode %q is not verified existing_subscription", in.Policy.FinancialMode))
	}
	if in.QuotaSnapshotStatus == "incompatible" || in.QuotaSnapshotStatus == "error" {
		dec.BlockingConditions = append(dec.BlockingConditions,
			fmt.Sprintf("quota_format_%s: cannot trust quota-dependent decisions", in.QuotaSnapshotStatus))
	}

	// Agrupa observações de cota por (provider_id, quota_group).
	quotaByGroup := make(map[string][]provider.QuotaBucketObservation)
	for _, q := range in.Quotas {
		key := q.ProviderID + "|" + q.QuotaGroup
		quotaByGroup[key] = append(quotaByGroup[key], q)
	}

	// Ordena catálogo deterministicamente antes de avaliar.
	catalog := append([]provider.CatalogModel(nil), in.Catalog...)
	sort.Slice(catalog, func(i, j int) bool {
		if catalog[i].ProviderID != catalog[j].ProviderID {
			return catalog[i].ProviderID < catalog[j].ProviderID
		}
		return catalog[i].ModelID < catalog[j].ModelID
	})

	for _, m := range catalog {
		if in.ProviderFilter != "" && m.ProviderID != in.ProviderFilter {
			continue
		}
		var exclReasons []string
		var notes []string

		// Estado de disponibilidade.
		switch m.AvailabilityState {
		case provider.ModelStateRemoved:
			exclReasons = append(exclReasons, "model_removed")
		case provider.ModelStateUnavailable:
			exclReasons = append(exclReasons, "model_unavailable")
		case provider.ModelStateUnknown:
			exclReasons = append(exclReasons, "availability_unknown")
		case provider.ModelStateAnnounced:
			exclReasons = append(exclReasons, "announced_only_not_account_available")
		case provider.ModelStateAccountAvailable:
			notes = append(notes, "account_available_not_yet_operationally_confirmed")
		case provider.ModelStateUsable:
			// operacionalmente utilizável
		default:
			exclReasons = append(exclReasons, fmt.Sprintf("unrecognized_availability:%s", m.AvailabilityState))
		}

		// Conflito estático modelo vs --effort.
		if err := provider.ValidateModelEffortCompatibility(m.ModelID, in.Policy.ExplicitEffort); err != nil {
			exclReasons = append(exclReasons, "model_effort_conflict:"+err.Error())
		}

		// Compatibilidade com execução isolada.
		if in.Policy.RequireIsolatedCompat && m.IsolatedCompat == provider.IsolatedCompatIncompatible {
			exclReasons = append(exclReasons, "isolated_execution_incompatible")
		}

		// Verificação de cotas do grupo compartilhado.
		if m.QuotaGroup != "" {
			buckets := quotaByGroup[m.ProviderID+"|"+m.QuotaGroup]
			if len(buckets) == 0 && in.Policy.RequireFreshQuota && len(in.Quotas) > 0 {
				exclReasons = append(exclReasons, "quota_group_missing:"+m.QuotaGroup)
			} else if len(buckets) > 0 {
				anyExhausted := false
				anyIncompatible := false
				allStale := true
				anyResetUnknown := false
				for _, b := range buckets {
					if b.Validity == provider.QuotaValidityIncompatible {
						anyIncompatible = true
					}
					if b.IsExhausted() {
						anyExhausted = true
					}
					if !b.IsStale(now, maxQuotaAge) {
						allStale = false
					}
					if b.ResetAt == nil && !b.Disabled {
						anyResetUnknown = true
					}
				}
				if anyIncompatible {
					exclReasons = append(exclReasons, "quota_incompatible:"+m.QuotaGroup)
				}
				if anyExhausted {
					exclReasons = append(exclReasons, "quota_group_exhausted:"+m.QuotaGroup)
				}
				if allStale && in.Policy.RequireFreshQuota {
					exclReasons = append(exclReasons, "quota_stale:"+m.QuotaGroup)
				}
				if anyResetUnknown {
					notes = append(notes, "quota_reset_unknown")
				}
			}
		} else if in.Policy.RequireFreshQuota && len(in.Quotas) > 0 {
			notes = append(notes, "quota_group_unmapped")
		}

		if len(exclReasons) > 0 {
			dec.ExcludedModels = append(dec.ExcludedModels, ExcludedModel{
				ProviderID: m.ProviderID,
				ModelID:    m.ModelID,
				Reasons:    exclReasons,
			})
			continue
		}

		perf := lookupPerf(in.Performance, m.ProviderID, m.ModelID)
		conf := deriveConfidence(m, perf)
		if perf.ConfirmedRuns == 0 {
			notes = append(notes, "no_confirmed_execution_history")
		}
		if perf.UnconfirmedIdentityRunCount > 0 {
			notes = append(notes, fmt.Sprintf("unconfirmed_identity_runs:%d", perf.UnconfirmedIdentityRunCount))
		}

		dec.EligibleModels = append(dec.EligibleModels, EligibleModel{
			ProviderID:                m.ProviderID,
			ModelID:                   m.ModelID,
			QuotaGroup:                m.QuotaGroup,
			Confidence:                conf,
			ConfirmedRuns:             perf.ConfirmedRuns,
			ApprovedTechnicalRuns:     perf.ApprovedTechnicalRuns,
			ApprovalRate:              perf.ApprovalRate,
			AvgTotalTokensPerApproved: perf.AvgTotalTokensPerApproved,
			AvgAttemptsPerApproved:    perf.AvgAttemptsPerApproved,
			AvgDurationMS:             perf.AvgDurationMS,
			HumanInterventionCount:    perf.HumanInterventionCount,
			Notes:                     notes,
		})
	}

	// Se existem condições bloqueantes globais, interrompe fail-closed sem recomendar execução.
	if len(dec.BlockingConditions) > 0 {
		dec.RequiresHumanApproval = true
		dec.Reason = "blocked fail-closed: " + strings.Join(dec.BlockingConditions, "; ")
		dec.DecisionHash = computeDecisionHash(dec)
		return dec
	}

	// Ordenação determinística dos modelos elegíveis segundo o perfil operacional
	// (usando exclusivamente evidência observada; modelos sem histórico ficam sempre atrás).
	sortEligibleByProfile(dec.EligibleModels, prof, in.Classification.Category)

	// 3. Caso exista modelo explícito na tarefa/projeto: respeita se elegível; bloqueia se não elegível.
	if dec.ExplicitModel != "" {
		var matched *EligibleModel
		for i := range dec.EligibleModels {
			if dec.EligibleModels[i].ModelID == dec.ExplicitModel {
				matched = &dec.EligibleModels[i]
				break
			}
		}
		if matched == nil {
			dec.BlockingConditions = append(dec.BlockingConditions,
				fmt.Sprintf("explicit_model_unavailable: %q is not eligible (no silent substitution allowed)", dec.ExplicitModel))
			for _, e := range dec.EligibleModels {
				dec.Alternatives = append(dec.Alternatives, e.ModelID)
			}
			dec.RequiresHumanApproval = true
			dec.Reason = fmt.Sprintf("explicit model %q is unavailable or excluded; silent fallback is forbidden", dec.ExplicitModel)
			dec.DecisionHash = computeDecisionHash(dec)
			return dec
		}
		dec.RecommendedProvider = matched.ProviderID
		dec.RecommendedModel = matched.ModelID
		dec.Confidence = matched.Confidence
		for _, e := range dec.EligibleModels {
			if e.ModelID != matched.ModelID {
				dec.Alternatives = append(dec.Alternatives, e.ModelID)
			}
		}
		if matched.ConfirmedRuns == 0 || in.Classification.Uncertain || in.Classification.Category == CategoryT4 {
			dec.RequiresHumanApproval = true
		}
		dec.Reason = fmt.Sprintf("explicit model %q respected (eligible under profile %s; confirmed_runs=%d)",
			matched.ModelID, prof, matched.ConfirmedRuns)
		dec.DecisionHash = computeDecisionHash(dec)
		return dec
	}

	// 4. Sem modelo explícito: recomenda somente se houver modelo elegível e evidência suficiente.
	if len(dec.EligibleModels) == 0 {
		dec.BlockingConditions = append(dec.BlockingConditions, "no_eligible_models: all catalog models were excluded or catalog is empty")
		dec.RequiresHumanApproval = true
		dec.Reason = "no eligible models available after applying availability, quota, and compatibility constraints"
		dec.DecisionHash = computeDecisionHash(dec)
		return dec
	}

	top := dec.EligibleModels[0]
	for _, e := range dec.EligibleModels[1:] {
		dec.Alternatives = append(dec.Alternatives, e.ModelID)
	}

	// Modelos novos/sem evidência confirmada não recebem confiança operacional automática.
	if top.ConfirmedRuns == 0 {
		dec.RequiresHumanApproval = true
		if in.Policy.RequireObservedEvidence {
			dec.BlockingConditions = append(dec.BlockingConditions,
				"insufficient_model_evidence: no eligible model has confirmed observed execution history")
			dec.Alternatives = append([]string{top.ModelID}, dec.Alternatives...)
			dec.Confidence = provider.ConfidenceNone
			dec.Reason = "insufficient observed evidence to recommend a model automatically; human selection required"
			dec.DecisionHash = computeDecisionHash(dec)
			return dec
		}
		dec.RecommendedProvider = top.ProviderID
		dec.RecommendedModel = top.ModelID
		dec.Confidence = provider.ConfidenceNone
		dec.Reason = fmt.Sprintf("tentative candidate %q without observed execution history (human approval required)", top.ModelID)
		dec.DecisionHash = computeDecisionHash(dec)
		return dec
	}

	dec.RecommendedProvider = top.ProviderID
	dec.RecommendedModel = top.ModelID
	dec.Confidence = top.Confidence
	if in.Classification.Uncertain || in.Classification.Category == CategoryT4 || top.Confidence == provider.ConfidenceLow {
		dec.RequiresHumanApproval = true
	}
	dec.Reason = fmt.Sprintf("selected %q for %s under profile %s based on %d confirmed runs (approval_rate=%.2f, avg_attempts=%.2f)",
		top.ModelID, in.Classification.Category, prof, top.ConfirmedRuns, top.ApprovalRate, top.AvgAttemptsPerApproved)
	dec.DecisionHash = computeDecisionHash(dec)
	return dec
}

func lookupPerf(perfMap map[string]provider.ModelEfficiencySummary, providerID, modelID string) provider.ModelEfficiencySummary {
	if perfMap == nil {
		return provider.ModelEfficiencySummary{ProviderID: providerID, ModelID: modelID}
	}
	if v, ok := perfMap[providerID+"/"+modelID]; ok {
		return v
	}
	if v, ok := perfMap[modelID]; ok {
		return v
	}
	return provider.ModelEfficiencySummary{ProviderID: providerID, ModelID: modelID}
}

func deriveConfidence(m provider.CatalogModel, perf provider.ModelEfficiencySummary) provider.ConfidenceLevel {
	if perf.ConfirmedRuns == 0 {
		return provider.ConfidenceNone
	}
	if perf.ConfirmedRuns >= 5 && perf.ApprovalRate >= 0.8 {
		return provider.ConfidenceHigh
	}
	if perf.ConfirmedRuns >= 2 && perf.ApprovalRate >= 0.5 {
		return provider.ConfidenceMedium
	}
	if m.Confidence != "" && m.Confidence != provider.ConfidenceNone {
		return provider.ConfidenceLow
	}
	return provider.ConfidenceLow
}

func sortEligibleByProfile(models []EligibleModel, prof OperationalProfile, cat TaskCategory) {
	sort.SliceStable(models, func(i, j int) bool {
		a, b := models[i], models[j]
		// Modelos com histórico observado confirmado têm precedência sobre modelos sem histórico.
		if (a.ConfirmedRuns > 0) != (b.ConfirmedRuns > 0) {
			return a.ConfirmedRuns > 0
		}
		if a.ConfirmedRuns == 0 && b.ConfirmedRuns == 0 {
			if a.ProviderID != b.ProviderID {
				return a.ProviderID < b.ProviderID
			}
			return a.ModelID < b.ModelID
		}

		switch prof {
		case ProfileMaximumQuality:
			if a.ApprovalRate != b.ApprovalRate {
				return a.ApprovalRate > b.ApprovalRate
			}
			if a.HumanInterventionCount != b.HumanInterventionCount {
				return a.HumanInterventionCount < b.HumanInterventionCount
			}
			if a.ApprovedTechnicalRuns != b.ApprovedTechnicalRuns {
				return a.ApprovedTechnicalRuns > b.ApprovedTechnicalRuns
			}

		case ProfileOvernight:
			// Overnight favorece qualidade validada e baixo retrabalho/consumo por contribuição aprovada,
			// aceitando maior duração quando vantajoso.
			if a.ApprovalRate != b.ApprovalRate {
				return a.ApprovalRate > b.ApprovalRate
			}
			if a.AvgAttemptsPerApproved != b.AvgAttemptsPerApproved && a.AvgAttemptsPerApproved > 0 && b.AvgAttemptsPerApproved > 0 {
				return a.AvgAttemptsPerApproved < b.AvgAttemptsPerApproved
			}
			if a.AvgTotalTokensPerApproved != b.AvgTotalTokensPerApproved && a.AvgTotalTokensPerApproved > 0 && b.AvgTotalTokensPerApproved > 0 {
				return a.AvgTotalTokensPerApproved < b.AvgTotalTokensPerApproved
			}

		case ProfileEconomy:
			// Economy considera custo operacional de retrabalho: exige taxa de aprovação competitiva
			// e compara tokens por contribuição aprovada (não apenas por chamada isolada).
			if a.AvgTotalTokensPerApproved != b.AvgTotalTokensPerApproved && a.AvgTotalTokensPerApproved > 0 && b.AvgTotalTokensPerApproved > 0 {
				// Se diferença de aprovação for grande (>= 0.2), prioriza quem evita retrabalho.
				if a.ApprovalRate-b.ApprovalRate >= 0.2 {
					return true
				}
				if b.ApprovalRate-a.ApprovalRate >= 0.2 {
					return false
				}
				return a.AvgTotalTokensPerApproved < b.AvgTotalTokensPerApproved
			}
			if a.ApprovalRate != b.ApprovalRate {
				return a.ApprovalRate > b.ApprovalRate
			}

		case ProfilePerformance:
			// Performance prioriza menor duração entre modelos com aprovação técnica observada.
			if (a.ApprovedTechnicalRuns > 0) != (b.ApprovedTechnicalRuns > 0) {
				return a.ApprovedTechnicalRuns > 0
			}
			if a.AvgDurationMS != b.AvgDurationMS && a.AvgDurationMS > 0 && b.AvgDurationMS > 0 {
				return a.AvgDurationMS < b.AvgDurationMS
			}
			if a.ApprovalRate != b.ApprovalRate {
				return a.ApprovalRate > b.ApprovalRate
			}

		default: // ProfileBalanced
			// Para T3/T4, prioriza taxa de aprovação técnica antes de eficiência de tokens.
			if cat == CategoryT3 || cat == CategoryT4 {
				if a.ApprovalRate != b.ApprovalRate {
					return a.ApprovalRate > b.ApprovalRate
				}
			}
			if a.ApprovalRate != b.ApprovalRate {
				return a.ApprovalRate > b.ApprovalRate
			}
			if a.AvgAttemptsPerApproved != b.AvgAttemptsPerApproved && a.AvgAttemptsPerApproved > 0 && b.AvgAttemptsPerApproved > 0 {
				return a.AvgAttemptsPerApproved < b.AvgAttemptsPerApproved
			}
			if a.AvgTotalTokensPerApproved != b.AvgTotalTokensPerApproved && a.AvgTotalTokensPerApproved > 0 && b.AvgTotalTokensPerApproved > 0 {
				return a.AvgTotalTokensPerApproved < b.AvgTotalTokensPerApproved
			}
		}

		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		return a.ModelID < b.ModelID
	})
}

func computeDecisionHash(dec SelectionDecision) string {
	dec.DecisionHash = ""
	raw, _ := json.Marshal(dec)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
