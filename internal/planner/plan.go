// Package planner implementa representação versionada de planos operacionais em DAG,
// planejamento determinístico por templates, contrato agnóstico de planejamento assistido,
// geração automática de prompts e bootstrap supervisionado de evidências sobre modelos.
package planner

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"praxis/internal/project"
	"praxis/internal/selector"
	"praxis/internal/task"
	"praxis/internal/tools"
)

const PlanSchemaVersion = "praxis.plan.v1"

var (
	ErrInvalidPlan      = errors.New("invalid plan")
	ErrPlanCycle        = errors.New("plan dependency cycle detected")
	ErrPlanPolicyDenied = errors.New("plan violates project security or authorization policy")
	ErrPlanLimits       = errors.New("plan exceeds configured operational limits")
)

// PlanState representa o ciclo de vida explícito de um plano operacional.
type PlanState string

const (
	PlanDraft            PlanState = "draft"
	PlanNeedsPlanning    PlanState = "needs_planning"
	PlanNeedsHumanReview PlanState = "needs_human_review"
	PlanValidated        PlanState = "validated"
	PlanApproved         PlanState = "approved"
	PlanEnqueued         PlanState = "enqueued"
	PlanRunning          PlanState = "running"
	PlanCompleted        PlanState = "completed"
	PlanBlocked          PlanState = "blocked"
	PlanCanceled         PlanState = "canceled"
)

// PlanLimits define limites operacionais exatos e configuráveis para contenção de recursos.
type PlanLimits struct {
	MaxSubtasks        int           `json:"max_subtasks"`
	MaxDAGDepth        int           `json:"max_dag_depth"`
	MaxPlannedAICalls  int           `json:"max_planned_ai_calls"`
	MaxAttemptsPerTask int           `json:"max_attempts_per_task"`
	MaxTotalDuration   time.Duration `json:"max_total_duration"`
	MaxContextBytes    int           `json:"max_context_bytes"`
	MaxEvidenceBytes   int64         `json:"max_evidence_bytes"`
	LimitsAreExact     bool          `json:"limits_are_exact"` // sempre true para estes tetos
}

// DefaultPlanLimits retorna limites conservadores adequados para operação supervisionada em VPS 4 GB.
func DefaultPlanLimits() PlanLimits {
	return PlanLimits{
		MaxSubtasks:        12,
		MaxDAGDepth:        6,
		MaxPlannedAICalls:  4,
		MaxAttemptsPerTask: 2,
		MaxTotalDuration:   4 * time.Hour,
		MaxContextBytes:    128 * 1024,
		MaxEvidenceBytes:   16 * 1024 * 1024,
		LimitsAreExact:     true,
	}
}

// Subtask representa um nó verificável no DAG de execução de um plano.
type Subtask struct {
	ID                 string                      `json:"id"`
	Title              string                      `json:"title"`
	Objective          string                      `json:"objective"`
	Inputs             []string                    `json:"inputs,omitempty"`
	ExpectedOutputs    []string                    `json:"expected_outputs,omitempty"`
	ToolID             string                      `json:"tool_id,omitempty"`
	ToolInput          map[string]any              `json:"tool_input,omitempty"`
	NeedsAI            bool                        `json:"needs_ai"`
	ModifiesCode       bool                        `json:"modifies_code,omitempty"`
	Category           selector.TaskCategory       `json:"category"`
	AuthLevel          task.AuthLevel              `json:"auth_level"`
	Scope              []string                    `json:"scope,omitempty"`
	Dependencies       []string                    `json:"dependencies,omitempty"`
	ValidationProfile  string                      `json:"validation_profile,omitempty"`
	AcceptanceCriteria []string                    `json:"acceptance_criteria,omitempty"`
	Priority           task.Priority               `json:"priority"`
	Timeout            time.Duration               `json:"timeout"`
	TimeoutSource      string                      `json:"timeout_source,omitempty"`
	MaxAttempts        int                         `json:"max_attempts"`
	RequestedModel     string                      `json:"requested_model,omitempty"`
	RoutingDecision    *selector.SelectionDecision `json:"routing_decision,omitempty"`
	PromptVersion      string                      `json:"prompt_version,omitempty"`
	PromptHash         string                      `json:"prompt_hash,omitempty"`
	PromptBytes        int                         `json:"prompt_bytes,omitempty"`
	GeneratedPrompt    string                      `json:"generated_prompt,omitempty"`
	MaterializedTaskID string                      `json:"materialized_task_id,omitempty"`
}

// Plan representa um plano operacional versionado, auditável e validável.
type Plan struct {
	SchemaVersion      string                      `json:"schema_version"`
	ID                 string                      `json:"id"`
	ProjectID          string                      `json:"project_id"`
	OriginalObjective  string                      `json:"original_objective"`
	BaselineCommit     string                      `json:"baseline_commit,omitempty"`
	TemplateID         string                      `json:"template_id,omitempty"`
	PolicySummary      string                      `json:"policy_summary,omitempty"`
	Subtasks           []Subtask                   `json:"subtasks"`
	AcceptanceCriteria []string                    `json:"acceptance_criteria,omitempty"`
	Scopes             []string                    `json:"scopes,omitempty"`
	Risks              []string                    `json:"risks,omitempty"`
	Limits             PlanLimits                  `json:"limits"`
	Strategy           selector.OperationalProfile `json:"strategy"`
	State              PlanState                   `json:"state"`
	StateReason        string                      `json:"state_reason,omitempty"`
	Provenance         string                      `json:"provenance"` // ex.: "deterministic_template:performance_investigation" ou "ai_planner:simulated"
	ApprovedBy         string                      `json:"approved_by,omitempty"`
	ApprovedAt         *time.Time                  `json:"approved_at,omitempty"`
	ApprovalNotice     string                      `json:"approval_notice,omitempty"`
	PlanHash           string                      `json:"plan_hash"`
	CreatedAt          time.Time                   `json:"created_at"`
	UpdatedAt          time.Time                   `json:"updated_at"`
}

// ComputePlanHash calcula o SHA-256 canônico da estrutura executável do plano.
func ComputePlanHash(p Plan) string {
	canon := struct {
		SchemaVersion     string                      `json:"schema_version"`
		ID                string                      `json:"id"`
		ProjectID         string                      `json:"project_id"`
		OriginalObjective string                      `json:"original_objective"`
		BaselineCommit    string                      `json:"baseline_commit"`
		TemplateID        string                      `json:"template_id"`
		Subtasks          []Subtask                   `json:"subtasks"`
		Scopes            []string                    `json:"scopes"`
		Limits            PlanLimits                  `json:"limits"`
		Strategy          selector.OperationalProfile `json:"strategy"`
		Provenance        string                      `json:"provenance"`
	}{
		SchemaVersion:     p.SchemaVersion,
		ID:                p.ID,
		ProjectID:         p.ProjectID,
		OriginalObjective: p.OriginalObjective,
		BaselineCommit:    p.BaselineCommit,
		TemplateID:        p.TemplateID,
		Subtasks:          p.Subtasks,
		Scopes:            p.Scopes,
		Limits:            p.Limits,
		Strategy:          p.Strategy,
		Provenance:        p.Provenance,
	}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ValidatePlan verifica integralmente o DAG, limites operacionais, escopos, ferramentas e
// conformidade com as políticas do projeto (sem jamais permitir ampliação de autorização).
func ValidatePlan(p Plan, proj project.Project, reg *tools.Registry) error {
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("%w: plan id cannot be empty", ErrInvalidPlan)
	}
	if strings.TrimSpace(p.ProjectID) == "" || p.ProjectID != proj.ID {
		return fmt.Errorf("%w: plan project_id %q does not match authorized project %q", ErrPlanPolicyDenied, p.ProjectID, proj.ID)
	}
	if strings.TrimSpace(p.OriginalObjective) == "" {
		return fmt.Errorf("%w: original_objective cannot be empty", ErrInvalidPlan)
	}
	if p.State == PlanNeedsPlanning || p.State == PlanNeedsHumanReview {
		// Planos marcados explicitamente como ambíguos/pendentes de revisão não exigem subtarefas ainda.
		return nil
	}
	if len(p.Subtasks) == 0 {
		return fmt.Errorf("%w: plan must contain at least one subtask", ErrInvalidPlan)
	}

	limits := p.Limits
	if limits.MaxSubtasks <= 0 {
		limits = DefaultPlanLimits()
	}
	if len(p.Subtasks) > limits.MaxSubtasks {
		return fmt.Errorf("%w: subtask count %d exceeds max_subtasks %d", ErrPlanLimits, len(p.Subtasks), limits.MaxSubtasks)
	}

	if reg == nil {
		reg = tools.NewDefaultRegistry()
	}

	allowedTools := make(map[string]bool, len(proj.AllowedTools))
	for _, t := range proj.AllowedTools {
		allowedTools[strings.TrimSpace(t)] = true
	}

	byID := make(map[string]Subtask, len(p.Subtasks))
	var plannedAICalls int
	var totalDuration time.Duration

	for _, st := range p.Subtasks {
		if strings.TrimSpace(st.ID) == "" {
			return fmt.Errorf("%w: subtask id cannot be empty", ErrInvalidPlan)
		}
		if _, dup := byID[st.ID]; dup {
			return fmt.Errorf("%w: duplicate subtask id %q", ErrInvalidPlan, st.ID)
		}
		if strings.TrimSpace(st.Title) == "" || strings.TrimSpace(st.Objective) == "" {
			return fmt.Errorf("%w: subtask %q requires title and objective", ErrInvalidPlan, st.ID)
		}
		if st.AuthLevel < task.AuthLevelObserve || st.AuthLevel > task.AuthLevelDeploy {
			return fmt.Errorf("%w: subtask %q auth_level N%d out of range", ErrInvalidPlan, st.ID, st.AuthLevel)
		}
		if st.AuthLevel > proj.MaxAuthLevel {
			return fmt.Errorf("%w: subtask %q requests N%d above project ceiling N%d", ErrPlanPolicyDenied, st.ID, st.AuthLevel, proj.MaxAuthLevel)
		}
		if st.AuthLevel >= task.AuthLevelGitRemote {
			return fmt.Errorf("%w: plan cannot authorize remote/merge/deploy level N%d automatically", ErrPlanPolicyDenied, st.AuthLevel)
		}
		if st.MaxAttempts > 0 && limits.MaxAttemptsPerTask > 0 && st.MaxAttempts > limits.MaxAttemptsPerTask {
			return fmt.Errorf("%w: subtask %q max_attempts %d exceeds limit %d", ErrPlanLimits, st.ID, st.MaxAttempts, limits.MaxAttemptsPerTask)
		}
		totalDuration += st.Timeout

		if st.Category == selector.CategoryT0 && st.NeedsAI {
			return fmt.Errorf("%w: subtask %q is T0 and cannot require AI", ErrInvalidPlan, st.ID)
		}
		if st.NeedsAI {
			plannedAICalls++
			if len(st.Scope) == 0 {
				return fmt.Errorf("%w: AI subtask %q requires explicit scope", ErrPlanPolicyDenied, st.ID)
			}
			if st.ModifiesCode && st.AuthLevel < task.AuthLevelDevLocal {
				return fmt.Errorf("%w: code-modifying subtask %q requires at least N2", ErrPlanPolicyDenied, st.ID)
			}
		} else {
			if strings.TrimSpace(st.ToolID) == "" {
				return fmt.Errorf("%w: deterministic subtask %q requires registered tool_id", ErrInvalidPlan, st.ID)
			}
			spec, ok := reg.Get(st.ToolID)
			if !ok {
				return fmt.Errorf("%w: subtask %q references unregistered tool %q", ErrPlanPolicyDenied, st.ID, st.ToolID)
			}
			if spec.RequiredAuthLevel > proj.MaxAuthLevel {
				return fmt.Errorf("%w: tool %q requires N%d above project max N%d", ErrPlanPolicyDenied, st.ToolID, spec.RequiredAuthLevel, proj.MaxAuthLevel)
			}
			if len(allowedTools) > 0 && !allowedTools[st.ToolID] {
				// Ferramentas somente leitura N0 do catálogo padrão são permitidas se projeto não as restringiu explicitamente;
				// mas se tool exige escrita (> N0), deve estar na allowlist do projeto.
				if spec.RequiredAuthLevel > task.AuthLevelObserve {
					return fmt.Errorf("%w: tool %q is not in project allowed_tools", ErrPlanPolicyDenied, st.ToolID)
				}
			}
		}

		// Validação de escopo contra AllowedScopes e ProtectedScopes do projeto.
		if err := validateSubtaskScopes(st.ID, st.Scope, proj); err != nil {
			return err
		}

		byID[st.ID] = st
	}

	if limits.MaxPlannedAICalls >= 0 && plannedAICalls > limits.MaxPlannedAICalls {
		return fmt.Errorf("%w: planned AI calls %d exceeds max_planned_ai_calls %d", ErrPlanLimits, plannedAICalls, limits.MaxPlannedAICalls)
	}
	if limits.MaxTotalDuration > 0 && totalDuration > limits.MaxTotalDuration {
		return fmt.Errorf("%w: planned total duration %s exceeds max_total_duration %s", ErrPlanLimits, totalDuration, limits.MaxTotalDuration)
	}

	// Validação de referências e detecção de ciclos + profundidade máxima do DAG.
	for _, st := range p.Subtasks {
		for _, dep := range st.Dependencies {
			if dep == st.ID {
				return fmt.Errorf("%w: subtask %q depends on itself", ErrPlanCycle, st.ID)
			}
			if _, ok := byID[dep]; !ok {
				return fmt.Errorf("%w: subtask %q depends on missing subtask %q", ErrInvalidPlan, st.ID, dep)
			}
		}
	}

	depth, err := computeDAGDepthAndCheckCycles(byID)
	if err != nil {
		return err
	}
	if limits.MaxDAGDepth > 0 && depth > limits.MaxDAGDepth {
		return fmt.Errorf("%w: DAG depth %d exceeds max_dag_depth %d", ErrPlanLimits, depth, limits.MaxDAGDepth)
	}

	return nil
}

func validateSubtaskScopes(subtaskID string, scopes []string, proj project.Project) error {
	for _, sc := range scopes {
		clean := filepath.ToSlash(strings.TrimSpace(sc))
		if clean == "" {
			continue
		}
		if strings.HasPrefix(clean, "/") || strings.Contains(clean, "..") {
			return fmt.Errorf("%w: subtask %q scope %q contains forbidden traversal", ErrPlanPolicyDenied, subtaskID, sc)
		}
		for _, prot := range proj.ProtectedScopes {
			pClean := filepath.ToSlash(strings.TrimSpace(prot))
			if pClean != "" && scopeMatchesPrefix(clean, pClean) {
				return fmt.Errorf("%w: subtask %q scope %q touches protected scope %q", ErrPlanPolicyDenied, subtaskID, sc, prot)
			}
		}
		if len(proj.AllowedScopes) > 0 {
			ok := false
			for _, allow := range proj.AllowedScopes {
				aClean := filepath.ToSlash(strings.TrimSpace(allow))
				if aClean != "" && scopeMatchesPrefix(clean, aClean) {
					ok = true
					break
				}
			}
			if !ok {
				return fmt.Errorf("%w: subtask %q scope %q is outside project allowed_scopes %v", ErrPlanPolicyDenied, subtaskID, sc, proj.AllowedScopes)
			}
		}
	}
	return nil
}

func scopeMatchesPrefix(path, prefix string) bool {
	if path == prefix {
		return true
	}
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return strings.HasPrefix(path, prefix+"/")
}

func computeDAGDepthAndCheckCycles(byID map[string]Subtask) (int, error) {
	// 0 = unvisited, 1 = visiting, 2 = visited
	color := make(map[string]int, len(byID))
	memoDepth := make(map[string]int, len(byID))

	var dfs func(id string) (int, error)
	dfs = func(id string) (int, error) {
		if color[id] == 1 {
			return 0, fmt.Errorf("%w: involving subtask %q", ErrPlanCycle, id)
		}
		if color[id] == 2 {
			return memoDepth[id], nil
		}
		color[id] = 1
		maxParent := 0
		for _, dep := range byID[id].Dependencies {
			d, err := dfs(dep)
			if err != nil {
				return 0, err
			}
			if d > maxParent {
				maxParent = d
			}
		}
		color[id] = 2
		memoDepth[id] = maxParent + 1
		return memoDepth[id], nil
	}

	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	maxDepth := 0
	for _, id := range ids {
		d, err := dfs(id)
		if err != nil {
			return 0, err
		}
		if d > maxDepth {
			maxDepth = d
		}
	}
	return maxDepth, nil
}

// TopologicalOrder retorna as subtarefas em ordem topológica determinística respeitando dependências e prioridades.
func TopologicalOrder(subtasks []Subtask) ([]Subtask, error) {
	byID := make(map[string]Subtask, len(subtasks))
	inDeg := make(map[string]int, len(subtasks))
	dependents := make(map[string][]string, len(subtasks))
	for _, st := range subtasks {
		byID[st.ID] = st
		inDeg[st.ID] = len(st.Dependencies)
		for _, dep := range st.Dependencies {
			dependents[dep] = append(dependents[dep], st.ID)
		}
	}

	var ready []string
	for id, deg := range inDeg {
		if deg == 0 {
			ready = append(ready, id)
		}
	}
	sortReady := func() {
		sort.Slice(ready, func(i, j int) bool {
			a, b := byID[ready[i]], byID[ready[j]]
			if a.Priority != b.Priority {
				return a.Priority > b.Priority
			}
			return a.ID < b.ID
		})
	}
	sortReady()

	var ordered []Subtask
	for len(ready) > 0 {
		curr := ready[0]
		ready = ready[1:]
		ordered = append(ordered, byID[curr])
		for _, nxt := range dependents[curr] {
			inDeg[nxt]--
			if inDeg[nxt] == 0 {
				ready = append(ready, nxt)
			}
		}
		sortReady()
	}
	if len(ordered) != len(subtasks) {
		return nil, ErrPlanCycle
	}
	return ordered, nil
}

// DeduplicateSubtasks elimina subtarefas equivalentes (mesma ferramenta+entrada+escopo ou
// mesmo objetivo+escopo+perfil+NeedsAI), preservando dependências no DAG.
func DeduplicateSubtasks(subtasks []Subtask) ([]Subtask, int) {
	seenKey := make(map[string]string) // signature -> canonical subtask ID
	remap := make(map[string]string)   // duplicate ID -> canonical ID
	var out []Subtask
	removed := 0

	for _, st := range subtasks {
		sig := subtaskSignature(st)
		if canonicalID, exists := seenKey[sig]; exists {
			remap[st.ID] = canonicalID
			removed++
			continue
		}
		seenKey[sig] = st.ID
		out = append(out, st)
	}
	if removed == 0 {
		return out, 0
	}
	// Remapeia dependências duplicadas sem introduzir auto-dependências nem duplicatas.
	for i := range out {
		var newDeps []string
		seenDep := make(map[string]bool)
		for _, dep := range out[i].Dependencies {
			if target, ok := remap[dep]; ok {
				dep = target
			}
			if dep == out[i].ID || seenDep[dep] {
				continue
			}
			seenDep[dep] = true
			newDeps = append(newDeps, dep)
		}
		out[i].Dependencies = newDeps
	}
	return out, removed
}

func subtaskSignature(st Subtask) string {
	scopes := append([]string(nil), st.Scope...)
	sort.Strings(scopes)
	if !st.NeedsAI {
		inRaw, _ := json.Marshal(st.ToolInput)
		return fmt.Sprintf("det|%s|%s|%s", st.ToolID, string(inRaw), strings.Join(scopes, ","))
	}
	return fmt.Sprintf("ai|%s|%s|%v|%s|%d",
		strings.ToLower(strings.TrimSpace(st.Objective)),
		st.ValidationProfile,
		st.ModifiesCode,
		strings.Join(scopes, ","),
		st.AuthLevel,
	)
}

// GroupCompatibleAISubtasks agrupa subtarefas de IA estritamente compatíveis (mesmo perfil de validação,
// mesmo AuthLevel, mesmo ModifiesCode, mesmas dependências e sem dependência entre si) para economizar inferências,
// sem jamais misturar políticas incompatíveis ou enfraquecer escopo/validação.
func GroupCompatibleAISubtasks(subtasks []Subtask) ([]Subtask, int) {
	var out []Subtask
	groupIndex := make(map[string]int) // compat key -> index in out
	remap := make(map[string]string)
	mergedCount := 0

	for _, st := range subtasks {
		if !st.NeedsAI {
			out = append(out, st)
			continue
		}
		deps := append([]string(nil), st.Dependencies...)
		sort.Strings(deps)
		key := fmt.Sprintf("%s|N%d|%v|%s|%s", st.ValidationProfile, st.AuthLevel, st.ModifiesCode, st.Category, strings.Join(deps, ","))
		if idx, ok := groupIndex[key]; ok {
			// Funde escopo, objetivo e critérios de aceite preservando todas as restrições.
			target := &out[idx]
			target.Title = target.Title + " + " + st.Title
			target.Objective = target.Objective + "\n- " + st.Objective
			target.Scope = unionStrings(target.Scope, st.Scope)
			target.AcceptanceCriteria = unionStrings(target.AcceptanceCriteria, st.AcceptanceCriteria)
			target.ExpectedOutputs = unionStrings(target.ExpectedOutputs, st.ExpectedOutputs)
			if st.Priority > target.Priority {
				target.Priority = st.Priority
			}
			remap[st.ID] = target.ID
			mergedCount++
			continue
		}
		groupIndex[key] = len(out)
		out = append(out, st)
	}
	if mergedCount == 0 {
		return out, 0
	}
	for i := range out {
		var newDeps []string
		seen := make(map[string]bool)
		for _, dep := range out[i].Dependencies {
			if target, ok := remap[dep]; ok {
				dep = target
			}
			if dep == out[i].ID || seen[dep] {
				continue
			}
			seen[dep] = true
			newDeps = append(newDeps, dep)
		}
		out[i].Dependencies = newDeps
	}
	return out, mergedCount
}

func unionStrings(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	var out []string
	for _, s := range a {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range b {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
