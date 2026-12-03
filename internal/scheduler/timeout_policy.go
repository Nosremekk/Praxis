package scheduler

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"praxis/internal/selector"
)

var (
	// ErrInvalidTimeoutPolicy indica solicitação de timeout inválida (<= 0 ou acima do máximo configurável).
	ErrInvalidTimeoutPolicy = errors.New("invalid timeout policy")
	// ErrDeadlineIncompatible indica que o orçamento temporal da tarefa excede a janela ou concessão.
	ErrDeadlineIncompatible = errors.New("execution deadline incompatible with operational limits")
)

const (
	DefaultStartupTimeout         = 30 * time.Second
	DefaultShutdownCleanupTimeout = 15 * time.Second
	DefaultDocValidationTimeout   = 2 * time.Minute
	DefaultCodeValidationTimeout  = 5 * time.Minute
	DefaultToolTimeout            = 60 * time.Second
	MaxToolTimeout                = 15 * time.Minute
)

// CategoryTimeoutBounds define padrão e teto configurável por categoria T0-T4.
// Os valores são limites máximos de execução, nunca tempos mínimos ou metas de duração.
type CategoryTimeoutBounds struct {
	Category selector.TaskCategory `json:"category"`
	Default  time.Duration         `json:"default"`
	Max      time.Duration         `json:"max"`
}

// TimeoutBoundsForCategory retorna a política inicial de timeouts por categoria.
func TimeoutBoundsForCategory(cat selector.TaskCategory) CategoryTimeoutBounds {
	switch cat {
	case selector.CategoryT0:
		return CategoryTimeoutBounds{Category: cat, Default: DefaultToolTimeout, Max: MaxToolTimeout}
	case selector.CategoryT1:
		return CategoryTimeoutBounds{Category: cat, Default: 10 * time.Minute, Max: 30 * time.Minute}
	case selector.CategoryT2:
		return CategoryTimeoutBounds{Category: cat, Default: 20 * time.Minute, Max: 60 * time.Minute}
	case selector.CategoryT3:
		return CategoryTimeoutBounds{Category: cat, Default: 40 * time.Minute, Max: 120 * time.Minute}
	case selector.CategoryT4:
		return CategoryTimeoutBounds{Category: cat, Default: 60 * time.Minute, Max: 180 * time.Minute}
	default:
		return CategoryTimeoutBounds{Category: selector.CategoryT1, Default: 10 * time.Minute, Max: 30 * time.Minute}
	}
}

// TimeoutResolutionInput representa a precedência explícita:
// task_override > plan_override > project_override > global_category_default.
type TimeoutResolutionInput struct {
	Category        selector.TaskCategory
	ToolDefault     time.Duration // usado apenas para T0
	ProjectOverride time.Duration
	PlanOverride    time.Duration
	TaskOverride    time.Duration
}

// ResolvedTimeout preserva o resultado determinístico e auditável da resolução de timeout.
type ResolvedTimeout struct {
	Category  selector.TaskCategory `json:"category"`
	Requested time.Duration         `json:"requested"`
	Effective time.Duration         `json:"effective"`
	Source    string                `json:"source"` // task_override | plan_override | project_override | category_default | tool_default
	MaxLimit  time.Duration         `json:"max_limit"`
}

// ResolveTaskTimeout aplica precedência determinística e valida fail-closed contra
// execução ilimitada ou overrides acima do máximo configurável da categoria.
func ResolveTaskTimeout(in TimeoutResolutionInput) (ResolvedTimeout, error) {
	bounds := TimeoutBoundsForCategory(in.Category)
	if in.Category == selector.CategoryT0 && in.ToolDefault > 0 {
		bounds.Default = in.ToolDefault
	}

	if in.TaskOverride < 0 || in.PlanOverride < 0 || in.ProjectOverride < 0 {
		return ResolvedTimeout{}, fmt.Errorf("%w: negative timeout override is forbidden", ErrInvalidTimeoutPolicy)
	}

	var requested time.Duration
	source := "category_default"
	if in.Category == selector.CategoryT0 {
		source = "tool_default"
	}

	switch {
	case in.TaskOverride > 0:
		requested = in.TaskOverride
		source = "task_override"
	case in.PlanOverride > 0:
		requested = in.PlanOverride
		source = "plan_override"
	case in.ProjectOverride > 0:
		requested = in.ProjectOverride
		source = "project_override"
	default:
		requested = bounds.Default
	}

	if requested <= 0 {
		return ResolvedTimeout{}, fmt.Errorf("%w: timeout must be positive (unlimited execution is forbidden)", ErrInvalidTimeoutPolicy)
	}
	if requested > bounds.Max {
		return ResolvedTimeout{}, fmt.Errorf("%w: requested timeout %s (%s) exceeds max %s for category %s",
			ErrInvalidTimeoutPolicy, requested, source, bounds.Max, bounds.Category)
	}

	return ResolvedTimeout{
		Category:  bounds.Category,
		Requested: requested,
		Effective: requested,
		Source:    source,
		MaxLimit:  bounds.Max,
	}, nil
}

// ExecutionDeadlines separa explicitamente os orçamentos temporais de inicialização,
// implementação (provedor), validação independente, encerramento/limpeza e total operacional.
type ExecutionDeadlines struct {
	StartupTimeout         time.Duration `json:"startup_timeout"`
	ImplementationTimeout  time.Duration `json:"implementation_timeout"`
	ValidationTimeout      time.Duration `json:"validation_timeout"`
	ShutdownCleanupTimeout time.Duration `json:"shutdown_cleanup_timeout"`
	ExternalProcessTimeout time.Duration `json:"external_process_timeout"`
	TotalOperationalBudget time.Duration `json:"total_operational_budget"`
	EffectiveDeadline      time.Time     `json:"effective_deadline"`
}

// ComputeExecutionDeadlines deriva budgets separados a partir do timeout autorizado de implementação
// e do perfil de validação. O processo externo (container) recebe Startup + Implementation + Shutdown
// sem conceder tempo adicional ao --print-timeout do provedor.
func ComputeExecutionDeadlines(now time.Time, implTimeout time.Duration, validationProfile string) ExecutionDeadlines {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	startup := DefaultStartupTimeout
	shutdown := DefaultShutdownCleanupTimeout
	valTimeout := DefaultCodeValidationTimeout
	if strings.EqualFold(strings.TrimSpace(validationProfile), "documentation") {
		valTimeout = DefaultDocValidationTimeout
	}
	extTimeout := startup + implTimeout + shutdown
	total := extTimeout + valTimeout
	return ExecutionDeadlines{
		StartupTimeout:         startup,
		ImplementationTimeout:  implTimeout,
		ValidationTimeout:      valTimeout,
		ShutdownCleanupTimeout: shutdown,
		ExternalProcessTimeout: extTimeout,
		TotalOperationalBudget: total,
		EffectiveDeadline:      now.UTC().Add(total),
	}
}

// DeadlineCompatibilityReport registra a compatibilidade do orçamento temporal efetivo
// com a janela operacional, a concessão e eventual reclassificação de categoria.
type DeadlineCompatibilityReport struct {
	Compatible      bool          `json:"compatible"`
	WindowRemaining time.Duration `json:"window_remaining"`
	GrantRemaining  time.Duration `json:"grant_remaining"`
	GrantMaxDur     time.Duration `json:"grant_max_duration"`
	BlockingReasons []string      `json:"blocking_reasons,omitempty"`
}

// EvaluateDeadlineCompatibility verifica fail-closed se TotalOperationalBudget cabe na janela
// e na concessão SEM jamais reduzir silenciosamente o timeout solicitado.
func EvaluateDeadlineCompatibility(
	now time.Time,
	deadlines ExecutionDeadlines,
	winEval WindowEvaluation,
	grant *OperationalGrant,
	plannedCat selector.TaskCategory,
	effectiveCat selector.TaskCategory,
	hasExplicitOverride bool,
) DeadlineCompatibilityReport {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rep := DeadlineCompatibilityReport{
		Compatible:      true,
		WindowRemaining: winEval.Remaining,
	}

	if !winEval.Allowed {
		rep.Compatible = false
		rep.BlockingReasons = append(rep.BlockingReasons,
			fmt.Sprintf("janela operacional incompatível para deadline total %s: %s", deadlines.TotalOperationalBudget, winEval.Reason))
	} else if winEval.Remaining < deadlines.TotalOperationalBudget {
		rep.Compatible = false
		rep.BlockingReasons = append(rep.BlockingReasons,
			fmt.Sprintf("tempo restante da janela (%s) é insuficiente para o orçamento operacional total (%s); timeout não será reduzido silenciosamente",
				winEval.Remaining.Truncate(time.Second), deadlines.TotalOperationalBudget))
	}

	if grant != nil {
		rep.GrantMaxDur = grant.MaxDuration
		if !grant.ExpiresAt.IsZero() {
			rem := grant.ExpiresAt.Sub(now)
			if rem < 0 {
				rem = 0
			}
			rep.GrantRemaining = rem
			if rem < deadlines.TotalOperationalBudget {
				rep.Compatible = false
				rep.BlockingReasons = append(rep.BlockingReasons,
					fmt.Sprintf("tempo restante da concessão %q (%s) é insuficiente para o orçamento operacional total (%s)",
						grant.ID, rem.Truncate(time.Second), deadlines.TotalOperationalBudget))
			}
		}
		if grant.MaxDuration > 0 && grant.MaxDuration < deadlines.TotalOperationalBudget {
			rep.Compatible = false
			rep.BlockingReasons = append(rep.BlockingReasons,
				fmt.Sprintf("duração máxima da concessão %q (%s) é inferior ao orçamento operacional total (%s)",
					grant.ID, grant.MaxDuration, deadlines.TotalOperationalBudget))
		}
	}

	// Se houve reclassificação para categoria mais exigente e NÃO houve override explícito
	// do proprietário, verifica se a duração padrão da categoria efetiva excede a autorizada.
	if plannedCat != "" && effectiveCat != "" && plannedCat != effectiveCat && !hasExplicitOverride {
		effBounds := TimeoutBoundsForCategory(effectiveCat)
		if effBounds.Default > deadlines.ImplementationTimeout {
			rep.Compatible = false
			rep.BlockingReasons = append(rep.BlockingReasons,
				fmt.Sprintf("reclassificação %s->%s implica duração padrão %s acima do timeout autorizado %s; exija nova autorização ou timeout explícito do proprietário",
					plannedCat, effectiveCat, effBounds.Default, deadlines.ImplementationTimeout))
		}
	}

	return rep
}
