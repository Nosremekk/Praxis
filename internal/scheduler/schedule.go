package scheduler

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"praxis/internal/provider"
	"praxis/internal/selector"
)

// MaintenanceWindow define um intervalo recorrente de manutenção (ex.: backup da VPS) onde novas tarefas não iniciam.
type MaintenanceWindow struct {
	Start string `json:"start"` // "HH:MM"
	End   string `json:"end"`   // "HH:MM"
	Label string `json:"label,omitempty"`
}

// ResourceLimits define limites conservadores compatíveis com VPS Ubuntu 4 GB compartilhada (ex.: com Lectoria).
type ResourceLimits struct {
	MaxMemoryMB           int   `json:"max_memory_mb"`
	MaxCPUPercent         int   `json:"max_cpu_percent"`
	MaxProcesses          int   `json:"max_processes"`
	MaxEvidenceStorageMB  int64 `json:"max_evidence_storage_mb"`
	MinFreeDiskMB         int64 `json:"min_free_disk_mb"`
	ContainerLimitIsTotal bool  `json:"container_limit_is_total"` // sempre false: container != consumo total do host
}

// DefaultVPSResourceLimits retorna limites seguros para VPS compartilhada de 4 GB de RAM.
func DefaultVPSResourceLimits() ResourceLimits {
	return ResourceLimits{
		MaxMemoryMB:           1536,
		MaxCPUPercent:         75,
		MaxProcesses:          256,
		MaxEvidenceStorageMB:  512,
		MinFreeDiskMB:         1024,
		ContainerLimitIsTotal: false,
	}
}

// ScheduleConfig configura o agendador operacional integrado à fila persistente.
// Compatível diretamente com o JSON proposto pelo proprietário (23:00-07:00 America/Sao_Paulo, etc.).
type ScheduleConfig struct {
	Timezone                     string                      `json:"timezone"`
	WindowStart                  string                      `json:"window_start"`
	WindowEnd                    string                      `json:"window_end"`
	AllowedDays                  []string                    `json:"allowed_days,omitempty"` // ex.: ["Mon","Tue",...]; vazio = todos
	MaintenanceWindows           []MaintenanceWindow         `json:"maintenance_windows,omitempty"`
	MinimumQuotaRemainingPercent float64                     `json:"minimum_quota_remaining_percent"`
	MaxAICalls                   int                         `json:"max_ai_calls"`
	MaxTasks                     int                         `json:"max_tasks,omitempty"`
	MaxDuration                  time.Duration               `json:"max_duration,omitempty"`
	Concurrency                  int                         `json:"concurrency"`
	Profile                      selector.OperationalProfile `json:"profile"`
	PromotionPolicy              PromotionPolicy             `json:"promotion_policy"`
	PaidFallback                 bool                        `json:"paid_fallback"`      // sempre false
	AutomaticAIRetry             bool                        `json:"automatic_ai_retry"` // sempre false
	DeterministicRecovery        bool                        `json:"deterministic_recovery"`
	InFlightOnWindowEnd          string                      `json:"in_flight_on_window_end,omitempty"` // "finish_current_bounded_no_new_claims"
	MinQuotaPollInterval         time.Duration               `json:"min_quota_poll_interval,omitempty"`
	Resources                    ResourceLimits              `json:"resources,omitempty"`
	Paused                       bool                        `json:"paused,omitempty"`
	PauseReason                  string                      `json:"pause_reason,omitempty"`
	NextQuotaCheckAt             *time.Time                  `json:"next_quota_check_at,omitempty"`
}

// DefaultScheduleConfig retorna a configuração inicial conservadora (00:00-06:00, 20%, 5 chamadas).
func DefaultScheduleConfig() ScheduleConfig {
	return ScheduleConfig{
		Timezone:                     "America/Sao_Paulo",
		WindowStart:                  "00:00",
		WindowEnd:                    "06:00",
		MinimumQuotaRemainingPercent: 20,
		MaxAICalls:                   5,
		MaxTasks:                     20,
		MaxDuration:                  6 * time.Hour,
		Concurrency:                  1,
		Profile:                      selector.ProfileOvernight,
		PromotionPolicy:              PromotionHumanApprovalRequired,
		PaidFallback:                 false,
		AutomaticAIRetry:             false,
		DeterministicRecovery:        true,
		InFlightOnWindowEnd:          "finish_current_bounded_no_new_claims",
		MinQuotaPollInterval:         5 * time.Minute,
		Resources:                    DefaultVPSResourceLimits(),
	}
}

// Validate valida todas as restrições de segurança e consistência do agendador.
func (c ScheduleConfig) Validate() error {
	if strings.TrimSpace(c.Timezone) == "" {
		return fmt.Errorf("timezone is required")
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("invalid IANA timezone %q: %w", c.Timezone, err)
	}
	if _, err := parseHHMM(c.WindowStart); err != nil {
		return fmt.Errorf("invalid window_start %q: %w", c.WindowStart, err)
	}
	if _, err := parseHHMM(c.WindowEnd); err != nil {
		return fmt.Errorf("invalid window_end %q: %w", c.WindowEnd, err)
	}
	if c.PaidFallback {
		return fmt.Errorf("paid_fallback=true is strictly forbidden")
	}
	if c.AutomaticAIRetry {
		return fmt.Errorf("automatic_ai_retry=true is strictly forbidden")
	}
	if c.Concurrency != 1 {
		return fmt.Errorf("concurrency must be 1 for safe VPS operation (got %d)", c.Concurrency)
	}
	if c.MaxAICalls < 0 {
		return fmt.Errorf("max_ai_calls cannot be negative")
	}
	if c.MinimumQuotaRemainingPercent < 0 || c.MinimumQuotaRemainingPercent > 100 {
		return fmt.Errorf("minimum_quota_remaining_percent must be in [0..100]")
	}
	if _, err := ParsePromotionPolicy(string(c.PromotionPolicy)); err != nil {
		return err
	}
	if _, err := selector.ParseOperationalProfile(string(c.Profile)); err != nil {
		return err
	}
	return nil
}

// WindowEvaluation descreve se a janela operacional atual está aberta e quanto tempo resta.
type WindowEvaluation struct {
	Allowed        bool          `json:"allowed"`
	WindowKey      string        `json:"window_key"`
	LocalNow       time.Time     `json:"local_now"`
	Remaining      time.Duration `json:"remaining"`
	Reason         string        `json:"reason,omitempty"`
	InFlightPolicy string        `json:"in_flight_policy"`
}

// EvaluateWindow verifica se now está dentro da janela configurada (suportando cruzamento de meia-noite),
// respeitando dias permitidos, janelas de manutenção, estado de pausa e compatibilidade com taskTimeout.
func (c ScheduleConfig) EvaluateWindow(now time.Time, taskTimeout time.Duration) WindowEvaluation {
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return WindowEvaluation{Allowed: false, Reason: fmt.Sprintf("invalid timezone %q: %v", c.Timezone, err)}
	}
	localNow := now.In(loc)
	policy := c.InFlightOnWindowEnd
	if policy == "" {
		policy = "finish_current_bounded_no_new_claims"
	}
	eval := WindowEvaluation{
		LocalNow:       localNow,
		InFlightPolicy: policy,
	}

	if c.Paused {
		eval.Reason = "schedule_paused: " + c.PauseReason
		return eval
	}

	if len(c.AllowedDays) > 0 {
		today := localNow.Weekday().String()[:3]
		allowed := false
		for _, d := range c.AllowedDays {
			if strings.EqualFold(strings.TrimSpace(d), today) || strings.EqualFold(strings.TrimSpace(d), localNow.Weekday().String()) {
				allowed = true
				break
			}
		}
		if !allowed {
			eval.Reason = fmt.Sprintf("weekday %s not in allowed_days", today)
			return eval
		}
	}

	startMin, err1 := parseHHMM(c.WindowStart)
	endMin, err2 := parseHHMM(c.WindowEnd)
	if err1 != nil || err2 != nil {
		eval.Reason = "invalid window start/end"
		return eval
	}

	curMin := localNow.Hour()*60 + localNow.Minute()
	curSec := localNow.Second()

	var windowEndTime time.Time
	var windowDate time.Time
	inWindow := false

	if startMin == endMin {
		inWindow = true
		windowDate = localNow
		windowEndTime = localNow.Add(24 * time.Hour)
	} else if startMin < endMin {
		// Janela no mesmo dia (ex.: 00:00 -> 06:00)
		if curMin >= startMin && curMin < endMin {
			inWindow = true
			windowDate = localNow
			windowEndTime = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), endMin/60, endMin%60, 0, 0, loc)
		}
	} else {
		// Janela atravessando a meia-noite (ex.: 23:00 -> 07:00)
		if curMin >= startMin {
			inWindow = true
			windowDate = localNow
			nextDay := localNow.AddDate(0, 0, 1)
			windowEndTime = time.Date(nextDay.Year(), nextDay.Month(), nextDay.Day(), endMin/60, endMin%60, 0, 0, loc)
		} else if curMin < endMin {
			inWindow = true
			windowDate = localNow.AddDate(0, 0, -1)
			windowEndTime = time.Date(localNow.Year(), localNow.Month(), localNow.Day(), endMin/60, endMin%60, 0, 0, loc)
		}
	}

	if !inWindow {
		eval.Reason = fmt.Sprintf("outside operational window (%s-%s %s; now=%02d:%02d)",
			c.WindowStart, c.WindowEnd, c.Timezone, localNow.Hour(), localNow.Minute())
		return eval
	}

	eval.WindowKey = fmt.Sprintf("%s_%s-%s", windowDate.Format("2006-01-02"), c.WindowStart, c.WindowEnd)
	eval.Remaining = windowEndTime.Sub(localNow)
	_ = curSec

	// Verifica janelas de manutenção.
	for _, mw := range c.MaintenanceWindows {
		ms, e1 := parseHHMM(mw.Start)
		me, e2 := parseHHMM(mw.End)
		if e1 != nil || e2 != nil {
			continue
		}
		if (ms < me && curMin >= ms && curMin < me) || (ms > me && (curMin >= ms || curMin < me)) {
			eval.Reason = fmt.Sprintf("maintenance_window_active (%s %s-%s)", mw.Label, mw.Start, mw.End)
			return eval
		}
	}

	// Não inicia tarefa se a janela restante for menor que o limite de execução da tarefa.
	if taskTimeout > 0 && eval.Remaining < taskTimeout {
		eval.Reason = fmt.Sprintf("remaining window %s is shorter than task timeout %s", eval.Remaining.Round(time.Second), taskTimeout)
		return eval
	}

	eval.Allowed = true
	return eval
}

func parseHHMM(s string) (int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("expected HH:MM")
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("invalid hour")
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid minute")
	}
	return h*60 + m, nil
}

// QuotaGateResult consolida a verificação determinística de cotas antes de uma chamada real.
type QuotaGateResult struct {
	Allowed          bool       `json:"allowed"`
	QuotaGroup       string     `json:"quota_group"`
	MinObservedPct   *float64   `json:"min_observed_pct,omitempty"`
	ReservePct       float64    `json:"reserve_pct"`
	SuspendGroup     bool       `json:"suspend_group,omitempty"`
	NextCheckAfterAt *time.Time `json:"next_check_after_at,omitempty"`
	Reason           string     `json:"reason,omitempty"`
}

// EvaluateQuotaGate verifica validade, atualização, janelas ativas do grupo compartilhado
// e reserva mínima percentual. Nunca presume renovação só porque reset_at passou:
// exige observação posterior válida confirmando disponibilidade.
func EvaluateQuotaGate(
	now time.Time,
	quotaGroup string,
	observations []provider.QuotaBucketObservation,
	maxAge time.Duration,
	minReservePct float64,
	minPollInterval time.Duration,
) QuotaGateResult {
	res := QuotaGateResult{
		QuotaGroup: quotaGroup,
		ReservePct: minReservePct,
	}
	if maxAge <= 0 {
		maxAge = 15 * time.Minute
	}
	if minPollInterval <= 0 {
		minPollInterval = 5 * time.Minute
	}

	var groupObs []provider.QuotaBucketObservation
	for _, o := range observations {
		if o.QuotaGroup == quotaGroup {
			groupObs = append(groupObs, o)
		}
	}
	if len(groupObs) == 0 {
		res.Reason = fmt.Sprintf("quota_observation_missing for group %q", quotaGroup)
		return res
	}

	var minPct *float64
	var earliestReset *time.Time
	for _, o := range groupObs {
		if o.Validity == provider.QuotaValidityIncompatible {
			res.Reason = fmt.Sprintf("quota_incompatible for group %q", quotaGroup)
			return res
		}
		// Mesmo que o horário de reset previsto já tenha passado, a observação antiga continua
		// insuficiente/obsoleta até que uma NOVA observação confirme a renovação!
		if o.ResetAt != nil && now.After(*o.ResetAt) && o.ObservedAt.Before(*o.ResetAt) {
			next := now.Add(minPollInterval)
			res.NextCheckAfterAt = &next
			res.Reason = fmt.Sprintf("quota_reset_unconfirmed: reset_at %s passed, awaiting fresh quota observation", o.ResetAt.UTC().Format(time.RFC3339))
			return res
		}
		if o.IsStale(now, maxAge) {
			next := now.Add(minPollInterval)
			res.NextCheckAfterAt = &next
			res.Reason = fmt.Sprintf("quota_stale for group %q (observed_at=%s)", quotaGroup, o.ObservedAt.UTC().Format(time.RFC3339))
			return res
		}
		if o.Disabled {
			continue
		}
		if o.RemainingPercent == nil {
			res.Reason = fmt.Sprintf("quota_remaining_unknown for group %q window %q", quotaGroup, o.Window)
			return res
		}
		pct := *o.RemainingPercent
		if minPct == nil || pct < *minPct {
			v := pct
			minPct = &v
		}
		if o.ResetAt != nil && (earliestReset == nil || o.ResetAt.Before(*earliestReset)) {
			t := o.ResetAt.UTC()
			earliestReset = &t
		}
	}

	res.MinObservedPct = minPct
	if minPct == nil {
		res.Reason = fmt.Sprintf("no active quota buckets for group %q", quotaGroup)
		return res
	}
	if *minPct <= 0 {
		res.SuspendGroup = true
		if earliestReset != nil {
			next := earliestReset.Add(minPollInterval)
			res.NextCheckAfterAt = &next
		}
		res.Reason = fmt.Sprintf("quota_exhausted for group %q (remaining=%.1f%%)", quotaGroup, *minPct)
		return res
	}
	if *minPct < minReservePct {
		res.SuspendGroup = true
		if earliestReset != nil {
			next := earliestReset.Add(minPollInterval)
			res.NextCheckAfterAt = &next
		}
		res.Reason = fmt.Sprintf("quota_below_reserve for group %q (remaining=%.1f%% < reserve=%.1f%%)", quotaGroup, *minPct, minReservePct)
		return res
	}

	res.Allowed = true
	return res
}
