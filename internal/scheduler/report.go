package scheduler

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// DailyReport consolida todos os resultados factuais de uma janela operacional,
// sem inventar economia de tokens ou custos financeiros.
type DailyReport struct {
	ReportID               string            `json:"report_id"`
	WindowKey              string            `json:"window_key"`
	GeneratedAt            time.Time         `json:"generated_at"`
	TasksPlanned           int               `json:"tasks_planned"`
	TasksExecuted          int               `json:"tasks_executed"`
	DeterministicTasks     int               `json:"deterministic_tasks"`
	RealAICalls            int               `json:"real_ai_calls"`
	SimulatedAICalls       int               `json:"simulated_ai_calls"`
	UncertainAICalls       int               `json:"uncertain_ai_calls"`
	RequestedModels        []string          `json:"requested_models,omitempty"`
	ObservedModels         []string          `json:"observed_models,omitempty"`
	ReportedInputTokens    int               `json:"reported_input_tokens"`
	ReportedOutputTokens   int               `json:"reported_output_tokens"`
	ReportedThinkingTokens int               `json:"reported_thinking_tokens"`
	ReportedTotalTokens    int               `json:"reported_total_tokens"`
	ProviderCacheRead      int               `json:"provider_cache_read_tokens"`
	LocalToolCacheHits     int               `json:"local_tool_cache_hits"`
	LocalToolCacheMisses   int               `json:"local_tool_cache_misses"`
	TotalDuration          string            `json:"total_duration"`
	QuotaBefore            map[string]string `json:"quota_before,omitempty"`
	QuotaAfter             map[string]string `json:"quota_after,omitempty"`
	CandidatesApproved     int               `json:"candidates_approved"`
	CandidatesRejected     int               `json:"candidates_rejected"`
	IntegratedCommits      []string          `json:"integrated_commits,omitempty"`
	PendingApprovals       []string          `json:"pending_approvals,omitempty"`
	Failures               []string          `json:"failures,omitempty"`
	InterruptionReasons    []string          `json:"interruption_reasons,omitempty"`
	NextActions            []string          `json:"next_actions,omitempty"`
	MethodologicalNote     string            `json:"methodological_note"`
}

// RenderDailyReport formata o relatório matinal em text, markdown ou json.
func RenderDailyReport(rep DailyReport, format string) (string, error) {
	if rep.MethodologicalNote == "" {
		rep.MethodologicalNote = "Reported tokens and provider cache reads are raw provider measurements (not cost or quota savings estimates). Simulated executions are explicitly separated from real inferences."
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json":
		raw, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return "", err
		}
		return string(raw) + "\n", nil

	case "markdown", "md":
		var b strings.Builder
		fmt.Fprintf(&b, "# Praxis — Relatório Operacional (%s)\n\n", rep.WindowKey)
		fmt.Fprintf(&b, "- **Report ID:** `%s`\n", rep.ReportID)
		fmt.Fprintf(&b, "- **Gerado em:** `%s`\n", rep.GeneratedAt.UTC().Format(time.RFC3339))
		fmt.Fprintf(&b, "- **Duração total:** `%s`\n\n", rep.TotalDuration)
		b.WriteString("## Resumo de Execução\n")
		fmt.Fprintf(&b, "- Tarefas planejadas: **%d** | Executadas: **%d** | Determinísticas: **%d**\n", rep.TasksPlanned, rep.TasksExecuted, rep.DeterministicTasks)
		fmt.Fprintf(&b, "- Chamadas de IA — Reais: **%d** | Simuladas: **%d** | Consumo incerto: **%d**\n", rep.RealAICalls, rep.SimulatedAICalls, rep.UncertainAICalls)
		fmt.Fprintf(&b, "- Modelos solicitados: %v | Observados: %v\n", rep.RequestedModels, rep.ObservedModels)
		fmt.Fprintf(&b, "- Tokens reportados (brutos): total=%d (in=%d, out=%d, thinking=%d) | Provider cache read: %d\n",
			rep.ReportedTotalTokens, rep.ReportedInputTokens, rep.ReportedOutputTokens, rep.ReportedThinkingTokens, rep.ProviderCacheRead)
		fmt.Fprintf(&b, "- Cache determinístico local: hits=%d, misses=%d\n\n", rep.LocalToolCacheHits, rep.LocalToolCacheMisses)
		b.WriteString("## Resultados e Promoções\n")
		fmt.Fprintf(&b, "- Candidatos aprovados tecnicamente: **%d** | Rejeitados: **%d**\n", rep.CandidatesApproved, rep.CandidatesRejected)
		fmt.Fprintf(&b, "- Commits integrados localmente: %v\n", rep.IntegratedCommits)
		fmt.Fprintf(&b, "- Aprovações humanas pendentes: %v\n", rep.PendingApprovals)
		if len(rep.Failures) > 0 {
			b.WriteString("\n## Falhas\n")
			for _, f := range rep.Failures {
				fmt.Fprintf(&b, "- %s\n", f)
			}
		}
		if len(rep.InterruptionReasons) > 0 {
			b.WriteString("\n## Motivos de Interrupção\n")
			for _, r := range rep.InterruptionReasons {
				fmt.Fprintf(&b, "- %s\n", r)
			}
		}
		if len(rep.NextActions) > 0 {
			b.WriteString("\n## Próximas Ações\n")
			for _, a := range rep.NextActions {
				fmt.Fprintf(&b, "- %s\n", a)
			}
		}
		fmt.Fprintf(&b, "\n> %s\n", rep.MethodologicalNote)
		return b.String(), nil

	default: // text
		var b strings.Builder
		fmt.Fprintf(&b, "Praxis Daily Report [%s] (%s)\n", rep.WindowKey, rep.ReportID)
		fmt.Fprintf(&b, "  tasks: planned=%d executed=%d deterministic=%d | ai_calls: real=%d simulated=%d uncertain=%d\n",
			rep.TasksPlanned, rep.TasksExecuted, rep.DeterministicTasks, rep.RealAICalls, rep.SimulatedAICalls, rep.UncertainAICalls)
		fmt.Fprintf(&b, "  candidates: approved=%d rejected=%d | integrated_commits=%d | pending_approvals=%d\n",
			rep.CandidatesApproved, rep.CandidatesRejected, len(rep.IntegratedCommits), len(rep.PendingApprovals))
		fmt.Fprintf(&b, "  tokens(raw): total=%d cache_read=%d | local_cache: hits=%d misses=%d | duration=%s\n",
			rep.ReportedTotalTokens, rep.ProviderCacheRead, rep.LocalToolCacheHits, rep.LocalToolCacheMisses, rep.TotalDuration)
		if len(rep.InterruptionReasons) > 0 {
			fmt.Fprintf(&b, "  interruptions: %s\n", strings.Join(rep.InterruptionReasons, "; "))
		}
		if len(rep.NextActions) > 0 {
			fmt.Fprintf(&b, "  next_actions: %s\n", strings.Join(rep.NextActions, "; "))
		}
		return b.String(), nil
	}
}
