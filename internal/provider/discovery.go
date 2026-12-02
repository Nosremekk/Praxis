package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// ModelAvailabilityState distingue explicitamente o grau real de disponibilidade de um modelo.
// Presença em listagem nunca equivale a confirmação operacional.
type ModelAvailabilityState string

const (
	ModelStateUnknown          ModelAvailabilityState = "unknown"
	ModelStateAnnounced        ModelAvailabilityState = "announced"
	ModelStateAccountAvailable ModelAvailabilityState = "account_available"
	ModelStateUsable           ModelAvailabilityState = "usable"
	ModelStateUnavailable      ModelAvailabilityState = "unavailable"
	ModelStateRemoved          ModelAvailabilityState = "removed"
)

// ConfidenceLevel expressa o grau de confiança respaldado por evidências observáveis.
type ConfidenceLevel string

const (
	ConfidenceNone   ConfidenceLevel = "none"
	ConfidenceLow    ConfidenceLevel = "low"
	ConfidenceMedium ConfidenceLevel = "medium"
	ConfidenceHigh   ConfidenceLevel = "high"
)

// IsolatedCompatState registra compatibilidade observada com execução isolada (Podman/sandbox).
type IsolatedCompatState string

const (
	IsolatedCompatUnknown      IsolatedCompatState = "unknown"
	IsolatedCompatCompatible   IsolatedCompatState = "compatible"
	IsolatedCompatIncompatible IsolatedCompatState = "incompatible"
)

// FinancialAccessMode diferencia explicitamente o regime financeiro de acesso a um modelo/fornecedor.
type FinancialAccessMode string

const (
	FinancialModeUnknown           FinancialAccessMode = "unknown"
	FinancialModeSubscription      FinancialAccessMode = "existing_subscription"
	FinancialModeAdditionalCredits FinancialAccessMode = "additional_credits"
	FinancialModePayAsYouGoAPI     FinancialAccessMode = "pay_as_you_go_api"
	FinancialModePaidFallback      FinancialAccessMode = "paid_fallback"
)

// IsFailClosedAllowed retorna true apenas para assinatura existente explicitamente confirmada.
// Créditos adicionais, API paga, fallback pago e estado desconhecido são bloqueados por padrão.
func (m FinancialAccessMode) IsFailClosedAllowed() bool {
	return m == FinancialModeSubscription
}

// CatalogModel representa um registro persistível e agnóstico de fornecedor no catálogo de modelos.
type CatalogModel struct {
	ProviderID            string                 `json:"provider_id"`
	ModelID               string                 `json:"model_id"`
	DisplayName           string                 `json:"display_name,omitempty"`
	Family                string                 `json:"family,omitempty"`
	EffortVariants        []string               `json:"effort_variants,omitempty"`
	AnnouncedCapabilities []string               `json:"announced_capabilities,omitempty"`
	ObservedCapabilities  []string               `json:"observed_capabilities,omitempty"`
	QuotaGroup            string                 `json:"quota_group,omitempty"`
	AvailabilityState     ModelAvailabilityState `json:"availability_state"`
	FirstObservedAt       time.Time              `json:"first_observed_at"`
	LastObservedAt        time.Time              `json:"last_observed_at"`
	RemovedAt             *time.Time             `json:"removed_at,omitempty"`
	Provenance            string                 `json:"provenance"`
	Confidence            ConfidenceLevel        `json:"confidence"`
	IsolatedCompat        IsolatedCompatState    `json:"isolated_compat"`
	Metadata              map[string]string      `json:"metadata,omitempty"`
}

// ModelSnapshotDiff compara dois snapshots do catálogo de um fornecedor.
type ModelSnapshotDiff struct {
	ProviderID string   `json:"provider_id"`
	Added      []string `json:"added,omitempty"`
	Removed    []string `json:"removed,omitempty"`
	Modified   []string `json:"modified,omitempty"`
}

// ModelDiscoverySnapshot preserva o resultado sanitizado de uma descoberta de modelos (zero inferência).
type ModelDiscoverySnapshot struct {
	SnapshotID      string         `json:"snapshot_id"`
	ProviderID      string         `json:"provider_id"`
	ProviderVersion string         `json:"provider_version"`
	Method          string         `json:"method"`
	ObservedAt      time.Time      `json:"observed_at"`
	ParseStatus     string         `json:"parse_status"` // "ok", "incompatible", "error"
	ParseError      string         `json:"parse_error,omitempty"`
	RawSanitized    string         `json:"raw_sanitized"`
	Models          []CatalogModel `json:"models,omitempty"`
}

// QuotaValidityState classifica a confiabilidade temporal e estrutural de uma observação de cota.
type QuotaValidityState string

const (
	QuotaValidityValid        QuotaValidityState = "valid"
	QuotaValidityStale        QuotaValidityState = "stale"
	QuotaValidityIncompatible QuotaValidityState = "incompatible"
	QuotaValidityUnknown      QuotaValidityState = "unknown"
)

// QuotaBucketObservation representa uma janela de cota observada sem inventar campos ausentes.
type QuotaBucketObservation struct {
	ObservationID    string             `json:"observation_id,omitempty"`
	ProviderID       string             `json:"provider_id"`
	ProviderVersion  string             `json:"provider_version"`
	QuotaGroup       string             `json:"quota_group"`
	GroupDescription string             `json:"group_description,omitempty"`
	BucketID         string             `json:"bucket_id,omitempty"`
	Window           string             `json:"window"`
	RemainingPercent *float64           `json:"remaining_percent,omitempty"` // nil = desconhecido
	AbsoluteLimit    *int64             `json:"absolute_limit,omitempty"`    // nil = desconhecido
	ObservedUsage    *int64             `json:"observed_usage,omitempty"`    // nil = desconhecido
	Disabled         bool               `json:"disabled,omitempty"`
	ResetAt          *time.Time         `json:"reset_at,omitempty"` // nil = desconhecido
	ObservedAt       time.Time          `json:"observed_at"`
	ValidUntil       *time.Time         `json:"valid_until,omitempty"`
	Validity         QuotaValidityState `json:"validity"`
	Source           string             `json:"source"`
	MemberHints      []string           `json:"member_hints,omitempty"`
}

// IsExhausted indica se o bucket está comprovadamente esgotado.
func (q QuotaBucketObservation) IsExhausted() bool {
	if q.Disabled {
		return false
	}
	return q.RemainingPercent != nil && *q.RemainingPercent <= 0
}

// IsStale verifica se a observação expirou em relação a now e maxAge.
func (q QuotaBucketObservation) IsStale(now time.Time, maxAge time.Duration) bool {
	if q.Validity == QuotaValidityStale {
		return true
	}
	if q.ValidUntil != nil && now.After(*q.ValidUntil) {
		return true
	}
	if maxAge > 0 && !q.ObservedAt.IsZero() && now.Sub(q.ObservedAt) > maxAge {
		return true
	}
	return false
}

// QuotaSnapshot consolida uma observação completa de cotas de um fornecedor (somente leitura).
type QuotaSnapshot struct {
	SnapshotID      string                   `json:"snapshot_id"`
	ProviderID      string                   `json:"provider_id"`
	ProviderVersion string                   `json:"provider_version"`
	Method          string                   `json:"method"`
	ObservedAt      time.Time                `json:"observed_at"`
	ParseStatus     string                   `json:"parse_status"` // "ok", "incompatible", "error"
	ParseError      string                   `json:"parse_error,omitempty"`
	RawSanitized    string                   `json:"raw_sanitized"`
	Buckets         []QuotaBucketObservation `json:"buckets,omitempty"`
}

// ModelPerformanceRecord registra métricas reais observadas por execução/contribuição.
// Nunca atribui desempenho confirmado a modelo cuja identidade efetiva não foi observada.
type ModelPerformanceRecord struct {
	RecordID           string    `json:"record_id"`
	TaskID             string    `json:"task_id"`
	ProjectID          string    `json:"project_id"`
	ProviderID         string    `json:"provider_id"`
	RequestedModel     string    `json:"requested_model"`
	ObservedModel      string    `json:"observed_model"` // "unknown" se não observado
	IdentityConfirmed  bool      `json:"identity_confirmed"`
	TaskCategory       string    `json:"task_category,omitempty"`
	ValidationProfile  string    `json:"validation_profile,omitempty"`
	ContextHash        string    `json:"context_hash,omitempty"`
	ContextBytes       int       `json:"context_bytes,omitempty"`
	InputTokens        int       `json:"input_tokens"`
	OutputTokens       int       `json:"output_tokens"`
	ThinkingTokens     int       `json:"thinking_tokens"`
	CacheReadTokens    int       `json:"cache_read_tokens"`
	TotalTokens        int       `json:"total_tokens"`
	TokensObserved     bool      `json:"tokens_observed"`
	DurationMS         int64     `json:"duration_ms"`
	TechnicalVerdict   string    `json:"technical_verdict"`
	OperationalOutcome string    `json:"operational_outcome"`
	Attempts           int       `json:"attempts"`
	HumanIntervention  bool      `json:"human_intervention"`
	RecordedAt         time.Time `json:"recorded_at"`
}

// ModelEfficiencySummary agrega eficiência por contribuição tecnicamente aprovada
// usando exclusivamente registros com IdentityConfirmed == true.
type ModelEfficiencySummary struct {
	ProviderID                  string  `json:"provider_id"`
	ModelID                     string  `json:"model_id"`
	ConfirmedRuns               int     `json:"confirmed_runs"`
	ApprovedTechnicalRuns       int     `json:"approved_technical_runs"`
	ApprovalRate                float64 `json:"approval_rate"`
	AvgDurationMS               float64 `json:"avg_duration_ms"`
	AvgTotalTokensPerApproved   float64 `json:"avg_total_tokens_per_approved"`
	AvgAttemptsPerApproved      float64 `json:"avg_attempts_per_approved"`
	HumanInterventionCount      int     `json:"human_intervention_count"`
	UnconfirmedIdentityRunCount int     `json:"unconfirmed_identity_run_count"`
}

// ModelDiscoverer define o contrato agnóstico de fornecedor para descoberta dinâmica de modelos (zero inferência).
type ModelDiscoverer interface {
	ProviderID() string
	DiscoverModels(ctx context.Context) (ModelDiscoverySnapshot, error)
}

// QuotaObserver define o contrato agnóstico de fornecedor para observação somente leitura de cotas.
type QuotaObserver interface {
	ProviderID() string
	ObserveQuota(ctx context.Context) (QuotaSnapshot, error)
}

// ValidateModelEffortCompatibility detecta conflito estático entre sufixo de esforço no identificador
// do modelo (ex.: -low, -medium, -high, -xhigh, -max) e um argumento --effort divergente.
func ValidateModelEffortCompatibility(modelID, effort string) error {
	m := strings.ToLower(strings.TrimSpace(modelID))
	e := strings.ToLower(strings.TrimSpace(effort))
	if m == "" || e == "" {
		return nil
	}
	suffixes := []string{"-low", "-medium", "-high", "-xhigh", "-max"}
	for _, s := range suffixes {
		if strings.HasSuffix(m, s) {
			embedded := strings.TrimPrefix(s, "-")
			if embedded != e {
				return fmt.Errorf("model %q already embeds effort %q and conflicts with explicit effort %q", modelID, embedded, effort)
			}
			return fmt.Errorf("model %q already determines effort %q; omit redundant --effort flag", modelID, embedded)
		}
	}
	return nil
}

// ExtractModelSyntaxHints extrai apenas família e sufixo sintático de esforço do identificador,
// sem jamais inferir inteligência, custo, velocidade ou capacidade operacional a partir do nome.
func ExtractModelSyntaxHints(modelID string) (family string, effortVariant string) {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if lower == "" {
		return "unknown", ""
	}
	for _, s := range []string{"-xhigh", "-high", "-medium", "-low", "-max"} {
		if strings.HasSuffix(lower, s) {
			effortVariant = strings.TrimPrefix(s, "-")
			family = strings.TrimSuffix(lower, s)
			return family, effortVariant
		}
	}
	return lower, ""
}

// ParseAntigravityModelsDiscovery analisa a saída tabular de `agy models` (sem realizar inferências).
// Presença na listagem classifica o modelo como ModelStateAccountAvailable (nunca ModelStateUsable)
// com confiança ConfidenceNone até que haja evidência observada de execução.
func ParseAntigravityModelsDiscovery(providerID, providerVersion, raw string, observedAt time.Time) ModelDiscoverySnapshot {
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	if strings.TrimSpace(providerID) == "" {
		providerID = "antigravity-cli"
	}
	if strings.TrimSpace(providerVersion) == "" {
		providerVersion = "unknown"
	}
	sanitized := sanitizeMessage(raw)
	snap := ModelDiscoverySnapshot{
		SnapshotID:      fmt.Sprintf("models-%s-%d", providerID, observedAt.UnixNano()),
		ProviderID:      providerID,
		ProviderVersion: providerVersion,
		Method:          "agy models",
		ObservedAt:      observedAt,
		RawSanitized:    sanitized,
	}

	cleaned := strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(cleaned, "\n")
	seen := make(map[string]struct{})
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.Contains(trimmed, "Fetching available models") {
			continue
		}
		// Remove eventuais caracteres de spinner no início da linha
		trimmed = strings.TrimLeft(trimmed, "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏ ")
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		id := fields[0]
		if !isPlausibleDynamicModelID(id) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		display := strings.TrimSpace(strings.TrimPrefix(trimmed, id))
		family, effort := ExtractModelSyntaxHints(id)
		var efforts []string
		if effort != "" {
			efforts = []string{effort}
		}
		snap.Models = append(snap.Models, CatalogModel{
			ProviderID:        providerID,
			ModelID:           id,
			DisplayName:       display,
			Family:            family,
			EffortVariants:    efforts,
			AvailabilityState: ModelStateAccountAvailable,
			FirstObservedAt:   observedAt,
			LastObservedAt:    observedAt,
			Provenance:        "agy models",
			Confidence:        ConfidenceNone,
			IsolatedCompat:    IsolatedCompatUnknown,
		})
	}
	if len(snap.Models) == 0 {
		snap.ParseStatus = "incompatible"
		snap.ParseError = "no valid model identifiers parsed from agy models output"
		return snap
	}
	snap.ParseStatus = "ok"
	return snap
}

func isPlausibleDynamicModelID(id string) bool {
	if len(id) < 3 || len(id) > 128 {
		return false
	}
	if strings.HasPrefix(id, "-") || strings.ContainsAny(id, " \t/\\") {
		return false
	}
	hasAlpha := false
	hasDashOrDigit := false
	for _, r := range id {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			hasAlpha = true
		case r >= '0' && r <= '9':
			hasDashOrDigit = true
		case r == '-' || r == '.' || r == '_':
			hasDashOrDigit = true
		default:
			return false
		}
	}
	return hasAlpha && hasDashOrDigit
}

// ParseAntigravityUsageJSON analisa a saída estruturada de `agy usage --json` (zero inferência).
// Se o formato divergir do contrato esperado, retorna ParseStatus="incompatible" sem inventar valores.
func ParseAntigravityUsageJSON(providerID, providerVersion, raw string, observedAt time.Time, ttl time.Duration) QuotaSnapshot {
	if observedAt.IsZero() {
		observedAt = time.Now().UTC()
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	if strings.TrimSpace(providerID) == "" {
		providerID = "antigravity-cli"
	}
	if strings.TrimSpace(providerVersion) == "" {
		providerVersion = "unknown"
	}
	snap := QuotaSnapshot{
		SnapshotID:      fmt.Sprintf("quota-%s-%d", providerID, observedAt.UnixNano()),
		ProviderID:      providerID,
		ProviderVersion: providerVersion,
		Method:          "agy usage --json",
		ObservedAt:      observedAt,
		RawSanitized:    sanitizeMessage(raw),
	}

	var doc struct {
		Status  string `json:"status"`
		Command *struct {
			Name string `json:"name"`
			Data *struct {
				Description string `json:"description"`
				Groups      []struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Buckets     []struct {
						ID                string   `json:"id"`
						Name              string   `json:"name"`
						Description       string   `json:"description"`
						Window            string   `json:"window"`
						Disabled          bool     `json:"disabled"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}

	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &doc); err != nil {
		snap.ParseStatus = "incompatible"
		snap.ParseError = fmt.Sprintf("invalid json from agy usage --json: %v", err)
		return snap
	}
	if doc.Command == nil || doc.Command.Name != "usage" || doc.Command.Data == nil || len(doc.Command.Data.Groups) == 0 {
		snap.ParseStatus = "incompatible"
		snap.ParseError = "missing command.data.groups in agy usage --json output"
		return snap
	}

	validUntil := observedAt.Add(ttl)
	for _, g := range doc.Command.Data.Groups {
		groupName := strings.TrimSpace(g.Name)
		if groupName == "" {
			continue
		}
		hints := parseQuotaGroupMemberHints(g.Description)
		for _, b := range g.Buckets {
			win := strings.TrimSpace(b.Window)
			if win == "" {
				win = strings.TrimSpace(b.Name)
			}
			var remPct *float64
			if b.RemainingFraction != nil {
				pct := (*b.RemainingFraction) * 100.0
				remPct = &pct
			}
			var resetAt *time.Time
			if rt := strings.TrimSpace(b.ResetTime); rt != "" {
				if parsed, err := time.Parse(time.RFC3339, rt); err == nil {
					utc := parsed.UTC()
					resetAt = &utc
				}
			}
			snap.Buckets = append(snap.Buckets, QuotaBucketObservation{
				ObservationID:    fmt.Sprintf("qobs-%s-%s-%d", groupName, win, observedAt.UnixNano()),
				ProviderID:       providerID,
				ProviderVersion:  providerVersion,
				QuotaGroup:       groupName,
				GroupDescription: strings.TrimSpace(g.Description),
				BucketID:         strings.TrimSpace(b.ID),
				Window:           win,
				RemainingPercent: remPct,
				AbsoluteLimit:    nil, // não informado pelo agy usage
				ObservedUsage:    nil, // não informado pelo agy usage
				Disabled:         b.Disabled,
				ResetAt:          resetAt,
				ObservedAt:       observedAt,
				ValidUntil:       &validUntil,
				Validity:         QuotaValidityValid,
				Source:           "agy usage --json",
				MemberHints:      hints,
			})
		}
	}

	if len(snap.Buckets) == 0 {
		snap.ParseStatus = "incompatible"
		snap.ParseError = "no quota buckets parsed from agy usage --json"
		return snap
	}
	snap.ParseStatus = "ok"
	return snap
}

func parseQuotaGroupMemberHints(desc string) []string {
	idx := strings.Index(strings.ToLower(desc), "models within this group:")
	if idx < 0 {
		return nil
	}
	rest := strings.TrimSpace(desc[idx+len("models within this group:"):])
	parts := strings.Split(rest, ",")
	var hints []string
	for _, p := range parts {
		clean := strings.TrimSpace(p)
		if clean != "" {
			hints = append(hints, clean)
		}
	}
	return hints
}

// MatchModelToQuotaGroup associa um modelo a um grupo de cota somente quando sustentado
// pelos MemberHints explícitos reportados na observação de cota.
func MatchModelToQuotaGroup(m CatalogModel, buckets []QuotaBucketObservation) string {
	dispLower := strings.ToLower(strings.TrimSpace(m.DisplayName))
	idLower := strings.ToLower(strings.TrimSpace(m.ModelID))
	for _, b := range buckets {
		for _, hint := range b.MemberHints {
			h := strings.ToLower(strings.TrimSpace(hint))
			if h == "" {
				continue
			}
			if dispLower != "" && strings.HasPrefix(dispLower, h) {
				return b.QuotaGroup
			}
			// Match estrutural normalizado (ex.: "Gemini 4 Carbon" vs "gemini-4-carbon-high")
			norm := strings.ReplaceAll(strings.ReplaceAll(h, " ", "-"), ".", "-")
			if norm != "" && strings.HasPrefix(idLower, norm) {
				return b.QuotaGroup
			}
		}
	}
	return m.QuotaGroup
}
