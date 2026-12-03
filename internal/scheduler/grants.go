// Package scheduler implementa concessões operacionais persistentes (grants),
// reserva atômica de orçamento, agendamento com janelas que atravessam a meia-noite,
// controle de pausa/retomada por cotas, guarda de integridade do binário do provedor
// e geração de relatórios matinais consolidados.
package scheduler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/selector"
	"praxis/internal/task"
)

var (
	ErrGrantInvalid      = errors.New("operational grant invalid")
	ErrGrantExpired      = errors.New("operational grant expired")
	ErrGrantRevoked      = errors.New("operational grant revoked")
	ErrGrantPolicyDenied = errors.New("operation denied by operational grant")
	ErrBudgetExhausted   = errors.New("operational grant budget exhausted")
)

// PromotionPolicy define explicitamente como candidatos aprovados tecnicamente são tratados.
type PromotionPolicy string

const (
	PromotionHumanApprovalRequired PromotionPolicy = "human_approval_required"
	PromotionExplicitAutoLocal     PromotionPolicy = "explicitly_authorized_auto_integration"
)

// ParsePromotionPolicy valida a política de promoção explícita.
func ParsePromotionPolicy(raw string) (PromotionPolicy, error) {
	switch strings.TrimSpace(raw) {
	case "", string(PromotionHumanApprovalRequired):
		return PromotionHumanApprovalRequired, nil
	case string(PromotionExplicitAutoLocal):
		return PromotionExplicitAutoLocal, nil
	default:
		return "", fmt.Errorf("invalid promotion_policy %q", raw)
	}
}

// OperationalGrant representa uma concessão explícita, limitada, auditável e revogável.
// Nunca pode ampliar o teto do projeto, nem conceder permissões ilimitadas por padrão.
type OperationalGrant struct {
	ID                         string                       `json:"id"`
	ProjectID                  string                       `json:"project_id"`
	AuthorizedBy               string                       `json:"authorized_by"`
	MaxAuthLevel               task.AuthLevel               `json:"max_auth_level"`
	AllowedScopes              []string                     `json:"allowed_scopes,omitempty"`
	ProtectedScopes            []string                     `json:"protected_scopes,omitempty"`
	AuthorizedProviders        []string                     `json:"authorized_providers"`
	AuthorizedModels           []string                     `json:"authorized_models,omitempty"`
	SelectionPolicy            selector.OperationalProfile  `json:"selection_policy"`
	AllowedTaskKinds           []task.Kind                  `json:"allowed_task_kinds"`
	WindowStart                string                       `json:"window_start,omitempty"` // "HH:MM"
	WindowEnd                  string                       `json:"window_end,omitempty"`   // "HH:MM"
	Timezone                   string                       `json:"timezone,omitempty"`     // IANA, ex.: America/Sao_Paulo
	ExpiresAt                  time.Time                    `json:"expires_at"`
	MaxRealAICalls             int                          `json:"max_real_ai_calls"`
	MaxTasks                   int                          `json:"max_tasks"`
	MaxDuration                time.Duration                `json:"max_duration"`
	MaxContextBytes            int                          `json:"max_context_bytes"`
	FinancialMode              provider.FinancialAccessMode `json:"financial_mode"`
	PaidFallbackAllowed        bool                         `json:"paid_fallback_allowed"` // sempre false!
	ContractualCompatibilityOK bool                         `json:"contractual_compatibility_ok"`
	PromotionPolicy            PromotionPolicy              `json:"promotion_policy"`
	AcceptedRisks              []string                     `json:"accepted_risks,omitempty"`
	GrantHash                  string                       `json:"grant_hash"`
	Revoked                    bool                         `json:"revoked"`
	RevokedAt                  *time.Time                   `json:"revoked_at,omitempty"`
	RevokeReason               string                       `json:"revoke_reason,omitempty"`
	CreatedAt                  time.Time                    `json:"created_at"`
	UpdatedAt                  time.Time                    `json:"updated_at"`
}

// ComputeGrantHash gera o SHA-256 canônico vinculando todos os parâmetros substantivos da concessão.
func ComputeGrantHash(g OperationalGrant) string {
	canon := g
	canon.GrantHash = ""
	canon.Revoked = false
	canon.RevokedAt = nil
	canon.RevokeReason = ""
	canon.UpdatedAt = time.Time{}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ValidateGrant verifica todas as invariantes de segurança da concessão contra o projeto-alvo.
func ValidateGrant(g OperationalGrant, proj project.Project, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if strings.TrimSpace(g.ID) == "" || strings.TrimSpace(g.ProjectID) == "" || strings.TrimSpace(g.AuthorizedBy) == "" {
		return fmt.Errorf("%w: id, project_id, and authorized_by are required", ErrGrantInvalid)
	}
	if g.ProjectID != proj.ID {
		return fmt.Errorf("%w: grant project %q does not match project %q", ErrGrantPolicyDenied, g.ProjectID, proj.ID)
	}
	if g.Revoked {
		return fmt.Errorf("%w: %s (%s)", ErrGrantRevoked, g.ID, g.RevokeReason)
	}
	if g.ExpiresAt.IsZero() {
		return fmt.Errorf("%w: expires_at is required (unlimited grants are forbidden)", ErrGrantInvalid)
	}
	if !now.Before(g.ExpiresAt) {
		return fmt.Errorf("%w: expired at %s", ErrGrantExpired, g.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if g.MaxAuthLevel < task.AuthLevelObserve || g.MaxAuthLevel > task.AuthLevelDeploy {
		return fmt.Errorf("%w: max_auth_level N%d out of range", ErrGrantInvalid, g.MaxAuthLevel)
	}
	if g.MaxAuthLevel > proj.MaxAuthLevel {
		return fmt.Errorf("%w: grant max_auth_level N%d exceeds project ceiling N%d", ErrGrantPolicyDenied, g.MaxAuthLevel, proj.MaxAuthLevel)
	}
	if g.MaxAuthLevel >= task.AuthLevelDeploy {
		return fmt.Errorf("%w: automated deploy (N5) is forbidden in Phase 2.4", ErrGrantPolicyDenied)
	}
	if g.PaidFallbackAllowed {
		return fmt.Errorf("%w: paid_fallback_allowed must be false", ErrGrantPolicyDenied)
	}
	if g.MaxRealAICalls < 0 || g.MaxTasks <= 0 || g.MaxDuration <= 0 || g.MaxContextBytes <= 0 {
		return fmt.Errorf("%w: explicit finite limits (max_real_ai_calls>=0, max_tasks>0, max_duration>0, max_context_bytes>0) are required", ErrGrantInvalid)
	}
	if _, err := ParsePromotionPolicy(string(g.PromotionPolicy)); err != nil {
		return fmt.Errorf("%w: %v", ErrGrantInvalid, err)
	}
	if g.PromotionPolicy == PromotionExplicitAutoLocal && g.MaxAuthLevel < task.AuthLevelMerge {
		return fmt.Errorf("%w: explicitly_authorized_auto_integration requires grant max_auth_level >= N4 (got N%d)", ErrGrantPolicyDenied, g.MaxAuthLevel)
	}
	if len(g.AuthorizedProviders) == 0 && g.MaxRealAICalls > 0 {
		return fmt.Errorf("%w: authorized_providers required when max_real_ai_calls > 0", ErrGrantInvalid)
	}
	// Escopos da concessão não podem exceder AllowedScopes do projeto nem tocar ProtectedScopes.
	for _, sc := range g.AllowedScopes {
		clean := filepath.ToSlash(strings.TrimSpace(sc))
		if clean == "" {
			continue
		}
		if strings.HasPrefix(clean, "/") || strings.Contains(clean, "..") {
			return fmt.Errorf("%w: invalid scope %q", ErrGrantPolicyDenied, sc)
		}
		for _, prot := range proj.ProtectedScopes {
			if scopePrefixMatch(clean, filepath.ToSlash(strings.TrimSpace(prot))) {
				return fmt.Errorf("%w: grant scope %q touches project protected scope %q", ErrGrantPolicyDenied, sc, prot)
			}
		}
		if len(proj.AllowedScopes) > 0 {
			ok := false
			for _, allow := range proj.AllowedScopes {
				if scopePrefixMatch(clean, filepath.ToSlash(strings.TrimSpace(allow))) {
					ok = true
					break
				}
			}
			if !ok {
				return fmt.Errorf("%w: grant scope %q outside project allowed_scopes", ErrGrantPolicyDenied, sc)
			}
		}
	}
	if g.GrantHash != "" && g.GrantHash != ComputeGrantHash(g) {
		return fmt.Errorf("%w: grant hash mismatch (possible tampering)", ErrGrantPolicyDenied)
	}
	return nil
}

// EvaluateWindow avalia a janela própria definida na concessão operacional (quando configurada).
// Se a concessão não definir WindowStart/WindowEnd, retorna Allowed=true com Remaining=ExpiresAt-now.
func (g OperationalGrant) EvaluateWindow(now time.Time) WindowEvaluation {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if strings.TrimSpace(g.WindowStart) == "" || strings.TrimSpace(g.WindowEnd) == "" {
		rem := time.Duration(0)
		if !g.ExpiresAt.IsZero() && g.ExpiresAt.After(now) {
			rem = g.ExpiresAt.Sub(now)
		}
		return WindowEvaluation{
			Allowed:   true,
			WindowKey: "grant-unbounded-window",
			LocalNow:  now,
			Remaining: rem,
		}
	}
	tz := strings.TrimSpace(g.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	cfg := ScheduleConfig{
		Timezone:    tz,
		WindowStart: strings.TrimSpace(g.WindowStart),
		WindowEnd:   strings.TrimSpace(g.WindowEnd),
	}
	return cfg.EvaluateWindow(now, 0)
}

// ValidateGrantForRealInference valida pré-condições estritas antes de qualquer chamada real de IA.
func ValidateGrantForRealInference(g OperationalGrant, proj project.Project, t task.Task, providerID, modelID string, now time.Time) error {
	if err := ValidateGrant(g, proj, now); err != nil {
		return err
	}
	if !g.FinancialMode.IsFailClosedAllowed() {
		return fmt.Errorf("%w: financial_mode %q does not allow real inference", ErrGrantPolicyDenied, g.FinancialMode)
	}
	if !g.ContractualCompatibilityOK {
		return fmt.Errorf("%w: contractual compatibility for unattended execution is not explicitly confirmed on grant %q", ErrGrantPolicyDenied, g.ID)
	}
	if t.AuthLevel > g.MaxAuthLevel {
		return fmt.Errorf("%w: task auth N%d exceeds grant ceiling N%d", ErrGrantPolicyDenied, t.AuthLevel, g.MaxAuthLevel)
	}
	if len(g.AllowedTaskKinds) > 0 {
		allowed := false
		for _, k := range g.AllowedTaskKinds {
			if k == t.Kind {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("%w: task kind %q not permitted by grant %q", ErrGrantPolicyDenied, t.Kind, g.ID)
		}
	}
	if providerID != "" && len(g.AuthorizedProviders) > 0 {
		allowed := false
		for _, p := range g.AuthorizedProviders {
			if p == providerID {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("%w: provider %q not authorized by grant %q", ErrGrantPolicyDenied, providerID, g.ID)
		}
	}
	if modelID != "" && len(g.AuthorizedModels) > 0 {
		allowed := false
		for _, m := range g.AuthorizedModels {
			if m == modelID {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("%w: model %q not authorized by grant %q", ErrGrantPolicyDenied, modelID, g.ID)
		}
	}
	return nil
}

func scopePrefixMatch(path, prefix string) bool {
	if prefix == "" {
		return false
	}
	if path == prefix {
		return true
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return strings.HasPrefix(path, prefix+"/")
}

// ReservationState rastreia o estado durável de uma reserva atômica de chamada de IA.
type ReservationState string

const (
	ReservationReserved          ReservationState = "reserved"
	ReservationConfirmedConsumed ReservationState = "confirmed_consumed"
	ReservationUncertainConsumed ReservationState = "uncertain_consumed" // falha/crash durante chamada -> nunca liberada automaticamente!
	ReservationReleased          ReservationState = "released"           // somente se comprovadamente bloqueado antes da chamada
)

// BudgetReservation persiste a reserva atômica de orçamento operacional que sobrevive a crashes.
type BudgetReservation struct {
	ReservationID string           `json:"reservation_id"`
	GrantID       string           `json:"grant_id"`
	WindowKey     string           `json:"window_key"`
	TaskID        string           `json:"task_id"`
	ProviderID    string           `json:"provider_id"`
	ModelID       string           `json:"model_id"`
	Simulated     bool             `json:"simulated"`
	State         ReservationState `json:"state"`
	Reason        string           `json:"reason,omitempty"`
	ReservedAt    time.Time        `json:"reserved_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
}
