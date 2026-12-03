package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"praxis/internal/planner"
	"praxis/internal/scheduler"
	"praxis/internal/task"
)

// PlanLineageEntry registra a evolução autorizada de commits integrados dentro de um plano.
type PlanLineageEntry struct {
	LineageID           string    `json:"lineage_id"`
	PlanID              string    `json:"plan_id"`
	SubtaskID           string    `json:"subtask_id"`
	ParentCommit        string    `json:"parent_commit"`
	IntegratedCommit    string    `json:"integrated_commit"`
	AuthorizationOrigin string    `json:"authorization_origin"`
	RecordedAt          time.Time `json:"recorded_at"`
}

// --- Operational Grants ---

func (s *SQLiteStore) SaveGrant(ctx context.Context, g scheduler.OperationalGrant) error {
	now := time.Now().UTC()
	if g.CreatedAt.IsZero() {
		g.CreatedAt = now
	}
	g.UpdatedAt = now
	g.GrantHash = scheduler.ComputeGrantHash(g)
	raw, err := json.Marshal(g)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO operational_grants(grant_id, project_id, authorized_by, grant_hash, revoked, expires_at, grant_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(grant_id) DO UPDATE SET
			revoked = excluded.revoked,
			grant_json = excluded.grant_json,
			updated_at = excluded.updated_at
	`, g.ID, g.ProjectID, g.AuthorizedBy, g.GrantHash, boolToInt(g.Revoked),
		g.ExpiresAt.UTC().Format(time.RFC3339Nano), string(raw),
		g.CreatedAt.UTC().Format(time.RFC3339Nano), g.UpdatedAt.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *SQLiteStore) GetGrant(ctx context.Context, grantID string) (scheduler.OperationalGrant, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT grant_json FROM operational_grants WHERE grant_id = ?`, strings.TrimSpace(grantID)).Scan(&raw)
	if err == sql.ErrNoRows {
		return scheduler.OperationalGrant{}, false, nil
	}
	if err != nil {
		return scheduler.OperationalGrant{}, false, err
	}
	var g scheduler.OperationalGrant
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return scheduler.OperationalGrant{}, false, err
	}
	return g, true, nil
}

func (s *SQLiteStore) ListGrants(ctx context.Context, projectID string) ([]scheduler.OperationalGrant, error) {
	q := `SELECT grant_json FROM operational_grants`
	var args []any
	if strings.TrimSpace(projectID) != "" {
		q += ` WHERE project_id = ?`
		args = append(args, strings.TrimSpace(projectID))
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scheduler.OperationalGrant
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var g scheduler.OperationalGrant
		if err := json.Unmarshal([]byte(raw), &g); err == nil {
			out = append(out, g)
		}
	}
	return out, rows.Err()
}

func (s *SQLiteStore) RevokeGrant(ctx context.Context, grantID, reason string, now time.Time) (scheduler.OperationalGrant, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	g, ok, err := s.GetGrant(ctx, grantID)
	if err != nil {
		return scheduler.OperationalGrant{}, err
	}
	if !ok {
		return scheduler.OperationalGrant{}, fmt.Errorf("grant %q not found", grantID)
	}
	g.Revoked = true
	t := now.UTC()
	g.RevokedAt = &t
	g.RevokeReason = strings.TrimSpace(reason)
	g.UpdatedAt = t
	if err := s.SaveGrant(ctx, g); err != nil {
		return scheduler.OperationalGrant{}, err
	}
	return g, nil
}

// --- Atomic Budget Reservations ---

// CheckBudgetAvailability verifica deterministicamente (somente leitura, sem criar reserva)
// se há orçamento disponível tanto na concessão individual (grant_id) quanto na janela operacional
// (window_key), aplicando exatamente a mesma contabilização de ReserveBudgetSlot.
func (s *SQLiteStore) CheckBudgetAvailability(
	ctx context.Context,
	grantID string,
	windowKey string,
	grantMaxCalls int,
	windowMaxCalls int,
) (grantUsed int, windowUsed int, err error) {
	if grantID != "" && grantMaxCalls >= 0 {
		if err := s.db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM budget_reservations
			WHERE grant_id = ? AND state IN ('reserved', 'confirmed_consumed', 'uncertain_consumed')
		`, grantID).Scan(&grantUsed); err != nil {
			return 0, 0, err
		}
		if grantUsed >= grantMaxCalls {
			return grantUsed, 0, fmt.Errorf("%w: grant %q reached max_real_ai_calls (%d/%d)",
				scheduler.ErrBudgetExhausted, grantID, grantUsed, grantMaxCalls)
		}
	}
	if windowKey != "" && windowMaxCalls >= 0 {
		if err := s.db.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM budget_reservations
			WHERE window_key = ? AND state IN ('reserved', 'confirmed_consumed', 'uncertain_consumed')
		`, windowKey).Scan(&windowUsed); err != nil {
			return grantUsed, 0, err
		}
		if windowUsed >= windowMaxCalls {
			return grantUsed, windowUsed, fmt.Errorf("%w: window %q reached max_ai_calls (%d/%d)",
				scheduler.ErrBudgetExhausted, windowKey, windowUsed, windowMaxCalls)
		}
	}
	return grantUsed, windowUsed, nil
}

// ReserveBudgetSlot reserva atomicamente uma unidade do orçamento de chamadas de IA
// (contabilizando reservas ativas, consumos confirmados E consumos incertos).
func (s *SQLiteStore) ReserveBudgetSlot(
	ctx context.Context,
	res scheduler.BudgetReservation,
	grantMaxCalls int,
	windowMaxCalls int,
) (scheduler.BudgetReservation, error) {
	if res.ReservedAt.IsZero() {
		res.ReservedAt = time.Now().UTC()
	}
	res.UpdatedAt = res.ReservedAt
	if strings.TrimSpace(res.ReservationID) == "" {
		res.ReservationID = fmt.Sprintf("res-%s-%d", res.TaskID, res.ReservedAt.UnixNano())
	}
	res.State = scheduler.ReservationReserved

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return scheduler.BudgetReservation{}, err
	}
	defer tx.Rollback()

	// Conta apenas chamadas que consomem orçamento (reserved + confirmed_consumed + uncertain_consumed).
	if res.GrantID != "" && grantMaxCalls >= 0 {
		var grantUsed int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM budget_reservations
			WHERE grant_id = ? AND state IN ('reserved', 'confirmed_consumed', 'uncertain_consumed')
		`, res.GrantID).Scan(&grantUsed); err != nil {
			return scheduler.BudgetReservation{}, err
		}
		if grantUsed >= grantMaxCalls {
			return scheduler.BudgetReservation{}, fmt.Errorf("%w: grant %q reached max_real_ai_calls (%d/%d)",
				scheduler.ErrBudgetExhausted, res.GrantID, grantUsed, grantMaxCalls)
		}
	}
	if res.WindowKey != "" && windowMaxCalls >= 0 {
		var winUsed int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM budget_reservations
			WHERE window_key = ? AND state IN ('reserved', 'confirmed_consumed', 'uncertain_consumed')
		`, res.WindowKey).Scan(&winUsed); err != nil {
			return scheduler.BudgetReservation{}, err
		}
		if winUsed >= windowMaxCalls {
			return scheduler.BudgetReservation{}, fmt.Errorf("%w: window %q reached max_ai_calls (%d/%d)",
				scheduler.ErrBudgetExhausted, res.WindowKey, winUsed, windowMaxCalls)
		}
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO budget_reservations(reservation_id, grant_id, window_key, task_id, provider_id, model_id, simulated, state, reason, reserved_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, res.ReservationID, res.GrantID, res.WindowKey, res.TaskID, res.ProviderID, res.ModelID,
		boolToInt(res.Simulated), string(res.State), res.Reason,
		res.ReservedAt.UTC().Format(time.RFC3339Nano), res.UpdatedAt.UTC().Format(time.RFC3339Nano)); err != nil {
		return scheduler.BudgetReservation{}, err
	}
	if err := tx.Commit(); err != nil {
		return scheduler.BudgetReservation{}, err
	}
	return res, nil
}

// FinalizeReservation atualiza o estado de uma reserva (confirmed_consumed, uncertain_consumed ou released).
func (s *SQLiteStore) FinalizeReservation(ctx context.Context, reservationID string, state scheduler.ReservationState, reason string, now time.Time) error {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE budget_reservations SET state = ?, reason = ?, updated_at = ? WHERE reservation_id = ?
	`, string(state), strings.TrimSpace(reason), now.UTC().Format(time.RFC3339Nano), strings.TrimSpace(reservationID))
	return err
}

// MarkOrphanReservationsUncertain marca qualquer reserva ainda em 'reserved' após reinicialização
// como 'uncertain_consumed' (nunca liberando automaticamente orçamento diante de falha incerta!).
func (s *SQLiteStore) MarkOrphanReservationsUncertain(ctx context.Context, reason string, now time.Time) (int64, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE budget_reservations
		SET state = 'uncertain_consumed', reason = ?, updated_at = ?
		WHERE state = 'reserved'
	`, strings.TrimSpace(reason), now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *SQLiteStore) ListReservations(ctx context.Context, windowKey string) ([]scheduler.BudgetReservation, error) {
	q := `SELECT reservation_id, grant_id, window_key, task_id, provider_id, model_id, simulated, state, reason, reserved_at, updated_at FROM budget_reservations`
	var args []any
	if strings.TrimSpace(windowKey) != "" {
		q += ` WHERE window_key = ?`
		args = append(args, strings.TrimSpace(windowKey))
	}
	q += ` ORDER BY reserved_at DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scheduler.BudgetReservation
	for rows.Next() {
		var r scheduler.BudgetReservation
		var sim int
		var st, resAt, updAt string
		if err := rows.Scan(&r.ReservationID, &r.GrantID, &r.WindowKey, &r.TaskID, &r.ProviderID, &r.ModelID, &sim, &st, &r.Reason, &resAt, &updAt); err != nil {
			return nil, err
		}
		r.Simulated = sim != 0
		r.State = scheduler.ReservationState(st)
		r.ReservedAt, _ = time.Parse(time.RFC3339Nano, resAt)
		r.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updAt)
		out = append(out, r)
	}
	return out, rows.Err()
}

// --- Schedule Config ---

func (s *SQLiteStore) SaveScheduleConfig(ctx context.Context, cfg scheduler.ScheduleConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO schedule_config(id, config_json, updated_at) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET config_json = excluded.config_json, updated_at = excluded.updated_at
	`, string(raw), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *SQLiteStore) GetScheduleConfig(ctx context.Context) (scheduler.ScheduleConfig, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT config_json FROM schedule_config WHERE id = 1`).Scan(&raw)
	if err == sql.ErrNoRows {
		return scheduler.DefaultScheduleConfig(), false, nil
	}
	if err != nil {
		return scheduler.ScheduleConfig{}, false, err
	}
	var cfg scheduler.ScheduleConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return scheduler.ScheduleConfig{}, false, err
	}
	return cfg, true, nil
}

// --- Provider Binary Fingerprints ---

func (s *SQLiteStore) SaveProviderBinaryFingerprint(ctx context.Context, fp scheduler.ProviderBinaryFingerprint) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO provider_binary_fingerprints(provider_id, resolved_path, version, binary_sha256, observed_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(provider_id) DO UPDATE SET
			resolved_path = excluded.resolved_path,
			version = excluded.version,
			binary_sha256 = excluded.binary_sha256,
			observed_at = excluded.observed_at
	`, fp.ProviderID, fp.ResolvedPath, fp.Version, fp.BinarySHA256, fp.ObservedAt.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *SQLiteStore) GetProviderBinaryFingerprint(ctx context.Context, providerID string) (*scheduler.ProviderBinaryFingerprint, error) {
	var fp scheduler.ProviderBinaryFingerprint
	var obs string
	err := s.db.QueryRowContext(ctx, `
		SELECT provider_id, resolved_path, version, binary_sha256, observed_at
		FROM provider_binary_fingerprints WHERE provider_id = ?
	`, strings.TrimSpace(providerID)).Scan(&fp.ProviderID, &fp.ResolvedPath, &fp.Version, &fp.BinarySHA256, &obs)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fp.ObservedAt, _ = time.Parse(time.RFC3339Nano, obs)
	return &fp, nil
}

// --- Authorized Plan Lineage & Intermediate Integration ---

// AdvancePlanBaselineAfterIntegration registra um commit legitimamente integrado para uma tarefa,
// promove a tarefa upstream para succeeded de forma idempotente, atualiza expected_baseline das
// subtarefas dependentes do mesmo plano, desbloqueia dependentes que estavam em
// intermediate_candidate_not_integrated e atualiza o estado agregado do plano na tabela plans.
func (s *SQLiteStore) AdvancePlanBaselineAfterIntegration(
	ctx context.Context,
	planID, upstreamTaskID, parentCommit, integratedCommit, authOrigin string,
	now time.Time,
) ([]string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	planID = strings.TrimSpace(planID)
	upstreamTaskID = strings.TrimSpace(upstreamTaskID)
	integratedCommit = strings.TrimSpace(integratedCommit)
	if upstreamTaskID == "" || integratedCommit == "" {
		return nil, fmt.Errorf("upstreamTaskID and integratedCommit are required")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	allMap, err := loadTaskMapTx(ctx, tx)
	if err != nil {
		return nil, err
	}

	up, ok := allMap[upstreamTaskID]
	if !ok {
		return nil, fmt.Errorf("upstream task %q not found", upstreamTaskID)
	}

	// Se planID não foi informado, tenta inferir de plan_id:<id> nas EvidenceRefs da tarefa.
	if planID == "" {
		for _, r := range up.EvidenceRefs {
			if strings.HasPrefix(r, "plan_id:") {
				planID = strings.TrimPrefix(r, "plan_id:")
				break
			}
		}
	}

	// Verifica idempotência ou conflito na tabela plan_lineage antes de inserir.
	alreadyRecorded := false
	if planID != "" {
		var existingCommit string
		qErr := tx.QueryRowContext(ctx, `
			SELECT integrated_commit FROM plan_lineage
			WHERE plan_id = ? AND subtask_id = ?
			ORDER BY recorded_at DESC LIMIT 1
		`, planID, upstreamTaskID).Scan(&existingCommit)
		if qErr == nil {
			if existingCommit == integratedCommit {
				alreadyRecorded = true
			} else {
				return nil, fmt.Errorf("plan_lineage conflict for %s/%s: already integrated %q, refusing %q",
					planID, upstreamTaskID, existingCommit, integratedCommit)
			}
		} else if qErr != sql.ErrNoRows {
			return nil, qErr
		}
	}

	// 1. Valida e atualiza estado da tarefa upstream (idempotente se já succeeded com o mesmo commit).
	commitRef := "integrated_commit:" + integratedCommit
	switch up.State {
	case task.StateAwaitingApproval:
		if err := task.Transition(&up, task.StateSucceeded, "integrated commit "+integratedCommit, now); err != nil {
			return nil, err
		}
		completed := now.UTC()
		up.CompletedAt = &completed
		if strings.HasPrefix(authOrigin, "operational_grant:") {
			up.OperationalOutcome = "promoted_local_auto_n4"
		} else {
			up.OperationalOutcome = "promoted_local"
		}
		if !containsExact(up.EvidenceRefs, commitRef) {
			up.EvidenceRefs = append(up.EvidenceRefs, commitRef)
		}
		if authOrigin != "" && !containsExact(up.EvidenceRefs, "auth_origin:"+authOrigin) {
			up.EvidenceRefs = append(up.EvidenceRefs, "auth_origin:"+authOrigin)
		}
		if err := updateTaskTx(ctx, tx, up, ""); err != nil {
			return nil, err
		}
		allMap[upstreamTaskID] = up
	case task.StateSucceeded:
		if !containsExact(up.EvidenceRefs, commitRef) && !alreadyRecorded {
			return nil, fmt.Errorf("upstream task %q is already succeeded with a different commit; refusing reconciliation for %s", upstreamTaskID, integratedCommit)
		}
	default:
		return nil, fmt.Errorf("upstream task %q in state %q cannot be reconciled as promoted (requires awaiting_approval or matching succeeded)", upstreamTaskID, up.State)
	}

	// 2. Grava linhagem autorizada se ainda não registrada.
	if planID != "" && !alreadyRecorded {
		lineageID := fmt.Sprintf("lin-%s-%d", planID, now.UnixNano())
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO plan_lineage(lineage_id, plan_id, subtask_id, parent_commit, integrated_commit, authorization_origin, recorded_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, lineageID, planID, upstreamTaskID, parentCommit, integratedCommit, authOrigin, now.UTC().Format(time.RFC3339Nano)); err != nil {
			return nil, err
		}
	}

	// 3. Atualiza expected_baseline e desbloqueia dependentes do mesmo plano que aguardavam integração.
	var unblocked []string
	if planID != "" {
		planRef := "plan_id:" + planID
		for id, t := range allMap {
			if id == upstreamTaskID || !containsExact(t.EvidenceRefs, planRef) {
				continue
			}
			updatedRefs := make([]string, 0, len(t.EvidenceRefs)+1)
			replaced := false
			for _, r := range t.EvidenceRefs {
				if strings.HasPrefix(r, "expected_baseline:") {
					updatedRefs = append(updatedRefs, "expected_baseline:"+integratedCommit)
					replaced = true
				} else {
					updatedRefs = append(updatedRefs, r)
				}
			}
			if !replaced {
				updatedRefs = append(updatedRefs, "expected_baseline:"+integratedCommit)
			}
			t.EvidenceRefs = updatedRefs

			if t.State == task.StateBlocked && t.OperationalOutcome == "intermediate_candidate_not_integrated" && containsExact(t.Dependencies, upstreamTaskID) {
				if err := task.Transition(&t, task.StateReady, "upstream candidate integrated: "+integratedCommit, now); err == nil {
					t.OperationalOutcome = ""
					t.BlockReason = ""
					unblocked = append(unblocked, id)
				}
			}
			if err := updateTaskTx(ctx, tx, t, ""); err != nil {
				return nil, err
			}
			allMap[id] = t
		}

		// 4. Recalcula e atualiza o estado agregado do plano na tabela plans.
		var rawPlan string
		if pErr := tx.QueryRowContext(ctx, `SELECT plan_json FROM plans WHERE plan_id = ?`, planID).Scan(&rawPlan); pErr == nil {
			var p planner.Plan
			if json.Unmarshal([]byte(rawPlan), &p) == nil && len(p.Subtasks) > 0 {
				allSucceeded := true
				anyFailed := false
				for _, st := range p.Subtasks {
					if st.MaterializedTaskID == "" {
						allSucceeded = false
						continue
					}
					mt, exists := allMap[st.MaterializedTaskID]
					if !exists || mt.State != task.StateSucceeded {
						allSucceeded = false
					}
					if exists && mt.State == task.StateFailed {
						anyFailed = true
					}
				}
				newState := p.State
				if allSucceeded {
					newState = planner.PlanCompleted
				} else if anyFailed {
					newState = planner.PlanBlocked
				} else if p.State == planner.PlanEnqueued {
					newState = planner.PlanRunning
				}
				if newState != p.State {
					p.State = newState
					p.UpdatedAt = now.UTC()
					if updRaw, mErr := json.Marshal(p); mErr == nil {
						if _, uErr := tx.ExecContext(ctx, `
							UPDATE plans SET state = ?, plan_json = ?, updated_at = ? WHERE plan_id = ?
						`, string(p.State), string(updRaw), p.UpdatedAt.UTC().Format(time.RFC3339Nano), p.ID); uErr != nil {
							return nil, uErr
						}
					}
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return unblocked, nil
}

// ListPlanLineage retorna a linhagem de commits integrados de um plano.
func (s *SQLiteStore) ListPlanLineage(ctx context.Context, planID string) ([]PlanLineageEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT lineage_id, plan_id, subtask_id, parent_commit, integrated_commit, authorization_origin, recorded_at
		FROM plan_lineage WHERE plan_id = ? ORDER BY recorded_at ASC
	`, strings.TrimSpace(planID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlanLineageEntry
	for rows.Next() {
		var e PlanLineageEntry
		var recAt string
		if err := rows.Scan(&e.LineageID, &e.PlanID, &e.SubtaskID, &e.ParentCommit, &e.IntegratedCommit, &e.AuthorizationOrigin, &recAt); err != nil {
			return nil, err
		}
		e.RecordedAt, _ = time.Parse(time.RFC3339Nano, recAt)
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- Daily Reports ---

func (s *SQLiteStore) SaveDailyReport(ctx context.Context, rep scheduler.DailyReport) error {
	if rep.GeneratedAt.IsZero() {
		rep.GeneratedAt = time.Now().UTC()
	}
	if strings.TrimSpace(rep.ReportID) == "" {
		rep.ReportID = fmt.Sprintf("rep-%s-%d", rep.WindowKey, rep.GeneratedAt.UnixNano())
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO daily_reports(report_id, window_key, report_json, generated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(report_id) DO UPDATE SET report_json = excluded.report_json, generated_at = excluded.generated_at
	`, rep.ReportID, rep.WindowKey, string(raw), rep.GeneratedAt.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *SQLiteStore) GetDailyReport(ctx context.Context, reportID string) (scheduler.DailyReport, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT report_json FROM daily_reports WHERE report_id = ?`, strings.TrimSpace(reportID)).Scan(&raw)
	if err == sql.ErrNoRows {
		return scheduler.DailyReport{}, false, nil
	}
	if err != nil {
		return scheduler.DailyReport{}, false, err
	}
	var rep scheduler.DailyReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		return scheduler.DailyReport{}, false, err
	}
	return rep, true, nil
}

func (s *SQLiteStore) ListDailyReports(ctx context.Context, limit int) ([]scheduler.DailyReport, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT report_json FROM daily_reports ORDER BY generated_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scheduler.DailyReport
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rep scheduler.DailyReport
		if err := json.Unmarshal([]byte(raw), &rep); err == nil {
			out = append(out, rep)
		}
	}
	return out, rows.Err()
}

func containsExact(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
