package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/config"
	"praxis/internal/planner"
	"praxis/internal/provider"
	"praxis/internal/selector"
	"praxis/internal/storage"
	"praxis/internal/tools"
)

func runPlan(args []string, appPaths config.AppPaths, dbPath string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Uso: praxis plan <create|list|show|validate|approve|enqueue|status|cancel> [flags]")
		return ExitOK
	}
	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "create":
		fs := flag.NewFlagSet("praxis plan create", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			planID          string
			projectID       string
			objective       string
			templateID      string
			scopeCSV        string
			opProfileStr    string
			finModeStr      string
			explicitModel   string
			explicitTimeout time.Duration
			requireEvidence bool
			dryRun          bool
			asJSON          bool
		)
		fs.StringVar(&planID, "id", "", "identificador opcional do plano")
		fs.StringVar(&projectID, "project", "", "ID do projeto cadastrado")
		fs.StringVar(&objective, "objective", "", "objetivo de alto nível")
		fs.StringVar(&templateID, "template", "", "template determinístico explícito (opcional)")
		fs.StringVar(&scopeCSV, "scope", "", "escopo alvo separado por vírgula (opcional; padrão do projeto)")
		fs.StringVar(&opProfileStr, "op-profile", "balanced", "estratégia operacional (economy|balanced|performance|maximum_quality|overnight)")
		fs.StringVar(&finModeStr, "financial-mode", string(provider.FinancialModeUnknown), "modo financeiro verificado (unknown|existing_subscription|...)")
		fs.StringVar(&explicitModel, "model", "", "modelo explícito opcional")
		fs.DurationVar(&explicitTimeout, "timeout", 0, "timeout explícito opcional para implementação de IA (ex.: 10m; respeita teto da categoria)")
		fs.BoolVar(&requireEvidence, "require-evidence", false, "exige histórico observado para recomendação automática")
		fs.BoolVar(&dryRun, "dry-run", false, "gera e valida o plano sem persistir no SQLite")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(projectID) == "" || strings.TrimSpace(objective) == "" {
			fmt.Fprintln(stderr, "praxis plan create: informe -project <id> e -objective <texto>")
			return ExitUsage
		}

		strategy, err := selector.ParseOperationalProfile(opProfileStr)
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan create: %v\n", err)
			return ExitUsage
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan create: %v\n", err)
			return ExitError
		}
		defer store.Close()

		proj, err := store.GetProject(ctx, projectID)
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan create: project %q: %v\n", projectID, err)
			return ExitError
		}

		// Prepara contexto determinístico pré-planejamento (zero inferência).
		var ctxBundle *tools.ContextBundle
		baseline := ""
		if proj.GitRepo {
			toolCache, _ := tools.NewToolCache(filepath.Join(appPaths.DataDir, "cache", "tools"))
			if b, bErr := tools.BuildContext(ctx, tools.ContextRequest{
				ProjectID:         proj.ID,
				RepoDir:           proj.RootPath,
				Objective:         objective,
				AllowedScope:      proj.AllowedScopes,
				ProtectedScopes:   proj.ProtectedScopes,
				ValidationProfile: proj.ValidationProfile,
				Budget:            tools.DefaultContextBudget(),
				Cache:             toolCache,
			}); bErr == nil {
				ctxBundle = &b
				baseline = b.BaselineCommit
			}
		}

		catalog, _ := store.ListModels(ctx, proj.DefaultProvider, true)
		quotas, _ := store.LatestQuotaObservations(ctx, proj.DefaultProvider)
		qStatus := ""
		if snaps, sErr := store.ListProviderSnapshots(ctx, proj.DefaultProvider, "quota", 1); sErr == nil && len(snaps) > 0 {
			qStatus = snaps[0].ParseStatus
		}
		perfMap := make(map[string]provider.ModelEfficiencySummary)
		for _, m := range catalog {
			if sum, sErr := store.SummarizeModelEfficiency(ctx, m.ProviderID, m.ModelID); sErr == nil {
				perfMap[m.ProviderID+"/"+m.ModelID] = sum
			}
		}

		plan, err := planner.PlanDeterministic(ctx, planner.DeterministicPlanRequest{
			PlanID:              planID,
			Project:             proj,
			Objective:           objective,
			BaselineCommit:      baseline,
			TemplateID:          templateID,
			TargetScope:         splitCSV(scopeCSV),
			Strategy:            strategy,
			Limits:              planner.DefaultPlanLimits(),
			ContextBundle:       ctxBundle,
			Catalog:             catalog,
			Quotas:              quotas,
			QuotaSnapshotStatus: qStatus,
			Performance:         perfMap,
			FinancialMode:       provider.FinancialAccessMode(strings.TrimSpace(finModeStr)),
			RequireEvidence:     requireEvidence,
			ExplicitModel:       explicitModel,
			ExplicitTimeout:     explicitTimeout,
			Now:                 time.Now().UTC(),
		})
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan create: %v\n", err)
			return ExitError
		}
		if !dryRun {
			if err := store.SavePlan(ctx, plan); err != nil {
				fmt.Fprintf(stderr, "praxis plan create: persist: %v\n", err)
				return ExitError
			}
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, map[string]any{"dry_run": dryRun, "plan": plan})
			return ExitOK
		}
		fmt.Fprintf(stdout, "Plan %s | project=%s | state=%s | template=%s | subtasks=%d | hash=%s\n",
			plan.ID, plan.ProjectID, plan.State, plan.TemplateID, len(plan.Subtasks), plan.PlanHash[:16])
		for _, st := range plan.Subtasks {
			fmt.Fprintf(stdout, "  - %s [%s] ai=%v deps=%v model=%s prompt_hash=%s\n",
				st.ID, st.Category, st.NeedsAI, st.Dependencies, st.RequestedModel, shortHash(st.PromptHash))
		}
		return ExitOK

	case "list":
		fs := flag.NewFlagSet("praxis plan list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			projectID string
			asJSON    bool
		)
		fs.StringVar(&projectID, "project", "", "filtra por projeto")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis plan list: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan list: %v\n", err)
			return ExitError
		}
		defer store.Close()

		plans, err := store.ListPlans(ctx, projectID)
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan list: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, plans)
			return ExitOK
		}
		if len(plans) == 0 {
			fmt.Fprintln(stdout, "Nenhum plano registrado.")
			return ExitOK
		}
		for _, p := range plans {
			fmt.Fprintf(stdout, "  %-28s | project=%-14s | state=%-18s | subtasks=%d | hash=%s\n",
				p.ID, p.ProjectID, p.State, len(p.Subtasks), shortHash(p.PlanHash))
		}
		return ExitOK

	case "show":
		fs := flag.NewFlagSet("praxis plan show", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id     string
			asJSON bool
		)
		fs.StringVar(&id, "id", "", "ID do plano")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis plan show: informe -id <plan_id>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan show: %v\n", err)
			return ExitError
		}
		defer store.Close()

		p, ok, err := store.GetPlan(ctx, id)
		if err != nil || !ok {
			fmt.Fprintf(stderr, "praxis plan show: plano %q não encontrado\n", id)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, p)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Plan: %s | project=%s | state=%s | hash=%s\n  objective: %s\n  subtasks: %d\n",
			p.ID, p.ProjectID, p.State, p.PlanHash, p.OriginalObjective, len(p.Subtasks))
		return ExitOK

	case "validate":
		fs := flag.NewFlagSet("praxis plan validate", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id     string
			asJSON bool
		)
		fs.StringVar(&id, "id", "", "ID do plano")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis plan validate: informe -id <plan_id>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan validate: %v\n", err)
			return ExitError
		}
		defer store.Close()

		p, ok, err := store.GetPlan(ctx, id)
		if err != nil || !ok {
			fmt.Fprintf(stderr, "praxis plan validate: plano %q não encontrado\n", id)
			return ExitError
		}
		proj, err := store.GetProject(ctx, p.ProjectID)
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan validate: %v\n", err)
			return ExitError
		}
		valErr := planner.ValidatePlan(p, proj, tools.NewDefaultRegistry())
		res := map[string]any{"plan_id": p.ID, "valid": valErr == nil, "plan_hash": p.PlanHash}
		if valErr != nil {
			res["error"] = valErr.Error()
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, res)
		} else if valErr == nil {
			fmt.Fprintf(stdout, "Plan %s válido (hash=%s).\n", p.ID, shortHash(p.PlanHash))
		} else {
			fmt.Fprintf(stderr, "Plan %s inválido: %v\n", p.ID, valErr)
		}
		if valErr != nil {
			return ExitError
		}
		return ExitOK

	case "approve":
		fs := flag.NewFlagSet("praxis plan approve", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id         string
			approvedBy string
			asJSON     bool
		)
		fs.StringVar(&id, "id", "", "ID do plano")
		fs.StringVar(&approvedBy, "approved-by", "", "identificador do revisor humano")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" || strings.TrimSpace(approvedBy) == "" {
			fmt.Fprintln(stderr, "praxis plan approve: informe -id <plan_id> e -approved-by <usuario>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan approve: %v\n", err)
			return ExitError
		}
		defer store.Close()

		p, err := store.ApprovePlan(ctx, id, approvedBy, time.Now().UTC())
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan approve: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, p)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Plan %s aprovado por %s.\nAviso: %s\n", p.ID, p.ApprovedBy, p.ApprovalNotice)
		return ExitOK

	case "enqueue":
		fs := flag.NewFlagSet("praxis plan enqueue", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id     string
			asJSON bool
		)
		fs.StringVar(&id, "id", "", "ID do plano aprovado")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis plan enqueue: informe -id <plan_id>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan enqueue: %v\n", err)
			return ExitError
		}
		defer store.Close()

		p, taskIDs, already, err := store.MaterializePlanTransactional(ctx, id, time.Now().UTC())
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan enqueue: %v\n", err)
			return ExitError
		}
		out := map[string]any{
			"plan_id":          p.ID,
			"state":            p.State,
			"already_enqueued": already,
			"task_ids":         taskIDs,
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, out)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Plan %s materializado na fila (%d tarefas, idempotent_replay=%v): %v\n",
			p.ID, len(taskIDs), already, taskIDs)
		return ExitOK

	case "status":
		fs := flag.NewFlagSet("praxis plan status", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id     string
			asJSON bool
		)
		fs.StringVar(&id, "id", "", "ID do plano")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis plan status: informe -id <plan_id>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan status: %v\n", err)
			return ExitError
		}
		defer store.Close()

		st, err := store.GetPlanStatus(ctx, id)
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan status: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, st)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Plan %s | state=%s | materialized=%d/%d | counts=%v\n",
			st.PlanID, st.PlanState, st.Materialized, st.TotalSubtasks, st.CountsByState)
		return ExitOK

	case "cancel":
		fs := flag.NewFlagSet("praxis plan cancel", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id     string
			reason string
			asJSON bool
		)
		fs.StringVar(&id, "id", "", "ID do plano")
		fs.StringVar(&reason, "reason", "canceled by operator", "motivo do cancelamento")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis plan cancel: informe -id <plan_id>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan cancel: %v\n", err)
			return ExitError
		}
		defer store.Close()

		p, err := store.CancelPlan(ctx, id, reason, time.Now().UTC())
		if err != nil {
			fmt.Fprintf(stderr, "praxis plan cancel: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, p)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Plan %s cancelado (%s).\n", p.ID, p.StateReason)
		return ExitOK

	default:
		fmt.Fprintf(stderr, "praxis plan: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}
