package planner

import (
	"fmt"
	"strings"
	"time"

	"praxis/internal/provider"
)

// ModelEvidenceMaturity diferencia rigorosamente o nível de maturidade empírica de um modelo.
type ModelEvidenceMaturity string

const (
	MaturityAnnounced            ModelEvidenceMaturity = "announced"
	MaturityAccountAvailable     ModelEvidenceMaturity = "account_available"
	MaturityRequestedSuccess     ModelEvidenceMaturity = "requested_config_succeeded"
	MaturityIdentityConfirmed    ModelEvidenceMaturity = "effective_identity_confirmed"
	MaturityComparativeConfirmed ModelEvidenceMaturity = "comparative_performance_confirmed"
)

// BootstrapEvalPolicy define os requisitos obrigatórios para avaliação supervisionada de um modelo novo.
type BootstrapEvalPolicy struct {
	AuthorizedBy       string   `json:"authorized_by"`
	MaxAICalls         int      `json:"max_ai_calls"`
	MaxBudgetBytes     int      `json:"max_budget_bytes"`
	AcceptanceCriteria []string `json:"acceptance_criteria"`
	RequireIsolatedRun bool     `json:"require_isolated_run"`
	AllowPaidFallback  bool     `json:"allow_paid_fallback"` // sempre proibido se true
}

// Validate verifica se a política de bootstrap cumpre todas as travas de segurança.
func (p BootstrapEvalPolicy) Validate() error {
	if strings.TrimSpace(p.AuthorizedBy) == "" {
		return fmt.Errorf("bootstrap evaluation requires explicit human authorization (authorized_by)")
	}
	if p.AllowPaidFallback {
		return fmt.Errorf("bootstrap evaluation cannot enable paid fallback")
	}
	if p.MaxAICalls <= 0 || p.MaxAICalls > 3 {
		return fmt.Errorf("bootstrap evaluation max_ai_calls must be in [1..3], got %d", p.MaxAICalls)
	}
	if p.MaxBudgetBytes <= 0 {
		return fmt.Errorf("bootstrap evaluation requires explicit positive max_budget_bytes")
	}
	if len(p.AcceptanceCriteria) == 0 {
		return fmt.Errorf("bootstrap evaluation requires explicit acceptance_criteria")
	}
	return nil
}

// ModelBootstrapStats separa rigorosamente estatísticas da configuração solicitada
// das estatísticas com identidade efetiva confirmada do modelo.
type ModelBootstrapStats struct {
	ProviderID                 string                `json:"provider_id"`
	ModelID                    string                `json:"model_id"`
	Maturity                   ModelEvidenceMaturity `json:"maturity"`
	RequestedConfigRuns        int                   `json:"requested_config_runs"`
	RequestedConfigSuccesses   int                   `json:"requested_config_successes"`
	ConfirmedIdentityRuns      int                   `json:"confirmed_identity_runs"`
	ConfirmedIdentitySuccesses int                   `json:"confirmed_identity_successes"`
	EvaluatedAt                time.Time             `json:"evaluated_at"`
	Notes                      []string              `json:"notes,omitempty"`
}

// BootstrapObservation representa o resultado observado (ou simulado em teste) de uma avaliação supervisionada.
type BootstrapObservation struct {
	RequestedModel   string
	ObservedModel    string // "unknown" se o fornecedor não reportou identidade efetiva
	TechnicalVerdict string // "approved_technical" | "rejected"
	IsolatedRun      bool
	ObservedAt       time.Time
}

// EvaluateModelBootstrap atualiza o estágio de maturidade de um modelo novo sem jamais
// confundir disponibilidade anunciada com confiança operacional ou atribuir desempenho
// confirmado quando observed_model for desconhecido.
func EvaluateModelBootstrap(policy BootstrapEvalPolicy, model provider.CatalogModel, obs []BootstrapObservation) (ModelBootstrapStats, error) {
	if err := policy.Validate(); err != nil {
		return ModelBootstrapStats{}, err
	}
	if len(obs) > policy.MaxAICalls {
		return ModelBootstrapStats{}, fmt.Errorf("observations (%d) exceed authorized max_ai_calls (%d)", len(obs), policy.MaxAICalls)
	}

	stats := ModelBootstrapStats{
		ProviderID: model.ProviderID,
		ModelID:    model.ModelID,
		Maturity:   MaturityAnnounced,
	}
	if model.AvailabilityState == provider.ModelStateAccountAvailable || model.AvailabilityState == provider.ModelStateUsable {
		stats.Maturity = MaturityAccountAvailable
	}

	for _, o := range obs {
		if policy.RequireIsolatedRun && !o.IsolatedRun {
			return ModelBootstrapStats{}, fmt.Errorf("bootstrap observation violated require_isolated_run policy")
		}
		if o.ObservedAt.After(stats.EvaluatedAt) {
			stats.EvaluatedAt = o.ObservedAt
		}
		if o.RequestedModel == model.ModelID {
			stats.RequestedConfigRuns++
			if o.TechnicalVerdict == "approved_technical" {
				stats.RequestedConfigSuccesses++
			}
		}
		obsID := strings.TrimSpace(o.ObservedModel)
		if obsID != "" && !strings.EqualFold(obsID, "unknown") && obsID == model.ModelID {
			stats.ConfirmedIdentityRuns++
			if o.TechnicalVerdict == "approved_technical" {
				stats.ConfirmedIdentitySuccesses++
			}
		} else {
			stats.Notes = append(stats.Notes, fmt.Sprintf("run with requested=%q had unconfirmed observed_model=%q (kept separate from confirmed identity stats)", o.RequestedModel, o.ObservedModel))
		}
	}

	switch {
	case stats.ConfirmedIdentitySuccesses >= 3:
		stats.Maturity = MaturityComparativeConfirmed
	case stats.ConfirmedIdentitySuccesses >= 1:
		stats.Maturity = MaturityIdentityConfirmed
	case stats.RequestedConfigSuccesses >= 1:
		stats.Maturity = MaturityRequestedSuccess
	}
	return stats, nil
}
