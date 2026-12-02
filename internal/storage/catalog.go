package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"praxis/internal/provider"
)

// ProviderSnapshotRecord representa um snapshot sanitizado persistido de modelos ou cotas.
type ProviderSnapshotRecord struct {
	SnapshotID      string    `json:"snapshot_id"`
	ProviderID      string    `json:"provider_id"`
	ProviderVersion string    `json:"provider_version"`
	Kind            string    `json:"kind"` // "models" | "quota"
	Method          string    `json:"method"`
	ObservedAt      time.Time `json:"observed_at"`
	ParseStatus     string    `json:"parse_status"`
	ParseError      string    `json:"parse_error,omitempty"`
	RawSanitized    string    `json:"raw_sanitized,omitempty"`
	DiffSummaryJSON string    `json:"diff_summary_json,omitempty"`
}

// SelectionDecisionRecord persiste uma decisão determinística de seleção de modelo para auditoria.
type SelectionDecisionRecord struct {
	DecisionID    string    `json:"decision_id"`
	TaskID        string    `json:"task_id"`
	ProjectID     string    `json:"project_id"`
	DecisionHash  string    `json:"decision_hash"`
	SnapshotRef   string    `json:"snapshot_ref,omitempty"`
	SelectedModel string    `json:"selected_model,omitempty"`
	DecisionJSON  string    `json:"decision_json"`
	RecordedAt    time.Time `json:"recorded_at"`
}

// ApplyModelDiscoverySnapshot persiste o snapshot bruto sanitizado, atualiza o catálogo de modelos,
// preserva registros históricos de modelos removidos e retorna o diff (Added, Removed, Modified).
func (s *SQLiteStore) ApplyModelDiscoverySnapshot(ctx context.Context, snap provider.ModelDiscoverySnapshot) (provider.ModelSnapshotDiff, error) {
	if strings.TrimSpace(snap.ProviderID) == "" {
		return provider.ModelSnapshotDiff{}, fmt.Errorf("snapshot provider_id is required")
	}
	if snap.ObservedAt.IsZero() {
		snap.ObservedAt = time.Now().UTC()
	}
	if strings.TrimSpace(snap.SnapshotID) == "" {
		snap.SnapshotID = fmt.Sprintf("models-%s-%d", snap.ProviderID, snap.ObservedAt.UnixNano())
	}

	diff := provider.ModelSnapshotDiff{ProviderID: snap.ProviderID}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return diff, err
	}
	defer tx.Rollback()

	// Se o parse falhou ou é incompatível, preservamos o snapshot sem alterar o catálogo existente.
	if snap.ParseStatus != "ok" {
		diffRaw, _ := json.Marshal(diff)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO provider_snapshots(snapshot_id, provider_id, provider_version, kind, method, observed_at, parse_status, parse_error, raw_sanitized, diff_summary_json)
			VALUES (?, ?, ?, 'models', ?, ?, ?, ?, ?, ?)
		`, snap.SnapshotID, snap.ProviderID, snap.ProviderVersion, snap.Method,
			snap.ObservedAt.UTC().Format(time.RFC3339Nano), snap.ParseStatus, snap.ParseError, snap.RawSanitized, string(diffRaw)); err != nil {
			return diff, err
		}
		return diff, tx.Commit()
	}

	existing := make(map[string]provider.CatalogModel)
	rows, err := tx.QueryContext(ctx, `
		SELECT provider_id, model_id, display_name, family, effort_variants_json,
		       announced_caps_json, observed_caps_json, quota_group, availability_state,
		       first_observed_at, last_observed_at, removed_at, provenance, confidence,
		       isolated_compat, metadata_json
		FROM model_catalog WHERE provider_id = ?
	`, snap.ProviderID)
	if err != nil {
		return diff, err
	}
	for rows.Next() {
		m, err := scanCatalogModel(rows)
		if err != nil {
			rows.Close()
			return diff, err
		}
		existing[m.ModelID] = m
	}
	rows.Close()

	// Consulta observações de cota mais recentes para vincular quota_group quando sustentado pelos dados.
	latestQuota, _ := s.latestQuotaTx(ctx, tx, snap.ProviderID)

	seenNow := make(map[string]struct{}, len(snap.Models))
	for _, incoming := range snap.Models {
		if strings.TrimSpace(incoming.ModelID) == "" {
			continue
		}
		seenNow[incoming.ModelID] = struct{}{}
		incoming.ProviderID = snap.ProviderID
		if incoming.LastObservedAt.IsZero() {
			incoming.LastObservedAt = snap.ObservedAt
		}
		if incoming.QuotaGroup == "" && len(latestQuota) > 0 {
			incoming.QuotaGroup = provider.MatchModelToQuotaGroup(incoming, latestQuota)
		}

		prev, exists := existing[incoming.ModelID]
		if !exists {
			if incoming.FirstObservedAt.IsZero() {
				incoming.FirstObservedAt = snap.ObservedAt
			}
			if incoming.AvailabilityState == "" {
				incoming.AvailabilityState = provider.ModelStateAccountAvailable
			}
			if incoming.Confidence == "" {
				incoming.Confidence = provider.ConfidenceNone
			}
			if incoming.IsolatedCompat == "" {
				incoming.IsolatedCompat = provider.IsolatedCompatUnknown
			}
			if err := upsertCatalogModelTx(ctx, tx, incoming); err != nil {
				return diff, err
			}
			diff.Added = append(diff.Added, incoming.ModelID)
			continue
		}

		// Modelo já conhecido: preservar histórico confirmado (first_observed_at, observed_caps, confidence, isolated_compat).
		merged := prev
		merged.LastObservedAt = snap.ObservedAt
		merged.RemovedAt = nil
		changed := false

		if incoming.DisplayName != "" && incoming.DisplayName != prev.DisplayName {
			merged.DisplayName = incoming.DisplayName
			changed = true
		}
		if incoming.Family != "" && incoming.Family != prev.Family {
			merged.Family = incoming.Family
			changed = true
		}
		if len(incoming.EffortVariants) > 0 && !stringSlicesEqual(incoming.EffortVariants, prev.EffortVariants) {
			merged.EffortVariants = incoming.EffortVariants
			changed = true
		}
		if incoming.QuotaGroup != "" && incoming.QuotaGroup != prev.QuotaGroup {
			merged.QuotaGroup = incoming.QuotaGroup
			changed = true
		}
		if prev.AvailabilityState == provider.ModelStateRemoved || prev.AvailabilityState == provider.ModelStateUnavailable {
			merged.AvailabilityState = incoming.AvailabilityState
			if merged.AvailabilityState == "" {
				merged.AvailabilityState = provider.ModelStateAccountAvailable
			}
			changed = true
		}
		if incoming.Provenance != "" {
			merged.Provenance = incoming.Provenance
		}

		if err := upsertCatalogModelTx(ctx, tx, merged); err != nil {
			return diff, err
		}
		if changed {
			diff.Modified = append(diff.Modified, incoming.ModelID)
		}
	}

	// Modelos anteriormente ativos que desapareceram da listagem são marcados como removed (preservando histórico).
	for id, prev := range existing {
		if _, ok := seenNow[id]; ok {
			continue
		}
		if prev.AvailabilityState != provider.ModelStateRemoved {
			prev.AvailabilityState = provider.ModelStateRemoved
			t := snap.ObservedAt.UTC()
			prev.RemovedAt = &t
			if err := upsertCatalogModelTx(ctx, tx, prev); err != nil {
				return diff, err
			}
			diff.Removed = append(diff.Removed, id)
		}
	}

	sort.Strings(diff.Added)
	sort.Strings(diff.Removed)
	sort.Strings(diff.Modified)

	diffRaw, _ := json.Marshal(diff)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO provider_snapshots(snapshot_id, provider_id, provider_version, kind, method, observed_at, parse_status, parse_error, raw_sanitized, diff_summary_json)
		VALUES (?, ?, ?, 'models', ?, ?, ?, ?, ?, ?)
	`, snap.SnapshotID, snap.ProviderID, snap.ProviderVersion, snap.Method,
		snap.ObservedAt.UTC().Format(time.RFC3339Nano), snap.ParseStatus, snap.ParseError, snap.RawSanitized, string(diffRaw)); err != nil {
		return diff, err
	}

	return diff, tx.Commit()
}

func upsertCatalogModelTx(ctx context.Context, tx *sql.Tx, m provider.CatalogModel) error {
	effJSON, _ := json.Marshal(m.EffortVariants)
	annJSON, _ := json.Marshal(m.AnnouncedCapabilities)
	obsJSON, _ := json.Marshal(m.ObservedCapabilities)
	metaJSON, _ := json.Marshal(m.Metadata)
	removedStr := ""
	if m.RemovedAt != nil && !m.RemovedAt.IsZero() {
		removedStr = m.RemovedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO model_catalog(
			provider_id, model_id, display_name, family, effort_variants_json,
			announced_caps_json, observed_caps_json, quota_group, availability_state,
			first_observed_at, last_observed_at, removed_at, provenance, confidence,
			isolated_compat, metadata_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider_id, model_id) DO UPDATE SET
			display_name = excluded.display_name,
			family = excluded.family,
			effort_variants_json = excluded.effort_variants_json,
			announced_caps_json = excluded.announced_caps_json,
			observed_caps_json = excluded.observed_caps_json,
			quota_group = excluded.quota_group,
			availability_state = excluded.availability_state,
			last_observed_at = excluded.last_observed_at,
			removed_at = excluded.removed_at,
			provenance = excluded.provenance,
			confidence = excluded.confidence,
			isolated_compat = excluded.isolated_compat,
			metadata_json = excluded.metadata_json
	`, m.ProviderID, m.ModelID, m.DisplayName, m.Family, string(effJSON),
		string(annJSON), string(obsJSON), m.QuotaGroup, string(m.AvailabilityState),
		m.FirstObservedAt.UTC().Format(time.RFC3339Nano), m.LastObservedAt.UTC().Format(time.RFC3339Nano),
		removedStr, m.Provenance, string(m.Confidence), string(m.IsolatedCompat), string(metaJSON))
	return err
}

// UpdateCatalogModel atualiza explicitamente um registro existente no catálogo (ex.: capacidade observada).
func (s *SQLiteStore) UpdateCatalogModel(ctx context.Context, m provider.CatalogModel) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := upsertCatalogModelTx(ctx, tx, m); err != nil {
		return err
	}
	return tx.Commit()
}

// ListModels lista modelos do catálogo (opcionalmente filtrando por fornecedor e incluindo removidos).
func (s *SQLiteStore) ListModels(ctx context.Context, providerID string, includeRemoved bool) ([]provider.CatalogModel, error) {
	query := `
		SELECT provider_id, model_id, display_name, family, effort_variants_json,
		       announced_caps_json, observed_caps_json, quota_group, availability_state,
		       first_observed_at, last_observed_at, removed_at, provenance, confidence,
		       isolated_compat, metadata_json
		FROM model_catalog
	`
	var conds []string
	var args []any
	if strings.TrimSpace(providerID) != "" {
		conds = append(conds, "provider_id = ?")
		args = append(args, strings.TrimSpace(providerID))
	}
	if !includeRemoved {
		conds = append(conds, "availability_state != 'removed'")
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY provider_id ASC, model_id ASC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []provider.CatalogModel
	for rows.Next() {
		m, err := scanCatalogModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetModel busca um modelo específico por (providerID, modelID).
func (s *SQLiteStore) GetModel(ctx context.Context, providerID, modelID string) (provider.CatalogModel, bool, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT provider_id, model_id, display_name, family, effort_variants_json,
		       announced_caps_json, observed_caps_json, quota_group, availability_state,
		       first_observed_at, last_observed_at, removed_at, provenance, confidence,
		       isolated_compat, metadata_json
		FROM model_catalog WHERE provider_id = ? AND model_id = ?
	`, strings.TrimSpace(providerID), strings.TrimSpace(modelID))
	m, err := scanCatalogModel(row)
	if err == sql.ErrNoRows {
		return provider.CatalogModel{}, false, nil
	}
	if err != nil {
		return provider.CatalogModel{}, false, err
	}
	return m, true, nil
}

// SaveQuotaSnapshot persiste o snapshot sanitizado de cota, grava os buckets observados
// e vincula quota_group aos modelos do catálogo quando sustentado pelos MemberHints.
func (s *SQLiteStore) SaveQuotaSnapshot(ctx context.Context, snap provider.QuotaSnapshot) error {
	if strings.TrimSpace(snap.ProviderID) == "" {
		return fmt.Errorf("quota snapshot provider_id is required")
	}
	if snap.ObservedAt.IsZero() {
		snap.ObservedAt = time.Now().UTC()
	}
	if strings.TrimSpace(snap.SnapshotID) == "" {
		snap.SnapshotID = fmt.Sprintf("quota-%s-%d", snap.ProviderID, snap.ObservedAt.UnixNano())
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO provider_snapshots(snapshot_id, provider_id, provider_version, kind, method, observed_at, parse_status, parse_error, raw_sanitized, diff_summary_json)
		VALUES (?, ?, ?, 'quota', ?, ?, ?, ?, ?, '{}')
	`, snap.SnapshotID, snap.ProviderID, snap.ProviderVersion, snap.Method,
		snap.ObservedAt.UTC().Format(time.RFC3339Nano), snap.ParseStatus, snap.ParseError, snap.RawSanitized); err != nil {
		return err
	}

	for i, b := range snap.Buckets {
		obsID := b.ObservationID
		if strings.TrimSpace(obsID) == "" {
			obsID = fmt.Sprintf("%s-b%d", snap.SnapshotID, i)
		}
		var rem sql.NullFloat64
		if b.RemainingPercent != nil {
			rem = sql.NullFloat64{Float64: *b.RemainingPercent, Valid: true}
		}
		var absLim sql.NullInt64
		if b.AbsoluteLimit != nil {
			absLim = sql.NullInt64{Int64: *b.AbsoluteLimit, Valid: true}
		}
		var obsUsage sql.NullInt64
		if b.ObservedUsage != nil {
			obsUsage = sql.NullInt64{Int64: *b.ObservedUsage, Valid: true}
		}
		resetStr := ""
		if b.ResetAt != nil && !b.ResetAt.IsZero() {
			resetStr = b.ResetAt.UTC().Format(time.RFC3339Nano)
		}
		validUntilStr := ""
		if b.ValidUntil != nil && !b.ValidUntil.IsZero() {
			validUntilStr = b.ValidUntil.UTC().Format(time.RFC3339Nano)
		}
		hintsJSON, _ := json.Marshal(b.MemberHints)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO quota_observations(
				observation_id, provider_id, provider_version, quota_group, group_description,
				bucket_id, window, remaining_percent, absolute_limit, observed_usage,
				disabled, reset_at, observed_at, valid_until, validity, source, member_hints_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, obsID, snap.ProviderID, snap.ProviderVersion, b.QuotaGroup, b.GroupDescription,
			b.BucketID, b.Window, rem, absLim, obsUsage,
			boolToInt(b.Disabled), resetStr, b.ObservedAt.UTC().Format(time.RFC3339Nano),
			validUntilStr, string(b.Validity), b.Source, string(hintsJSON)); err != nil {
			return err
		}
	}

	// Atualiza quota_group nos modelos já existentes do mesmo provedor quando houver match sustentado.
	if snap.ParseStatus == "ok" && len(snap.Buckets) > 0 {
		rows, err := tx.QueryContext(ctx, `
			SELECT provider_id, model_id, display_name, family, effort_variants_json,
			       announced_caps_json, observed_caps_json, quota_group, availability_state,
			       first_observed_at, last_observed_at, removed_at, provenance, confidence,
			       isolated_compat, metadata_json
			FROM model_catalog WHERE provider_id = ?
		`, snap.ProviderID)
		if err == nil {
			var toUpdate []provider.CatalogModel
			for rows.Next() {
				m, err := scanCatalogModel(rows)
				if err != nil {
					continue
				}
				matched := provider.MatchModelToQuotaGroup(m, snap.Buckets)
				if matched != "" && matched != m.QuotaGroup {
					m.QuotaGroup = matched
					toUpdate = append(toUpdate, m)
				}
			}
			rows.Close()
			for _, m := range toUpdate {
				if err := upsertCatalogModelTx(ctx, tx, m); err != nil {
					return err
				}
			}
		}
	}

	return tx.Commit()
}

// LatestQuotaObservations retorna a observação mais recente por (provider_id, quota_group, window).
func (s *SQLiteStore) LatestQuotaObservations(ctx context.Context, providerID string) ([]provider.QuotaBucketObservation, error) {
	return s.latestQuotaQuery(ctx, s.db, providerID)
}

func (s *SQLiteStore) latestQuotaTx(ctx context.Context, tx *sql.Tx, providerID string) ([]provider.QuotaBucketObservation, error) {
	return s.latestQuotaQuery(ctx, tx, providerID)
}

type sqlQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (s *SQLiteStore) latestQuotaQuery(ctx context.Context, q sqlQuerier, providerID string) ([]provider.QuotaBucketObservation, error) {
	query := `
		SELECT observation_id, provider_id, provider_version, quota_group, group_description,
		       bucket_id, window, remaining_percent, absolute_limit, observed_usage,
		       disabled, reset_at, observed_at, valid_until, validity, source, member_hints_json
		FROM quota_observations
	`
	var args []any
	if strings.TrimSpace(providerID) != "" {
		query += " WHERE provider_id = ?"
		args = append(args, strings.TrimSpace(providerID))
	}
	query += " ORDER BY observed_at DESC"

	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	seen := make(map[string]struct{})
	var out []provider.QuotaBucketObservation
	for rows.Next() {
		b, err := scanQuotaBucket(rows)
		if err != nil {
			return nil, err
		}
		key := b.ProviderID + "|" + b.QuotaGroup + "|" + b.Window
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ProviderID != out[j].ProviderID {
			return out[i].ProviderID < out[j].ProviderID
		}
		if out[i].QuotaGroup != out[j].QuotaGroup {
			return out[i].QuotaGroup < out[j].QuotaGroup
		}
		return out[i].Window < out[j].Window
	})
	return out, rows.Err()
}

// RecordModelPerformance persiste um registro real de desempenho observado.
func (s *SQLiteStore) RecordModelPerformance(ctx context.Context, rec provider.ModelPerformanceRecord) error {
	if rec.RecordedAt.IsZero() {
		rec.RecordedAt = time.Now().UTC()
	}
	if strings.TrimSpace(rec.RecordID) == "" {
		rec.RecordID = fmt.Sprintf("perf-%s-%d", rec.TaskID, rec.RecordedAt.UnixNano())
	}
	// Regra epistemológica: identidade só é confirmada quando observed_model é conhecido e não vazio.
	obs := strings.TrimSpace(rec.ObservedModel)
	if obs == "" || strings.EqualFold(obs, "unknown") {
		rec.ObservedModel = "unknown"
		rec.IdentityConfirmed = false
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO model_performance(
			record_id, task_id, project_id, provider_id, requested_model, observed_model,
			identity_confirmed, task_category, validation_profile, context_hash, context_bytes,
			input_tokens, output_tokens, thinking_tokens, cache_read_tokens, total_tokens,
			tokens_observed, duration_ms, technical_verdict, operational_outcome, attempts,
			human_intervention, recorded_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.RecordID, rec.TaskID, rec.ProjectID, rec.ProviderID, rec.RequestedModel, rec.ObservedModel,
		boolToInt(rec.IdentityConfirmed), rec.TaskCategory, rec.ValidationProfile, rec.ContextHash, rec.ContextBytes,
		rec.InputTokens, rec.OutputTokens, rec.ThinkingTokens, rec.CacheReadTokens, rec.TotalTokens,
		boolToInt(rec.TokensObserved), rec.DurationMS, rec.TechnicalVerdict, rec.OperationalOutcome, rec.Attempts,
		boolToInt(rec.HumanIntervention), rec.RecordedAt.UTC().Format(time.RFC3339Nano))
	return err
}

// ListModelPerformance lista registros de desempenho filtráveis por fornecedor e modelo.
func (s *SQLiteStore) ListModelPerformance(ctx context.Context, providerID, modelID string) ([]provider.ModelPerformanceRecord, error) {
	query := `
		SELECT record_id, task_id, project_id, provider_id, requested_model, observed_model,
		       identity_confirmed, task_category, validation_profile, context_hash, context_bytes,
		       input_tokens, output_tokens, thinking_tokens, cache_read_tokens, total_tokens,
		       tokens_observed, duration_ms, technical_verdict, operational_outcome, attempts,
		       human_intervention, recorded_at
		FROM model_performance
	`
	var conds []string
	var args []any
	if strings.TrimSpace(providerID) != "" {
		conds = append(conds, "provider_id = ?")
		args = append(args, strings.TrimSpace(providerID))
	}
	if strings.TrimSpace(modelID) != "" {
		conds = append(conds, "(observed_model = ? OR requested_model = ?)")
		args = append(args, strings.TrimSpace(modelID), strings.TrimSpace(modelID))
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY recorded_at DESC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []provider.ModelPerformanceRecord
	for rows.Next() {
		var r provider.ModelPerformanceRecord
		var idConf, tokObs, humInt int
		var recAt string
		if err := rows.Scan(
			&r.RecordID, &r.TaskID, &r.ProjectID, &r.ProviderID, &r.RequestedModel, &r.ObservedModel,
			&idConf, &r.TaskCategory, &r.ValidationProfile, &r.ContextHash, &r.ContextBytes,
			&r.InputTokens, &r.OutputTokens, &r.ThinkingTokens, &r.CacheReadTokens, &r.TotalTokens,
			&tokObs, &r.DurationMS, &r.TechnicalVerdict, &r.OperationalOutcome, &r.Attempts,
			&humInt, &recAt,
		); err != nil {
			return nil, err
		}
		r.IdentityConfirmed = idConf != 0
		r.TokensObserved = tokObs != 0
		r.HumanIntervention = humInt != 0
		r.RecordedAt, _ = time.Parse(time.RFC3339Nano, recAt)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SummarizeModelEfficiency agrega eficiência por contribuição tecnicamente aprovada,
// contabilizando apenas registros com IdentityConfirmed == true e ObservedModel == modelID.
func (s *SQLiteStore) SummarizeModelEfficiency(ctx context.Context, providerID, modelID string) (provider.ModelEfficiencySummary, error) {
	recs, err := s.ListModelPerformance(ctx, providerID, modelID)
	if err != nil {
		return provider.ModelEfficiencySummary{}, err
	}
	sum := provider.ModelEfficiencySummary{
		ProviderID: providerID,
		ModelID:    modelID,
	}
	var totalDurMS int64
	var approvedTokens int
	var approvedTokenCount int
	var approvedAttempts int
	for _, r := range recs {
		if !r.IdentityConfirmed || r.ObservedModel != modelID {
			if r.RequestedModel == modelID {
				sum.UnconfirmedIdentityRunCount++
			}
			continue
		}
		sum.ConfirmedRuns++
		totalDurMS += r.DurationMS
		if r.HumanIntervention {
			sum.HumanInterventionCount++
		}
		if r.TechnicalVerdict == "approved_technical" {
			sum.ApprovedTechnicalRuns++
			approvedAttempts += r.Attempts
			if r.TokensObserved {
				approvedTokens += r.TotalTokens
				approvedTokenCount++
			}
		}
	}
	if sum.ConfirmedRuns > 0 {
		sum.ApprovalRate = float64(sum.ApprovedTechnicalRuns) / float64(sum.ConfirmedRuns)
		sum.AvgDurationMS = float64(totalDurMS) / float64(sum.ConfirmedRuns)
	}
	if sum.ApprovedTechnicalRuns > 0 {
		sum.AvgAttemptsPerApproved = float64(approvedAttempts) / float64(sum.ApprovedTechnicalRuns)
	}
	if approvedTokenCount > 0 {
		sum.AvgTotalTokensPerApproved = float64(approvedTokens) / float64(approvedTokenCount)
	}
	return sum, nil
}

// ListProviderSnapshots retorna snapshots recentes de um fornecedor.
func (s *SQLiteStore) ListProviderSnapshots(ctx context.Context, providerID, kind string, limit int) ([]ProviderSnapshotRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	query := `
		SELECT snapshot_id, provider_id, provider_version, kind, method, observed_at, parse_status, parse_error, raw_sanitized, diff_summary_json
		FROM provider_snapshots
	`
	var conds []string
	var args []any
	if strings.TrimSpace(providerID) != "" {
		conds = append(conds, "provider_id = ?")
		args = append(args, strings.TrimSpace(providerID))
	}
	if strings.TrimSpace(kind) != "" {
		conds = append(conds, "kind = ?")
		args = append(args, strings.TrimSpace(kind))
	}
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY observed_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ProviderSnapshotRecord
	for rows.Next() {
		var r ProviderSnapshotRecord
		var obs string
		if err := rows.Scan(&r.SnapshotID, &r.ProviderID, &r.ProviderVersion, &r.Kind, &r.Method, &obs, &r.ParseStatus, &r.ParseError, &r.RawSanitized, &r.DiffSummaryJSON); err != nil {
			return nil, err
		}
		r.ObservedAt, _ = time.Parse(time.RFC3339Nano, obs)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecordSelectionDecision grava uma decisão determinística de seleção vinculada a tarefa/snapshot.
func (s *SQLiteStore) RecordSelectionDecision(ctx context.Context, rec SelectionDecisionRecord) error {
	if rec.RecordedAt.IsZero() {
		rec.RecordedAt = time.Now().UTC()
	}
	if strings.TrimSpace(rec.DecisionID) == "" {
		rec.DecisionID = fmt.Sprintf("sel-%s-%d", rec.TaskID, rec.RecordedAt.UnixNano())
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO selection_decisions(decision_id, task_id, project_id, decision_hash, snapshot_ref, selected_model, decision_json, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, rec.DecisionID, rec.TaskID, rec.ProjectID, rec.DecisionHash, rec.SnapshotRef, rec.SelectedModel, rec.DecisionJSON, rec.RecordedAt.UTC().Format(time.RFC3339Nano))
	return err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanCatalogModel(sc rowScanner) (provider.CatalogModel, error) {
	var m provider.CatalogModel
	var effJSON, annJSON, obsJSON, metaJSON string
	var avail, conf, iso string
	var firstObs, lastObs, remAt string
	if err := sc.Scan(
		&m.ProviderID, &m.ModelID, &m.DisplayName, &m.Family, &effJSON,
		&annJSON, &obsJSON, &m.QuotaGroup, &avail,
		&firstObs, &lastObs, &remAt, &m.Provenance, &conf,
		&iso, &metaJSON,
	); err != nil {
		return provider.CatalogModel{}, err
	}
	_ = json.Unmarshal([]byte(effJSON), &m.EffortVariants)
	_ = json.Unmarshal([]byte(annJSON), &m.AnnouncedCapabilities)
	_ = json.Unmarshal([]byte(obsJSON), &m.ObservedCapabilities)
	_ = json.Unmarshal([]byte(metaJSON), &m.Metadata)
	m.AvailabilityState = provider.ModelAvailabilityState(avail)
	m.Confidence = provider.ConfidenceLevel(conf)
	m.IsolatedCompat = provider.IsolatedCompatState(iso)
	m.FirstObservedAt, _ = time.Parse(time.RFC3339Nano, firstObs)
	m.LastObservedAt, _ = time.Parse(time.RFC3339Nano, lastObs)
	if remAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, remAt); err == nil {
			m.RemovedAt = &t
		}
	}
	return m, nil
}

func scanQuotaBucket(sc rowScanner) (provider.QuotaBucketObservation, error) {
	var b provider.QuotaBucketObservation
	var rem sql.NullFloat64
	var absLim, obsUsage sql.NullInt64
	var disabled int
	var resetStr, obsStr, validUntilStr, validity, hintsJSON string
	if err := sc.Scan(
		&b.ObservationID, &b.ProviderID, &b.ProviderVersion, &b.QuotaGroup, &b.GroupDescription,
		&b.BucketID, &b.Window, &rem, &absLim, &obsUsage,
		&disabled, &resetStr, &obsStr, &validUntilStr, &validity, &b.Source, &hintsJSON,
	); err != nil {
		return provider.QuotaBucketObservation{}, err
	}
	if rem.Valid {
		v := rem.Float64
		b.RemainingPercent = &v
	}
	if absLim.Valid {
		v := absLim.Int64
		b.AbsoluteLimit = &v
	}
	if obsUsage.Valid {
		v := obsUsage.Int64
		b.ObservedUsage = &v
	}
	b.Disabled = disabled != 0
	if resetStr != "" {
		if t, err := time.Parse(time.RFC3339Nano, resetStr); err == nil {
			b.ResetAt = &t
		}
	}
	b.ObservedAt, _ = time.Parse(time.RFC3339Nano, obsStr)
	if validUntilStr != "" {
		if t, err := time.Parse(time.RFC3339Nano, validUntilStr); err == nil {
			b.ValidUntil = &t
		}
	}
	b.Validity = provider.QuotaValidityState(validity)
	_ = json.Unmarshal([]byte(hintsJSON), &b.MemberHints)
	return b, nil
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
