package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"praxis/internal/planner"
	"praxis/internal/provider"
	"praxis/internal/task"
)

// PlanStatusSummary consolida o estado factual de um plano e de suas subtarefas materializadas na fila.
type PlanStatusSummary struct {
	PlanID         string            `json:"plan_id"`
	ProjectID      string            `json:"project_id"`
	PlanState      planner.PlanState `json:"plan_state"`
	PlanHash       string            `json:"plan_hash"`
	TotalSubtasks  int               `json:"total_subtasks"`
	Materialized   int               `json:"materialized"`
	TaskStatesByID map[string]string `json:"task_states_by_id,omitempty"`
	CountsByState  map[string]int    `json:"counts_by_state"`
	ApprovalNotice string            `json:"approval_notice,omitempty"`
}

// SavePlan persiste ou atualiza um plano e seus registros em plan_subtasks de forma transacional.
func (s *SQLiteStore) SavePlan(ctx context.Context, p planner.Plan) error {
	if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.ProjectID) == "" {
		return fmt.Errorf("plan id and project_id are required")
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.SchemaVersion == "" {
		p.SchemaVersion = planner.PlanSchemaVersion
	}
	if p.PlanHash == "" {
		p.PlanHash = planner.ComputePlanHash(p)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	approvedAtStr := ""
	if p.ApprovedAt != nil && !p.ApprovedAt.IsZero() {
		approvedAtStr = p.ApprovedAt.UTC().Format(time.RFC3339Nano)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO plans(
			plan_id, project_id, schema_version, original_objective, baseline_commit,
			template_id, state, state_reason, plan_hash, approved_by, approved_at,
			plan_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(plan_id) DO UPDATE SET
			state = excluded.state,
			state_reason = excluded.state_reason,
			plan_hash = excluded.plan_hash,
			approved_by = excluded.approved_by,
			approved_at = excluded.approved_at,
			plan_json = excluded.plan_json,
			updated_at = excluded.updated_at
	`, p.ID, p.ProjectID, p.SchemaVersion, p.OriginalObjective, p.BaselineCommit,
		p.TemplateID, string(p.State), p.StateReason, p.PlanHash, p.ApprovedBy, approvedAtStr,
		string(raw), p.CreatedAt.UTC().Format(time.RFC3339Nano), p.UpdatedAt.UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}

	for idx, st := range p.Subtasks {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO plan_subtasks(plan_id, subtask_id, task_id, subtask_order, modifies_code, expected_baseline, status, output_json, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 'pending', '{}', ?)
			ON CONFLICT(plan_id, subtask_id) DO UPDATE SET
				task_id = CASE WHEN excluded.task_id != '' THEN excluded.task_id ELSE plan_subtasks.task_id END,
				subtask_order = excluded.subtask_order,
				modifies_code = excluded.modifies_code,
				expected_baseline = excluded.expected_baseline,
				updated_at = excluded.updated_at
		`, p.ID, st.ID, st.MaterializedTaskID, idx, boolToInt(st.ModifiesCode), p.BaselineCommit,
			p.UpdatedAt.UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
	}

	return tx.Commit()
}

// GetPlan recupera um plano persistido pelo ID.
func (s *SQLiteStore) GetPlan(ctx context.Context, planID string) (planner.Plan, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT plan_json FROM plans WHERE plan_id = ?`, strings.TrimSpace(planID)).Scan(&raw)
	if err == sql.ErrNoRows {
		return planner.Plan{}, false, nil
	}
	if err != nil {
		return planner.Plan{}, false, err
	}
	var p planner.Plan
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return planner.Plan{}, false, err
	}
	return p, true, nil
}

// ListPlans lista planos persistidos (opcionalmente filtrados por projeto).
func (s *SQLiteStore) ListPlans(ctx context.Context, projectID string) ([]planner.Plan, error) {
	query := `SELECT plan_json FROM plans`
	var args []any
	if strings.TrimSpace(projectID) != "" {
		query += ` WHERE project_id = ?`
		args = append(args, strings.TrimSpace(projectID))
	}
	query += ` ORDER BY created_at DESC`

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []planner.Plan
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var p planner.Plan
		if err := json.Unmarshal([]byte(raw), &p); err == nil {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// ApprovePlan aprova explicitamente um plano validado (sem conceder autorização financeira,
// autorização de inferência real ou aprovação de promoção).
func (s *SQLiteStore) ApprovePlan(ctx context.Context, planID, approvedBy string, now time.Time) (planner.Plan, error) {
	if strings.TrimSpace(approvedBy) == "" {
		return planner.Plan{}, fmt.Errorf("approved_by is required to approve a plan")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p, ok, err := s.GetPlan(ctx, planID)
	if err != nil {
		return planner.Plan{}, err
	}
	if !ok {
		return planner.Plan{}, fmt.Errorf("plan %q not found", planID)
	}
	if p.State != planner.PlanValidated && p.State != planner.PlanNeedsHumanReview {
		return planner.Plan{}, fmt.Errorf("plan %q cannot be approved from state %q (must be validated or needs_human_review)", p.ID, p.State)
	}
	p.State = planner.PlanApproved
	p.ApprovedBy = strings.TrimSpace(approvedBy)
	ts := now.UTC()
	p.ApprovedAt = &ts
	p.ApprovalNotice = "Plan approval authorizes only task materialization into the queue; it does NOT grant financial authorization, real AI inference authorization, or promotion approval."
	p.UpdatedAt = ts
	if err := s.SavePlan(ctx, p); err != nil {
		return planner.Plan{}, err
	}
	return p, nil
}

// CancelPlan cancela um plano persistido.
func (s *SQLiteStore) CancelPlan(ctx context.Context, planID, reason string, now time.Time) (planner.Plan, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p, ok, err := s.GetPlan(ctx, planID)
	if err != nil {
		return planner.Plan{}, err
	}
	if !ok {
		return planner.Plan{}, fmt.Errorf("plan %q not found", planID)
	}
	p.State = planner.PlanCanceled
	p.StateReason = strings.TrimSpace(reason)
	p.UpdatedAt = now.UTC()
	if err := s.SavePlan(ctx, p); err != nil {
		return planner.Plan{}, err
	}
	return p, nil
}

// MaterializePlanTransactional materializa todas as subtarefas de um plano aprovado na fila SQLite
// existente em uma única transação ACID, com idempotência estrita e zero retries implícitos de IA.
func (s *SQLiteStore) MaterializePlanTransactional(ctx context.Context, planID string, now time.Time) (planner.Plan, []string, bool, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	p, ok, err := s.GetPlan(ctx, planID)
	if err != nil {
		return planner.Plan{}, nil, false, err
	}
	if !ok {
		return planner.Plan{}, nil, false, fmt.Errorf("plan %q not found", planID)
	}

	// Idempotência: se o plano já foi materializado, retorna os task_ids existentes sem duplicar.
	if p.State == planner.PlanEnqueued || p.State == planner.PlanRunning || p.State == planner.PlanCompleted {
		var existingIDs []string
		for _, st := range p.Subtasks {
			if st.MaterializedTaskID != "" {
				existingIDs = append(existingIDs, st.MaterializedTaskID)
			}
		}
		return p, existingIDs, true, nil
	}
	if p.State != planner.PlanApproved {
		return planner.Plan{}, nil, false, fmt.Errorf("plan %q must be approved before enqueue (current state=%s)", p.ID, p.State)
	}

	ordered, err := planner.TopologicalOrder(p.Subtasks)
	if err != nil {
		return planner.Plan{}, nil, false, err
	}

	subtaskToTaskID := make(map[string]string, len(ordered))
	for _, st := range ordered {
		subtaskToTaskID[st.ID] = fmt.Sprintf("%s--%s", p.ID, st.ID)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return planner.Plan{}, nil, false, err
	}
	defer tx.Rollback()

	var createdIDs []string
	for idx, st := range ordered {
		tid := subtaskToTaskID[st.ID]
		var deps []string
		for _, d := range st.Dependencies {
			deps = append(deps, subtaskToTaskID[d])
		}
		initState := task.StatePending
		if len(deps) == 0 {
			initState = task.StateReady
		}

		kind := task.KindDeterministic
		maxAttempts := st.MaxAttempts
		if maxAttempts <= 0 {
			maxAttempts = 1
		}
		var agentReq *provider.ExecutionRequest
		toolID := st.ToolID
		toolInput := st.ToolInput
		if st.NeedsAI {
			kind = task.KindAgent
			maxAttempts = 1 // ausência de retries implícitos de IA
			toolID = ""
			toolInput = nil
			promptBody := st.GeneratedPrompt
			if strings.TrimSpace(promptBody) == "" {
				promptBody = st.Objective
			}
			agentReq = &provider.ExecutionRequest{
				TaskID:  tid,
				Prompt:  promptBody,
				Model:   st.RequestedModel,
				Timeout: st.Timeout,
			}
		}
		evRefs := []string{
			"plan_id:" + p.ID,
			"plan_hash:" + p.PlanHash,
			"subtask_id:" + st.ID,
		}
		if p.BaselineCommit != "" {
			evRefs = append(evRefs, "expected_baseline:"+p.BaselineCommit)
		}
		if st.PromptHash != "" {
			evRefs = append(evRefs, "prompt_hash:"+st.PromptHash)
		}
		if st.Category != "" {
			evRefs = append(evRefs, "planned_category:"+string(st.Category))
		}
		if st.TimeoutSource != "" {
			evRefs = append(evRefs, "timeout_source:"+st.TimeoutSource)
		}
		if st.Timeout > 0 {
			evRefs = append(evRefs, "authorized_timeout:"+st.Timeout.String())
		}
		if st.ModifiesCode {
			evRefs = append(evRefs, "modifies_code:true")
		}

		t := task.Task{
			ID:                tid,
			ProjectID:         p.ProjectID,
			Title:             st.Title,
			Objective:         st.Objective,
			Kind:              kind,
			Priority:          st.Priority,
			AuthLevel:         st.AuthLevel,
			Scope:             append([]string(nil), st.Scope...),
			ValidationProfile: st.ValidationProfile,
			RequestedModel:    st.RequestedModel,
			Dependencies:      deps,
			State:             initState,
			Attempts:          0,
			MaxAttempts:       maxAttempts,
			Timeout:           st.Timeout,
			CreatedAt:         now.UTC(),
			UpdatedAt:         now.UTC(),
			ToolID:            toolID,
			ToolInput:         toolInput,
			AgentRequest:      agentReq,
			EvidenceRefs:      evRefs,
		}
		if t.Timeout <= 0 {
			t.Timeout = 60 * time.Second
		}
		if err := t.Validate(); err != nil {
			return planner.Plan{}, nil, false, fmt.Errorf("validate materialized task %q: %w", tid, err)
		}
		if err := insertTaskTx(ctx, tx, t); err != nil {
			return planner.Plan{}, nil, false, err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE plan_subtasks SET task_id = ?, subtask_order = ?, status = ?, updated_at = ?
			WHERE plan_id = ? AND subtask_id = ?
		`, tid, idx, string(initState), now.UTC().Format(time.RFC3339Nano), p.ID, st.ID); err != nil {
			return planner.Plan{}, nil, false, err
		}
		createdIDs = append(createdIDs, tid)
	}

	// Atualiza subtasks do plano com MaterializedTaskID e muda estado para PlanEnqueued na mesma transação.
	for i := range p.Subtasks {
		p.Subtasks[i].MaterializedTaskID = subtaskToTaskID[p.Subtasks[i].ID]
	}
	p.State = planner.PlanEnqueued
	p.UpdatedAt = now.UTC()
	raw, _ := json.Marshal(p)
	if _, err := tx.ExecContext(ctx, `
		UPDATE plans SET state = ?, plan_json = ?, updated_at = ? WHERE plan_id = ?
	`, string(p.State), string(raw), p.UpdatedAt.UTC().Format(time.RFC3339Nano), p.ID); err != nil {
		return planner.Plan{}, nil, false, err
	}

	if err := tx.Commit(); err != nil {
		return planner.Plan{}, nil, false, err
	}
	return p, createdIDs, false, nil
}

// GetPlanStatus consulta o estado atual consolidado de todas as tarefas materializadas de um plano.
func (s *SQLiteStore) GetPlanStatus(ctx context.Context, planID string) (PlanStatusSummary, error) {
	p, ok, err := s.GetPlan(ctx, planID)
	if err != nil {
		return PlanStatusSummary{}, err
	}
	if !ok {
		return PlanStatusSummary{}, fmt.Errorf("plan %q not found", planID)
	}
	sum := PlanStatusSummary{
		PlanID:         p.ID,
		ProjectID:      p.ProjectID,
		PlanState:      p.State,
		PlanHash:       p.PlanHash,
		TotalSubtasks:  len(p.Subtasks),
		TaskStatesByID: make(map[string]string),
		CountsByState:  make(map[string]int),
		ApprovalNotice: p.ApprovalNotice,
	}
	for _, st := range p.Subtasks {
		if st.MaterializedTaskID == "" {
			continue
		}
		sum.Materialized++
		if t, tErr := s.Get(ctx, st.MaterializedTaskID); tErr == nil {
			sum.TaskStatesByID[t.ID] = string(t.State)
			sum.CountsByState[string(t.State)]++
		}
	}
	return sum, nil
}

// PropagateDependencyBlocks bloqueia explicitamente tarefas pendentes/prontas cujas dependências
// falharam, foram bloqueadas/canceladas ou produziram candidato intermediário em awaiting_approval
// ainda não integrado à baseline (nunca simulando sucesso nem executando sobre candidato não integrado).
func (s *SQLiteStore) PropagateDependencyBlocks(ctx context.Context, now time.Time) ([]string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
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
	var blockedIDs []string
	changed := true
	for changed {
		changed = false
		for id, t := range allMap {
			if t.State != task.StatePending && t.State != task.StateReady {
				continue
			}
			for _, depID := range t.Dependencies {
				dep, ok := allMap[depID]
				if !ok {
					continue
				}
				var reason, outcome string
				switch dep.State {
				case task.StateFailed, task.StateBlocked, task.StateCanceled:
					reason = fmt.Sprintf("dependency_failed: upstream task %q ended in state %s", depID, dep.State)
					outcome = "dependency_failed"
				case task.StateAwaitingApproval:
					reason = fmt.Sprintf("intermediate_candidate_not_integrated: upstream task %q is awaiting_approval; human integration required before dependent step", depID)
					outcome = "intermediate_candidate_not_integrated"
				}
				if reason != "" {
					if err := task.Transition(&t, task.StateBlocked, reason, now); err == nil {
						t.OperationalOutcome = outcome
						if err := updateTaskTx(ctx, tx, t, ""); err != nil {
							return nil, err
						}
						allMap[id] = t
						blockedIDs = append(blockedIDs, id)
						changed = true
					}
					break
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return blockedIDs, nil
}
