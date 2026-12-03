package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"praxis/internal/authz"
	"praxis/internal/config"
	"praxis/internal/isolation"
	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/selector"
	"praxis/internal/selfcycle"
	"praxis/internal/storage"
	"praxis/internal/task"
	"praxis/internal/tools"
	"praxis/internal/validator"
)

// QueueStatusReport consolida o estado observável da fila persistente.
type QueueStatusReport struct {
	DBPath           string         `json:"db_path"`
	TotalTasks       int            `json:"total_tasks"`
	CountsByState    map[string]int `json:"counts_by_state"`
	RunningTaskID    string         `json:"running_task_id,omitempty"`
	NextEligibleID   string         `json:"next_eligible_id,omitempty"`
	RecoveredOnCheck []string       `json:"recovered_on_check,omitempty"`
	CheckedAt        time.Time      `json:"checked_at"`
}

// QueueProviderTelemetry consolida telemetria sanitizada da execução real do fornecedor,
// distinguindo explicitamente campos desconhecidos/não observados de zeros reais.
type QueueProviderTelemetry struct {
	ProviderID               string `json:"provider_id"`
	ProviderVersion          string `json:"provider_version,omitempty"`
	ProviderStatus           string `json:"provider_status"`
	ExitCode                 *int   `json:"exit_code,omitempty"`
	RequestedModel           string `json:"requested_model,omitempty"`
	ObservedModel            string `json:"observed_model"`
	IdentityConfirmed        bool   `json:"identity_confirmed"`
	ProviderDurationMS       int64  `json:"provider_duration_ms"`
	TokensObserved           bool   `json:"tokens_observed"`
	TokenUsageState          string `json:"token_usage_state"`
	InputTokens              *int64 `json:"input_tokens,omitempty"`
	OutputTokens             *int64 `json:"output_tokens,omitempty"`
	ThinkingTokens           *int64 `json:"thinking_tokens,omitempty"`
	CacheReadTokens          *int64 `json:"cache_read_tokens,omitempty"`
	TotalTokens              *int64 `json:"total_tokens,omitempty"`
	WorkspaceState           string `json:"workspace_state"`
	ContainerCleanedUp       *bool  `json:"container_cleaned_up,omitempty"`
	ToolInvocationsObserved  string `json:"tool_invocations_observed"`
	NoEditToolsExecutedState string `json:"no_edit_tools_executed_state"`
	StdoutTruncated          bool   `json:"stdout_truncated,omitempty"`
	StderrTruncated          bool   `json:"stderr_truncated,omitempty"`
	BudgetReservationID      string `json:"budget_reservation_id,omitempty"`
	BudgetReservationState   string `json:"budget_reservation_state,omitempty"`
	ErrorKind                string `json:"error_kind,omitempty"`
	FailureStage             string `json:"failure_stage,omitempty"`
	DiagnosticEvidencePath   string `json:"diagnostic_evidence_path,omitempty"`
}

// QueueExecutionItem registra o resultado factual de uma tarefa processada pela fila.
type QueueExecutionItem struct {
	TaskID                string                  `json:"task_id"`
	ProjectID             string                  `json:"project_id"`
	Kind                  task.Kind               `json:"kind"`
	Priority              task.Priority           `json:"priority"`
	TaskCategory          string                  `json:"task_category,omitempty"`
	PlannedCategory       string                  `json:"planned_category,omitempty"`
	EffectiveCategory     string                  `json:"effective_category,omitempty"`
	FinalState            task.State              `json:"final_state"`
	OperationalOutcome    string                  `json:"operational_outcome"`
	TechnicalVerdict      string                  `json:"technical_verdict,omitempty"`
	RequestedModel        string                  `json:"requested_model,omitempty"`
	SelectedModel         string                  `json:"selected_model,omitempty"`
	ObservedModel         string                  `json:"observed_model,omitempty"`
	SelectionDecisionHash string                  `json:"selection_decision_hash,omitempty"`
	ContextBundleHash     string                  `json:"context_bundle_hash,omitempty"`
	ContextDelivered      bool                    `json:"context_delivered,omitempty"`
	ExecutionFingerprint  string                  `json:"execution_fingerprint,omitempty"`
	PromptOriginalSHA256  string                  `json:"prompt_original_sha256,omitempty"`
	PromptSanitizedSHA256 string                  `json:"prompt_sanitized_sha256,omitempty"`
	PromptEvidencePath    string                  `json:"prompt_evidence_path,omitempty"`
	ProviderResponsePath  string                  `json:"provider_response_path,omitempty"`
	ProviderTelemetry     *QueueProviderTelemetry `json:"provider_telemetry,omitempty"`
	RealPreflight         *QueueRealPreflightPlan `json:"real_preflight,omitempty"`
	Duration              string                  `json:"duration"`
	EvidenceRefs          []string                `json:"evidence_refs,omitempty"`
	ReportPath            string                  `json:"report_path,omitempty"`
	Reason                string                  `json:"reason,omitempty"`
}

// QueueRunReport consolida uma rodada operacional da fila (`praxis queue run`).
type QueueRunReport struct {
	Mode             string               `json:"mode"` // "run", "once", "dry_run"
	RecoveredTasks   []string             `json:"recovered_tasks,omitempty"`
	Processed        []QueueExecutionItem `json:"processed,omitempty"`
	RemainingReady   int                  `json:"remaining_ready"`
	RemainingPending int                  `json:"remaining_pending"`
	ExecutedAt       time.Time            `json:"executed_at"`
}

func runQueue(args []string, appPaths config.AppPaths, dbPath string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		writeQueueHelp(stdout)
		return ExitOK
	}
	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "list":
		fs := flag.NewFlagSet("praxis queue list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var asJSON bool
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis queue list: %v\n", err)
			return ExitUsage
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis queue list: %v\n", err)
			return ExitError
		}
		defer store.Close()

		tasks, err := store.List(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "praxis queue list: %v\n", err)
			return ExitError
		}
		sortQueueOrder(tasks)
		if asJSON {
			_ = encodeJSONIndented(stdout, tasks)
			return ExitOK
		}
		if len(tasks) == 0 {
			fmt.Fprintln(stdout, "Fila vazia.")
			return ExitOK
		}
		for _, t := range tasks {
			fmt.Fprintf(stdout, "  [%s] prio=%d | %s | project=%s | kind=%s | auth=N%d | deps=%v | outcome=%s\n",
				t.State, t.Priority, t.ID, t.ProjectID, t.Kind, t.AuthLevel, t.Dependencies, t.OperationalOutcome)
		}
		return ExitOK

	case "status":
		fs := flag.NewFlagSet("praxis queue status", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var asJSON bool
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis queue status: %v\n", err)
			return ExitUsage
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis queue status: %v\n", err)
			return ExitError
		}
		defer store.Close()

		tasks, err := store.List(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "praxis queue status: %v\n", err)
			return ExitError
		}
		sortQueueOrder(tasks)
		counts := make(map[string]int)
		var runningID, nextEligible string
		byID := make(map[string]task.Task, len(tasks))
		for _, t := range tasks {
			counts[string(t.State)]++
			byID[t.ID] = t
			if t.State == task.StateRunning && runningID == "" {
				runningID = t.ID
			}
		}
		for _, t := range tasks {
			if nextEligible == "" && isQueueEligible(t, byID) {
				nextEligible = t.ID
			}
		}
		rep := QueueStatusReport{
			DBPath:         dbPath,
			TotalTasks:     len(tasks),
			CountsByState:  counts,
			RunningTaskID:  runningID,
			NextEligibleID: nextEligible,
			CheckedAt:      time.Now().UTC(),
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, rep)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Fila Praxis (%s): total=%d | running=%s | next_eligible=%s | states=%v\n",
			rep.DBPath, rep.TotalTasks, emptyDash(rep.RunningTaskID), emptyDash(rep.NextEligibleID), rep.CountsByState)
		return ExitOK

	case "run":
		fs := flag.NewFlagSet("praxis queue run", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			once           bool
			dryRun         bool
			asJSON         bool
			simulatedAgent bool
			supervisorRoot string
			realOpts       QueueRealExecOptions
		)
		fs.BoolVar(&once, "once", false, "executa no máximo uma tarefa elegível da fila")
		fs.BoolVar(&dryRun, "dry-run", false, "inspeciona a ordem de execução e preflight real sem alterar o banco nem executar tarefas")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		fs.BoolVar(&simulatedAgent, "simulated-agent", false, "usa implementador simulado determinístico em worktree descartável para tarefas kind=agent (sem inferência real)")
		fs.StringVar(&supervisorRoot, "supervisor-root", ".", "diretório raiz do supervisor Praxis protegido pelo SelfGuard")
		fs.StringVar(&realOpts.GrantID, "grant", "", "ID da concessão operacional persistente para execução real pela fila")
		fs.StringVar(&realOpts.ExecutionMode, "mode", "supervised", "modalidade de execução real (supervised|unattended)")
		fs.StringVar(&realOpts.DedicatedHomeDir, "dedicated-home", "", "diretório do perfil OAuth dedicado do provedor (nunca o HOME real)")
		fs.StringVar(&realOpts.Image, "image", selfContributeDefaultImage, "imagem OCI do container Podman rootless")
		fs.StringVar(&realOpts.ImageDigest, "image-digest", selfContributeDefaultImageDigest, "digest SHA-256 esperado da imagem OCI")
		fs.IntVar(&realOpts.MemoryMB, "memory-mb", 1536, "limite de memória do container em MiB")
		fs.IntVar(&realOpts.PIDsMax, "pids-max", 256, "limite máximo de PIDs no container")
		fs.Float64Var(&realOpts.CPUs, "cpus", 1.5, "limite de CPUs no container")
		fs.BoolVar(&realOpts.AuthorizeRealInference, "authorize-real-inference", false, "autorização explícita para 1 inferência real supervisionada")
		fs.BoolVar(&realOpts.ConfirmNoPaidFallback, "confirm-no-paid-fallback", false, "confirmação financeira explícita de ausência de fallback pago")
		fs.StringVar(&realOpts.AuthorizeFingerprint, "authorize-fingerprint", "", "execution_fingerprint exato retornado pelo -dry-run")
		fs.StringVar(&realOpts.AcceptRisksCSV, "accept-risks", "", "lista de riscos residuais explicitamente aceitos separados por vírgula")
		fs.BoolVar(&realOpts.VerifyConfinement, "verify-confinement", false, "em -dry-run, executa verificação ativa offline de confinamento do backend (zero inferência)")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis queue run: %v\n", err)
			return ExitUsage
		}
		realOpts.DryRun = dryRun

		if !dryRun {
			if err := appPaths.EnsureDirs(); err != nil {
				fmt.Fprintf(stderr, "praxis queue run: %v\n", err)
				return ExitError
			}
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis queue run: %v\n", err)
			return ExitError
		}
		defer store.Close()

		rep := QueueRunReport{
			Mode:       "run",
			ExecutedAt: time.Now().UTC(),
		}
		if once {
			rep.Mode = "once"
		}
		if dryRun {
			rep.Mode = "dry_run"
		}

		if dryRun {
			tasks, err := store.List(ctx)
			if err != nil {
				fmt.Fprintf(stderr, "praxis queue run: %v\n", err)
				return ExitError
			}
			sortQueueOrder(tasks)
			byID := make(map[string]task.Task, len(tasks))
			for _, t := range tasks {
				byID[t.ID] = t
			}
			absSupDry, _ := filepath.Abs(strings.TrimSpace(supervisorRoot))
			for _, t := range tasks {
				if isQueueEligible(t, byID) {
					item := QueueExecutionItem{
						TaskID:             t.ID,
						ProjectID:          t.ProjectID,
						Kind:               t.Kind,
						Priority:           t.Priority,
						FinalState:         t.State,
						OperationalOutcome: "dry_run_eligible",
						RequestedModel:     t.RequestedModel,
						Duration:           "0s",
					}
					if t.Kind == task.KindAgent && !simulatedAgent {
						if proj, pErr := store.GetProject(ctx, t.ProjectID); pErr == nil {
							prof, _ := validator.NormalizeProfile(validator.ValidationProfile(t.ValidationProfile))
							toolCache, _ := tools.NewToolCache(filepath.Join(appPaths.DataDir, "cache", "tools"))
							ctxBundle, _ := tools.BuildContext(ctx, tools.ContextRequest{
								ProjectID: proj.ID, RepoDir: proj.RootPath, Objective: t.Objective,
								AllowedScope: t.Scope, ProtectedScopes: proj.ProtectedScopes,
								ValidationProfile: string(prof), TaskKind: string(t.Kind),
								Budget: tools.DefaultContextBudget(), Cache: toolCache,
							})
							effModel := strings.TrimSpace(t.RequestedModel)
							if effModel == "" {
								effModel = strings.TrimSpace(proj.DefaultModel)
							}
							tCopy := t
							pre, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, absSupDry, proj, &tCopy, prof, ctxBundle, effModel, realOpts)
							item.RealPreflight = &pre
							item.ExecutionFingerprint = pre.ExecutionFingerprint
							item.ContextBundleHash = pre.ContextBundleHash
							item.SelectedModel = effModel
							if !pre.ReadyForExecution {
								item.OperationalOutcome = "dry_run_blocked"
								item.Reason = strings.Join(pre.BlockingReasons, "; ")
							} else {
								item.OperationalOutcome = "dry_run_ready"
							}
						}
					}
					rep.Processed = append(rep.Processed, item)
					if once {
						break
					}
				}
			}
			if asJSON {
				_ = encodeJSONIndented(stdout, rep)
				return ExitOK
			}
			fmt.Fprintf(stdout, "Dry-run da fila: %d tarefa(s) elegível(is).\n", len(rep.Processed))
			for _, it := range rep.Processed {
				fmt.Fprintf(stdout, "  -> prio=%d | %s (%s) | project=%s\n", it.Priority, it.TaskID, it.Kind, it.ProjectID)
			}
			return ExitOK
		}

		// Recupera tarefas interrompidas e marca reservas de IA órfãs como consumo incerto (nunca libera automaticamente).
		nowRec := time.Now().UTC()
		recovered, err := store.RecoverInterrupted(ctx, "supervisor restarted while task was running", nowRec)
		if err != nil {
			fmt.Fprintf(stderr, "praxis queue run: recover interrupted: %v\n", err)
			return ExitError
		}
		_, _ = store.MarkOrphanReservationsUncertain(ctx, "supervisor restarted while AI call reservation was active", nowRec)
		rep.RecoveredTasks = recovered

		absSup, _ := filepath.Abs(strings.TrimSpace(supervisorRoot))
		_, _ = store.PropagateDependencyBlocks(ctx, time.Now().UTC())
		for {
			claimed, ok, claimErr := store.ClaimNextReady(ctx, time.Now().UTC())
			if claimErr != nil {
				fmt.Fprintf(stderr, "praxis queue run: claim: %v\n", claimErr)
				return ExitError
			}
			if !ok {
				break
			}
			item := executeClaimedQueueTask(ctx, store, appPaths, absSup, claimed, simulatedAgent, realOpts)
			rep.Processed = append(rep.Processed, item)
			_, _ = store.PropagateDependencyBlocks(ctx, time.Now().UTC())
			if once {
				break
			}
		}

		remaining, _ := store.List(ctx)
		for _, t := range remaining {
			switch t.State {
			case task.StateReady:
				rep.RemainingReady++
			case task.StatePending:
				rep.RemainingPending++
			}
		}

		if asJSON {
			_ = encodeJSONIndented(stdout, rep)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Fila executada (%s): processadas=%d | recuperadas=%d | ready=%d | pending=%d\n",
			rep.Mode, len(rep.Processed), len(rep.RecoveredTasks), rep.RemainingReady, rep.RemainingPending)
		for _, it := range rep.Processed {
			fmt.Fprintf(stdout, "  [%s] %s | outcome=%s | dur=%s | %s\n",
				it.FinalState, it.TaskID, it.OperationalOutcome, it.Duration, it.Reason)
		}
		return ExitOK

	default:
		fmt.Fprintf(stderr, "praxis queue: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}

func executeClaimedQueueTask(
	ctx context.Context,
	store *storage.SQLiteStore,
	appPaths config.AppPaths,
	supervisorRoot string,
	claimed task.Task,
	simulatedAgent bool,
	realOpts QueueRealExecOptions,
) QueueExecutionItem {
	start := time.Now()
	item := QueueExecutionItem{
		TaskID:         claimed.ID,
		ProjectID:      claimed.ProjectID,
		Kind:           claimed.Kind,
		Priority:       claimed.Priority,
		RequestedModel: claimed.RequestedModel,
	}

	finish := func(finalState task.State, outcome, verdict, reason string, res *task.Result) QueueExecutionItem {
		now := time.Now().UTC()
		dur := time.Since(start)
		_ = task.Transition(&claimed, finalState, reason, now)
		claimed.OperationalOutcome = outcome
		claimed.CompletedAt = &now
		if res != nil {
			claimed.Result = res
		}
		_ = store.Update(ctx, claimed)
		exitCode := 0
		if finalState != task.StateSucceeded && finalState != task.StateAwaitingApproval {
			exitCode = 1
		}
		if res != nil {
			exitCode = res.ExitCode
		}
		_ = store.RecordAttempt(ctx, storage.AttemptRecord{
			TaskID:     claimed.ID,
			Attempt:    claimed.Attempts,
			FinalState: claimed.State,
			ExitCode:   exitCode,
			Duration:   dur,
			Summary:    reason,
			RecordedAt: now,
		})
		_ = store.RecordEvent(ctx, claimed.ID, string(claimed.State), reason)

		item.FinalState = claimed.State
		item.OperationalOutcome = outcome
		item.TechnicalVerdict = verdict
		item.Duration = dur.String()
		item.EvidenceRefs = append([]string(nil), claimed.EvidenceRefs...)
		item.Reason = reason
		if repPath, wErr := saveQueueTaskReport(appPaths.ReportsDir, item); wErr == nil {
			item.ReportPath = repPath
		}
		return item
	}

	proj, err := store.GetProject(ctx, claimed.ProjectID)
	if err != nil {
		return finish(task.StateBlocked, "authorization_failure", "", fmt.Sprintf("project not found: %v", err), nil)
	}
	if !proj.Active {
		return finish(task.StateBlocked, "authorization_failure", "", fmt.Sprintf("project %q is disabled", proj.ID), nil)
	}

	// Verifica escopo da tarefa contra escopos permitidos/protegidos do projeto.
	if err := validateTaskScopeAgainstProject(claimed.Scope, proj); err != nil {
		return finish(task.StateBlocked, "authorization_failure", "", err.Error(), nil)
	}

	// Verifica consistência de baseline esperada (planos materializados não podem executar sobre baseline incorreta).
	if expectedBase := extractEvidenceRefValue(claimed.EvidenceRefs, "expected_baseline:"); expectedBase != "" && proj.GitRepo {
		if inv, invErr := tools.InspectGitRepository(ctx, tools.RepoInventoryOptions{RepoDir: proj.RootPath}); invErr == nil && inv.BaselineCommit != "" {
			if inv.BaselineCommit != expectedBase {
				return finish(task.StateBlocked, "baseline_mismatch", "",
					fmt.Sprintf("baseline_mismatch: expected %s but repository HEAD is %s", expectedBase, inv.BaselineCommit), nil)
			}
		}
	}

	if claimed.Kind == task.KindDeterministic {
		item.TaskCategory = string(selector.CategoryT0)
		return executeDeterministicQueueTask(ctx, proj, &claimed, finish)
	}
	return executeAgentQueueTask(ctx, store, appPaths, supervisorRoot, proj, &claimed, &item, simulatedAgent, realOpts, finish)
}

func extractEvidenceRefValue(refs []string, prefix string) string {
	for _, r := range refs {
		if strings.HasPrefix(r, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(r, prefix))
		}
	}
	return ""
}

func executeDeterministicQueueTask(
	ctx context.Context,
	proj project.Project,
	claimed *task.Task,
	finish func(task.State, string, string, string, *task.Result) QueueExecutionItem,
) QueueExecutionItem {
	// Ferramenta determinística de inventário Git (Fase 1.6C) ou catálogo padrão.
	if claimed.ToolID == "git.repo.inventory" {
		dec := authz.Evaluate(authz.Request{
			SystemMaxLevel:    authz.MaxPhaseAutonomousLevel,
			Project:           proj,
			TaskAuthLevel:     claimed.AuthLevel,
			ToolID:            claimed.ToolID,
			ToolRequiredLevel: task.AuthLevelObserve,
			Priority:          claimed.Priority,
		})
		if !dec.Allowed {
			return finish(task.StateBlocked, "authorization_failure", "", dec.Reason, nil)
		}
		inv, err := tools.InspectGitRepository(ctx, tools.RepoInventoryOptions{
			RepoDir:          proj.RootPath,
			IncludeKeyHashes: true,
		})
		if err != nil {
			return finish(task.StateFailed, "infrastructure_failure", "", err.Error(), &task.Result{
				Summary:  err.Error(),
				ExitCode: 1,
			})
		}
		raw, _ := json.Marshal(inv)
		claimed.EvidenceRefs = append(claimed.EvidenceRefs, fmt.Sprintf("tool:%s:attempt-%d", claimed.ToolID, claimed.Attempts))
		return finish(task.StateSucceeded, "deterministic_succeeded", "",
			fmt.Sprintf("inventory ok: %d tracked files", inv.TotalTrackedFiles),
			&task.Result{
				Summary:  fmt.Sprintf("inventory ok: %d tracked files", inv.TotalTrackedFiles),
				ExitCode: 0,
				Output:   string(raw),
				Duration: inv.Duration,
			})
	}

	reg := tools.NewDefaultRegistry()
	spec, ok := reg.Get(claimed.ToolID)
	if !ok {
		return finish(task.StateBlocked, "authorization_failure", "", fmt.Sprintf("tool %q is not registered", claimed.ToolID), nil)
	}
	dec := authz.Evaluate(authz.Request{
		SystemMaxLevel:    authz.MaxPhaseAutonomousLevel,
		Project:           proj,
		TaskAuthLevel:     claimed.AuthLevel,
		ToolID:            claimed.ToolID,
		ToolRequiredLevel: spec.RequiredAuthLevel,
		Priority:          claimed.Priority,
	})
	if !dec.Allowed {
		target := task.StateBlocked
		if dec.RequiresHumanApproval {
			target = task.StateAwaitingApproval
		}
		return finish(target, "authorization_failure", "", dec.Reason, nil)
	}

	out, execErr := reg.Execute(ctx, claimed.ToolID, dec.EffectiveLevel, proj.RootPath, claimed.Timeout, claimed.ToolInput)
	res := &task.Result{
		Summary:  out.Summary,
		ExitCode: out.ExitCode,
		Output:   out.Stdout,
		Stderr:   out.Stderr,
		Duration: out.Duration,
		Data:     out.Data,
	}
	if execErr != nil {
		return finish(task.StateFailed, "infrastructure_failure", "", execErr.Error(), res)
	}
	claimed.EvidenceRefs = append(claimed.EvidenceRefs, fmt.Sprintf("tool:%s:attempt-%d", claimed.ToolID, claimed.Attempts))
	return finish(task.StateSucceeded, "deterministic_succeeded", "", out.Summary, res)
}

func executeAgentQueueTask(
	ctx context.Context,
	store *storage.SQLiteStore,
	appPaths config.AppPaths,
	supervisorRoot string,
	proj project.Project,
	claimed *task.Task,
	item *QueueExecutionItem,
	simulatedAgent bool,
	realOpts QueueRealExecOptions,
	finish func(task.State, string, string, string, *task.Result) QueueExecutionItem,
) QueueExecutionItem {
	if claimed.AgentRequest == nil || strings.TrimSpace(claimed.AgentRequest.Prompt) == "" || len(claimed.Scope) == 0 {
		return finish(task.StateBlocked, "authorization_failure", "", "incomplete agent task: prompt and explicit scope are required before execution", nil)
	}
	if claimed.AuthLevel > proj.MaxAuthLevel {
		return finish(task.StateBlocked, "authorization_failure", "", fmt.Sprintf("task auth level N%d exceeds project ceiling N%d", claimed.AuthLevel, proj.MaxAuthLevel), nil)
	}

	profile, err := validator.NormalizeProfile(validator.ValidationProfile(claimed.ValidationProfile))
	if err != nil {
		return finish(task.StateBlocked, "authorization_failure", "", err.Error(), nil)
	}

	// 1. Preparação determinística de contexto pré-inferência com cache isolado por projeto + digest do working tree.
	toolCache, _ := tools.NewToolCache(filepath.Join(appPaths.DataDir, "cache", "tools"))
	ctxBundle, ctxErr := tools.BuildContext(ctx, tools.ContextRequest{
		ProjectID:         proj.ID,
		RepoDir:           proj.RootPath,
		Objective:         claimed.Objective,
		AllowedScope:      claimed.Scope,
		ProtectedScopes:   proj.ProtectedScopes,
		ValidationProfile: string(profile),
		TaskKind:          string(claimed.Kind),
		Budget:            tools.DefaultContextBudget(),
		Cache:             toolCache,
	})
	if ctxErr == nil {
		if !ctxBundle.BudgetReport.BudgetSufficient {
			return finish(task.StateBlocked, "insufficient_context_budget", "", ctxBundle.BudgetReport.InsufficientReason, nil)
		}
		item.ContextBundleHash = ctxBundle.BundleHash
		ctxPath := filepath.Join(appPaths.EvidenceDir, fmt.Sprintf("context-%s.json", claimed.ID))
		if rawCtx, mErr := json.MarshalIndent(ctxBundle, "", "  "); mErr == nil {
			_ = os.WriteFile(ctxPath, append(rawCtx, '\n'), 0o600)
			claimed.EvidenceRefs = append(claimed.EvidenceRefs, ctxPath, "context_hash:"+ctxBundle.BundleHash)
		}
	}

	// 2. Classificação determinística T0-T4 e seleção determinística de modelo (quando catálogo existe).
	// Preserva separadamente planned_category (do plano materializado) e effective_category (reavaliação em runtime)
	// para rastreabilidade completa caso o contexto ou palavras-chave do objetivo reclassifiquem a tarefa.
	plannedCat := extractEvidenceRefValue(claimed.EvidenceRefs, "planned_category:")
	item.PlannedCategory = plannedCat
	cls := selector.ClassifyTask(selector.TaskClassificationInput{
		TaskKind:          claimed.Kind,
		Title:             claimed.Title,
		Objective:         claimed.Objective,
		Scope:             claimed.Scope,
		ProtectedScopes:   proj.ProtectedScopes,
		RelevantFileCount: len(ctxBundle.SelectedFiles),
		ContextBytes:      ctxBundle.BudgetReport.PreparedBundleBytes,
		DependencyCount:   len(ctxBundle.Dependencies),
		ValidationProfile: string(profile),
		PreviousAttempts:  claimed.Attempts - 1,
	})
	item.EffectiveCategory = string(cls.Category)
	item.TaskCategory = string(cls.Category)
	if plannedCat != "" && plannedCat != item.EffectiveCategory {
		claimed.EvidenceRefs = append(claimed.EvidenceRefs, fmt.Sprintf("category_reclassified:%s->%s", plannedCat, item.EffectiveCategory))
	}

	effectiveModel := strings.TrimSpace(claimed.RequestedModel)
	if effectiveModel == "" {
		effectiveModel = strings.TrimSpace(proj.DefaultModel)
	}

	// Se não é modo simulado, executa pelo caminho real integrado (PodmanRootlessBackend + ProviderImplementer + Grant + Reserva Atômica).
	if !simulatedAgent {
		item.SelectedModel = effectiveModel
		return executeRealQueueAgentTask(ctx, store, appPaths, supervisorRoot, proj, claimed, item, profile, ctxBundle, effectiveModel, realOpts, finish)
	}

	catalogModels, _ := store.ListModels(ctx, proj.DefaultProvider, true)
	if len(catalogModels) > 0 {
		quotas, _ := store.LatestQuotaObservations(ctx, proj.DefaultProvider)
		qStatus := ""
		if snaps, sErr := store.ListProviderSnapshots(ctx, proj.DefaultProvider, "quota", 1); sErr == nil && len(snaps) > 0 {
			qStatus = snaps[0].ParseStatus
		}
		perfMap := make(map[string]provider.ModelEfficiencySummary)
		for _, cm := range catalogModels {
			if sum, sErr := store.SummarizeModelEfficiency(ctx, cm.ProviderID, cm.ModelID); sErr == nil {
				perfMap[cm.ProviderID+"/"+cm.ModelID] = sum
			}
		}
		pol := selector.DefaultSelectionPolicy()
		pol.FinancialMode = provider.FinancialModeSubscription // modo simulado avalia elegibilidade de catálogo/cota sem inferência real
		pol.RequireFreshQuota = len(quotas) > 0
		pol.RequireObservedEvidence = false

		selDec := selector.SelectModel(selector.SelectionInput{
			Now:                 time.Now().UTC(),
			TaskID:              claimed.ID,
			ProjectID:           proj.ID,
			ProviderFilter:      proj.DefaultProvider,
			Classification:      cls,
			ExplicitModel:       effectiveModel,
			ContextHash:         ctxBundle.BundleHash,
			ContextBytes:        ctxBundle.BudgetReport.PreparedBundleBytes,
			Catalog:             catalogModels,
			Quotas:              quotas,
			QuotaSnapshotStatus: qStatus,
			Performance:         perfMap,
			Policy:              pol,
			AuthLevel:           claimed.AuthLevel,
			MaxAuthLevel:        proj.MaxAuthLevel,
		})
		item.SelectionDecisionHash = selDec.DecisionHash
		if rawSel, mErr := json.MarshalIndent(selDec, "", "  "); mErr == nil {
			selPath := filepath.Join(appPaths.EvidenceDir, fmt.Sprintf("selection-%s.json", claimed.ID))
			_ = os.WriteFile(selPath, append(rawSel, '\n'), 0o600)
			claimed.EvidenceRefs = append(claimed.EvidenceRefs, selPath, "selection_hash:"+selDec.DecisionHash)
			_ = store.RecordSelectionDecision(ctx, storage.SelectionDecisionRecord{
				TaskID:        claimed.ID,
				ProjectID:     proj.ID,
				DecisionHash:  selDec.DecisionHash,
				SelectedModel: selDec.RecommendedModel,
				DecisionJSON:  string(rawSel),
				RecordedAt:    time.Now().UTC(),
			})
		}
		if len(selDec.BlockingConditions) > 0 {
			return finish(task.StateBlocked, "model_selection_blocked", "", selDec.Reason, nil)
		}
		if selDec.RecommendedModel != "" {
			effectiveModel = selDec.RecommendedModel
		}
	}
	item.SelectedModel = effectiveModel

	// Fingerprint de execução vinculando seleção efetiva, prompt efetivo, contexto preparado e políticas.
	promptHash := extractEvidenceRefValue(claimed.EvidenceRefs, "prompt_hash:")
	fpRaw := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s|N%d",
		proj.ID, claimed.ID, ctxBundle.BaselineCommit, effectiveModel,
		item.SelectionDecisionHash, promptHash, ctxBundle.BundleHash, string(profile), claimed.AuthLevel)
	fpSum := sha256.Sum256([]byte(fpRaw))
	item.ExecutionFingerprint = hex.EncodeToString(fpSum[:])
	claimed.EvidenceRefs = append(claimed.EvidenceRefs, "exec_fingerprint:"+item.ExecutionFingerprint)

	// Executa o ciclo supervisionado já validado (selfcycle.RunCycle) em banco auxiliar isolado para não colidir no flock do SQLite da fila.
	cycleDB := filepath.Join(appPaths.StateDir, fmt.Sprintf("cycle-%s-%d.db", claimed.ID, time.Now().UTC().UnixNano()))
	defer os.Remove(cycleDB)
	defer os.Remove(cycleDB + ".lock")

	// Caminho verificável de entrega do ContextBundle ao implementador.
	deliveredBundle := ctxBundle
	contextDelivered := false

	var impl selfcycle.ImplementerFunc
	switch profile {
	case validator.ProfileDocumentation:
		targetDoc := claimed.Scope[0]
		impl = func(_ context.Context, wt string) error {
			if deliveredBundle.BundleHash != "" {
				contextDelivered = true
			}
			dst := filepath.Join(wt, filepath.FromSlash(targetDoc))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			body := fmt.Sprintf("# %s\n\n## Visão Geral\nDocumentação gerada em modo simulado para tarefa %s.\n\n## Contexto Entregue\n- Bundle SHA-256: `%s`\n- Arquivos selecionados: %d\n",
				claimed.Title, claimed.ID, deliveredBundle.BundleHash, len(deliveredBundle.SelectedFiles))
			return os.WriteFile(dst, []byte(body), 0o644)
		}
	default:
		impl = func(c context.Context, wt string) error {
			if deliveredBundle.BundleHash != "" {
				contextDelivered = true
			}
			return selfcycle.DefaultFirstTaskImplementer(c, wt)
		}
	}

	res, err := selfcycle.RunCycle(ctx, selfcycle.CycleRequest{
		SupervisorRoot:     supervisorRoot,
		TargetRepoDir:      proj.RootPath,
		ProjectID:          proj.ID,
		WorktreeBaseDir:    appPaths.WorktreesDir,
		EvidenceDir:        appPaths.EvidenceDir,
		DBPath:             cycleDB,
		TaskID:             claimed.ID,
		TaskTitle:          claimed.Title,
		TaskObjective:      claimed.Objective,
		AllowedScope:       claimed.Scope,
		AuthLevel:          claimed.AuthLevel,
		Timeout:            claimed.Timeout,
		ValidatorProfile:   profile,
		ProviderID:         "simulated-queue-implementer",
		Implementer:        impl,
		RequiredIsolation:  isolation.LevelSandbox,
		AllowSimulatedRun:  profile != validator.ProfileDocumentation,
		CleanupWorktreeEnd: false,
	})
	if contextDelivered {
		item.ContextDelivered = true
		claimed.EvidenceRefs = append(claimed.EvidenceRefs, "context_delivered:"+deliveredBundle.BundleHash)
	}
	if err != nil {
		fc := selfcycle.ClassifyCycleFailure(err, nil, nil)
		return finish(task.StateFailed, deriveOperationalOutcome("", fc), "", err.Error(), &task.Result{Summary: err.Error(), ExitCode: 1})
	}

	claimed.EvidenceRefs = append(claimed.EvidenceRefs, res.Bundle.RunDir, "manifest:"+res.Bundle.Manifest.ManifestHash)
	verdict := res.Report.Comparison.Verdict
	outcome := deriveOperationalOutcome(verdict, res.FailureClass)
	summary := fmt.Sprintf("verdict=%s manifest=%s", verdict, res.Bundle.Manifest.ManifestHash)
	taskRes := &task.Result{Summary: summary, ExitCode: 0}
	if verdict == validator.VerdictApprovedTechnical || verdict == validator.VerdictNeedsHumanReview {
		return finish(task.StateAwaitingApproval, outcome, string(verdict), summary, taskRes)
	}
	taskRes.ExitCode = 1
	return finish(task.StateFailed, outcome, string(verdict), summary+": "+strings.Join(res.Report.Comparison.Reasons, "; "), taskRes)
}

func validateTaskScopeAgainstProject(taskScope []string, proj project.Project) error {
	if len(taskScope) == 0 {
		return nil
	}
	for _, s := range taskScope {
		clean := filepath.ToSlash(strings.TrimSpace(s))
		for _, prot := range proj.ProtectedScopes {
			p := filepath.ToSlash(strings.TrimSpace(prot))
			if p != "" && (clean == p || strings.HasPrefix(clean, strings.TrimSuffix(p, "/")+"/")) {
				return fmt.Errorf("scope %q overlaps protected project scope %q", clean, p)
			}
		}
		if len(proj.AllowedScopes) > 0 {
			matched := false
			for _, allow := range proj.AllowedScopes {
				a := filepath.ToSlash(strings.TrimSpace(allow))
				if a == "" {
					continue
				}
				if strings.HasSuffix(a, "/") {
					if strings.HasPrefix(clean, a) {
						matched = true
						break
					}
				} else if clean == a {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("scope %q is outside project allowed scopes %v", clean, proj.AllowedScopes)
			}
		}
	}
	return nil
}

func sortQueueOrder(tasks []task.Task) {
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].Priority != tasks[j].Priority {
			return tasks[i].Priority > tasks[j].Priority
		}
		if !tasks[i].CreatedAt.Equal(tasks[j].CreatedAt) {
			return tasks[i].CreatedAt.Before(tasks[j].CreatedAt)
		}
		return tasks[i].ID < tasks[j].ID
	})
}

func isQueueEligible(t task.Task, byID map[string]task.Task) bool {
	if t.State != task.StateReady && t.State != task.StatePending {
		return false
	}
	if t.Kind == task.KindAgent && t.AgentRequest == nil {
		return false
	}
	for _, depID := range t.Dependencies {
		dep, ok := byID[depID]
		if !ok || dep.State != task.StateSucceeded {
			return false
		}
	}
	return true
}

func saveQueueTaskReport(reportsDir string, item QueueExecutionItem) (string, error) {
	if strings.TrimSpace(reportsDir) == "" {
		return "", errors.New("reportsDir empty")
	}
	if err := os.MkdirAll(reportsDir, 0o700); err != nil {
		return "", err
	}
	safeID := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(item.TaskID)
	path := filepath.Join(reportsDir, fmt.Sprintf("queue-%s-%d.json", safeID, time.Now().UTC().UnixNano()))
	raw, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func writeQueueHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis queue <subcomando> [opções]

Subcomandos:
  list    Lista tarefas da fila ordenadas por prioridade e ordem determinística
  status  Exibe contagens por estado, tarefa em execução e próxima elegível
  run     Executa a fila persistente com claim atômico e concorrência máxima 1
          Opções: -once, -dry-run, -json, -simulated-agent, -supervisor-root <dir>
`)
}
