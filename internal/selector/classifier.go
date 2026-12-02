// Package selector implementa classificação determinística de tarefas (T0-T4),
// perfis operacionais configuráveis e motor determinístico de seleção de modelos
// agnóstico de fornecedor.
package selector

import (
	"fmt"
	"path/filepath"
	"strings"

	"praxis/internal/task"
)

// TaskCategory classifica o nível de complexidade e criticidade observável de uma tarefa.
type TaskCategory string

const (
	CategoryT0 TaskCategory = "T0" // Execução inteiramente determinística (sem IA)
	CategoryT1 TaskCategory = "T1" // Documentação, formatação e alterações simples
	CategoryT2 TaskCategory = "T2" // Implementação intermediária e correções localizadas
	CategoryT3 TaskCategory = "T3" // Arquitetura, integração complexa e investigação difícil
	CategoryT4 TaskCategory = "T4" // Segurança, alterações críticas e problemas especializados
)

// ParseTaskCategory valida e normaliza uma categoria de tarefa T0..T4.
func ParseTaskCategory(raw string) (TaskCategory, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "T0":
		return CategoryT0, nil
	case "T1":
		return CategoryT1, nil
	case "T2":
		return CategoryT2, nil
	case "T3":
		return CategoryT3, nil
	case "T4":
		return CategoryT4, nil
	default:
		return "", fmt.Errorf("invalid task category %q (expected T0..T4)", raw)
	}
}

// TaskClassificationInput reúne exclusivamente sinais observáveis para classificação determinística.
type TaskClassificationInput struct {
	TaskKind          task.Kind    `json:"task_kind"`
	Title             string       `json:"title,omitempty"`
	Objective         string       `json:"objective,omitempty"`
	Scope             []string     `json:"scope,omitempty"`
	ProtectedScopes   []string     `json:"protected_scopes,omitempty"`
	RelevantFileCount int          `json:"relevant_file_count,omitempty"`
	ContextBytes      int          `json:"context_bytes,omitempty"`
	DependencyCount   int          `json:"dependency_count,omitempty"`
	Languages         []string     `json:"languages,omitempty"`
	ValidationProfile string       `json:"validation_profile,omitempty"`
	RiskLevel         string       `json:"risk_level,omitempty"` // low|medium|high|critical
	PreviousAttempts  int          `json:"previous_attempts,omitempty"`
	UserOverride      TaskCategory `json:"user_override,omitempty"`
}

// TaskClassification expressa o resultado determinístico, explicável e auditável da classificação.
type TaskClassification struct {
	Category           TaskCategory `json:"category"`
	NeedsAI            bool         `json:"needs_ai"`
	OverrideApplied    bool         `json:"override_applied,omitempty"`
	Uncertain          bool         `json:"uncertain,omitempty"`
	UncertaintyReasons []string     `json:"uncertainty_reasons,omitempty"`
	Reasons            []string     `json:"reasons"`
}

var (
	securityKeywords = []string{
		"security", "segurança", "authz", "authorization", "autorização",
		"financial", "financeir", "sandbox", "isolation", "isolamento",
		"selfguard", "credential", "credencial", "secret", "segredo",
		"privilege", "permission", "permissão", "promotion", "promoção",
		"crypto", "hmac", "fail-closed", "bypass",
	}
	complexKeywords = []string{
		"architecture", "arquitetura", "refactor", "refator",
		"migration", "migração", "concurrency", "concorrência", "race",
		"distributed", "scheduler", "agendador", "protocol", "protocolo",
		"orchestrat", "orquestr", "investigat", "diagnóstic", "deadlock",
		"integration", "integração",
	}
	simpleDocKeywords = []string{
		"readme", "changelog", "document", "doc ", "docs", "markdown",
		"typo", "format", "comentário", "comment",
	}
)

// ClassifyTask classifica deterministicamente uma tarefa em T0..T4 sem jamais tratar
// quantidade de arquivos ou tamanho de contexto como medida suficiente isolada de complexidade.
func ClassifyTask(in TaskClassificationInput) TaskClassification {
	// 1. Tarefas determinísticas são sempre T0 e nunca selecionam modelos de IA.
	if in.TaskKind == task.KindDeterministic {
		return TaskClassification{
			Category: CategoryT0,
			NeedsAI:  false,
			Reasons:  []string{"task kind is deterministic: executes conventional Go tools without AI"},
		}
	}

	// 2. Override explícito do operador/usuário.
	if in.UserOverride != "" {
		if cat, err := ParseTaskCategory(string(in.UserOverride)); err == nil {
			return TaskClassification{
				Category:        cat,
				NeedsAI:         cat != CategoryT0,
				OverrideApplied: true,
				Reasons:         []string{fmt.Sprintf("explicit user override applied (%s)", cat)},
			}
		}
	}

	combinedText := strings.ToLower(strings.TrimSpace(in.Title + " " + in.Objective))
	risk := strings.ToLower(strings.TrimSpace(in.RiskLevel))
	profile := strings.ToLower(strings.TrimSpace(in.ValidationProfile))

	var reasons []string
	var uncertainty []string

	// Verifica se o escopo é exclusivamente documental (Markdown / docs/).
	docOnlyScope := len(in.Scope) > 0
	touchesSecurityPath := false
	for _, s := range in.Scope {
		norm := strings.ToLower(filepath.ToSlash(strings.TrimSpace(s)))
		if norm == "" {
			continue
		}
		if !strings.HasPrefix(norm, "docs/") && !strings.HasSuffix(norm, ".md") {
			docOnlyScope = false
		}
		for _, secDir := range []string{"authz", "selfguard", "isolation", "security", "safety", "promote"} {
			if strings.Contains(norm, secDir) {
				touchesSecurityPath = true
			}
		}
	}

	hasSecuritySignal := risk == "critical" || touchesSecurityPath || containsAny(combinedText, securityKeywords)
	hasComplexSignal := risk == "high" || containsAny(combinedText, complexKeywords) ||
		in.PreviousAttempts >= 2 || len(in.Languages) >= 3 || (in.DependencyCount >= 2 && len(in.Scope) >= 3)
	hasDocSignal := profile == "documentation" || docOnlyScope || containsAny(combinedText, simpleDocKeywords)

	// Verifica ausência de sinais suficientes (classificação incerta).
	if combinedText == "" && profile == "" && len(in.Scope) == 0 && risk == "" {
		uncertainty = append(uncertainty, "insufficient observable signals (empty title, objective, scope, and validation profile)")
	}
	if in.RelevantFileCount > 0 || in.ContextBytes > 0 {
		// Apenas registro informativo: nunca determina complexidade sozinho.
		reasons = append(reasons, fmt.Sprintf("observable context footprint: files=%d bytes=%d (non-sufficient alone)", in.RelevantFileCount, in.ContextBytes))
	}

	var cat TaskCategory
	switch {
	case hasSecuritySignal:
		cat = CategoryT4
		if risk == "critical" {
			reasons = append(reasons, "risk level is critical")
		}
		if touchesSecurityPath {
			reasons = append(reasons, "scope touches security-sensitive path")
		}
		if containsAny(combinedText, securityKeywords) {
			reasons = append(reasons, "objective/title references security, authorization, or financial control")
		}
		if profile == "documentation" && docOnlyScope {
			uncertainty = append(uncertainty, "security-related keywords appear in a documentation-only scope")
		}

	case hasComplexSignal:
		cat = CategoryT3
		if risk == "high" {
			reasons = append(reasons, "risk level is high")
		}
		if containsAny(combinedText, complexKeywords) {
			reasons = append(reasons, "objective/title indicates architecture, integration, or complex investigation")
		}
		if in.PreviousAttempts >= 2 {
			reasons = append(reasons, fmt.Sprintf("task has %d previous attempts indicating elevated difficulty", in.PreviousAttempts))
		}
		if len(in.Languages) >= 3 {
			reasons = append(reasons, fmt.Sprintf("multi-language scope (%d languages)", len(in.Languages)))
		}
		if in.DependencyCount >= 2 && len(in.Scope) >= 3 {
			reasons = append(reasons, fmt.Sprintf("multiple dependencies (%d) across %d scope entries", in.DependencyCount, len(in.Scope)))
		}
		if profile == "documentation" && docOnlyScope {
			// Documentação arquitetural de sistemas complexos pode ser T1 ou T3; registrar incerteza.
			uncertainty = append(uncertainty, "documentation-only scope combined with architectural complexity signals")
		}

	case hasDocSignal && (profile == "documentation" || docOnlyScope):
		cat = CategoryT1
		if profile == "documentation" {
			reasons = append(reasons, "validation profile is documentation")
		}
		if docOnlyScope {
			reasons = append(reasons, "authorized scope is restricted to documentation/Markdown files")
		}

	default:
		cat = CategoryT2
		if profile != "" {
			reasons = append(reasons, fmt.Sprintf("localized code implementation under validation profile %q", profile))
		} else {
			reasons = append(reasons, "default intermediate implementation category (T2)")
			if len(in.Scope) == 0 {
				uncertainty = append(uncertainty, "no explicit scope or validation profile provided")
			}
		}
	}

	return TaskClassification{
		Category:           cat,
		NeedsAI:            cat != CategoryT0,
		Uncertain:          len(uncertainty) > 0,
		UncertaintyReasons: uncertainty,
		Reasons:            reasons,
	}
}

func containsAny(text string, needles []string) bool {
	for _, n := range needles {
		if strings.Contains(text, n) {
			return true
		}
	}
	return false
}
