package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"praxis/internal/provider"
	"praxis/internal/selector"
	"praxis/internal/storage"
	"praxis/internal/task"
)

func runProvider(args []string, dbPath string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Uso: praxis provider <list|refresh> [flags]")
		return ExitOK
	}
	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "list":
		fs := flag.NewFlagSet("praxis provider list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var asJSON bool
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis provider list: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis provider list: %v\n", err)
			return ExitError
		}
		defer store.Close()

		snaps, _ := store.ListProviderSnapshots(ctx, "", "", 50)
		type providerRow struct {
			ID            string `json:"id"`
			Status        string `json:"status"`
			Transport     string `json:"transport"`
			LastObserved  string `json:"last_observed,omitempty"`
			LastVersion   string `json:"last_version,omitempty"`
			SnapshotCount int    `json:"snapshot_count"`
		}
		rows := map[string]*providerRow{
			"antigravity-cli": {ID: "antigravity-cli", Status: "supported_metadata_and_cli", Transport: "cli"},
			"codex":           {ID: "codex", Status: "planned_not_implemented", Transport: "unknown"},
		}
		for _, s := range snaps {
			r, ok := rows[s.ProviderID]
			if !ok {
				r = &providerRow{ID: s.ProviderID, Status: "observed_in_catalog", Transport: "unknown"}
				rows[s.ProviderID] = r
			}
			r.SnapshotCount++
			if r.LastObserved == "" {
				r.LastObserved = s.ObservedAt.UTC().Format(time.RFC3339)
				r.LastVersion = s.ProviderVersion
			}
		}
		var list []providerRow
		for _, r := range rows {
			list = append(list, *r)
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, list)
			return ExitOK
		}
		for _, r := range list {
			fmt.Fprintf(stdout, "  %-18s | status=%-26s | version=%-8s | snapshots=%d\n", r.ID, r.Status, r.LastVersion, r.SnapshotCount)
		}
		return ExitOK

	case "refresh":
		fs := flag.NewFlagSet("praxis provider refresh", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			providerID string
			modelsFile string
			quotaFile  string
			version    string
			asJSON     bool
		)
		fs.StringVar(&providerID, "provider", "antigravity-cli", "identificador do provedor")
		fs.StringVar(&modelsFile, "models-file", "", "arquivo local simulado com saída de listagem de modelos (zero inferência)")
		fs.StringVar(&quotaFile, "quota-file", "", "arquivo local simulado com saída JSON de cotas (zero inferência)")
		fs.StringVar(&version, "version", "simulated", "versão do provedor quando usando fixture local")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis provider refresh: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis provider refresh: %v\n", err)
			return ExitError
		}
		defer store.Close()

		var disc provider.ModelDiscoverer
		var qobs provider.QuotaObserver
		if modelsFile != "" || quotaFile != "" {
			sim := &provider.SimulatedMetadataProvider{ID: providerID, Version: version}
			if modelsFile != "" {
				raw, err := os.ReadFile(modelsFile)
				if err != nil {
					fmt.Fprintf(stderr, "praxis provider refresh: read models-file: %v\n", err)
					return ExitError
				}
				sim.RawModelsOutput = string(raw)
			}
			if quotaFile != "" {
				raw, err := os.ReadFile(quotaFile)
				if err != nil {
					fmt.Fprintf(stderr, "praxis provider refresh: read quota-file: %v\n", err)
					return ExitError
				}
				sim.RawQuotaOutput = string(raw)
			}
			disc = sim
			qobs = sim
		} else if providerID == "antigravity-cli" {
			agy := provider.NewAntigravityCLIProvider(provider.DefaultSafeAntigravityCLIConfig(nil))
			disc = agy
			qobs = agy
		} else {
			fmt.Fprintf(stderr, "praxis provider refresh: provedor %q não possui adaptador de metadados implementado\n", providerID)
			return ExitUsage
		}

		report := map[string]any{"provider_id": providerID}
		if modelsFile != "" || quotaFile == "" {
			msnap, mErr := disc.DiscoverModels(ctx)
			diff, dErr := store.ApplyModelDiscoverySnapshot(ctx, msnap)
			report["models_snapshot_id"] = msnap.SnapshotID
			report["models_parse_status"] = msnap.ParseStatus
			report["models_count"] = len(msnap.Models)
			report["models_diff"] = diff
			if mErr != nil {
				report["models_error"] = mErr.Error()
			}
			if dErr != nil {
				fmt.Fprintf(stderr, "praxis provider refresh: persist models: %v\n", dErr)
				return ExitError
			}
		}
		if quotaFile != "" || modelsFile == "" {
			qsnap, qErr := qobs.ObserveQuota(ctx)
			if err := store.SaveQuotaSnapshot(ctx, qsnap); err != nil {
				fmt.Fprintf(stderr, "praxis provider refresh: persist quota: %v\n", err)
				return ExitError
			}
			report["quota_snapshot_id"] = qsnap.SnapshotID
			report["quota_parse_status"] = qsnap.ParseStatus
			report["quota_buckets"] = len(qsnap.Buckets)
			if qErr != nil {
				report["quota_error"] = qErr.Error()
			}
		}

		if asJSON {
			_ = encodeJSONIndented(stdout, report)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Provider refresh (%s) concluído sem inferências.\n", providerID)
		return ExitOK

	default:
		fmt.Fprintf(stderr, "praxis provider: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}

func runModel(args []string, dbPath string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Uso: praxis model <list|show|history|recommend> [flags]")
		return ExitOK
	}
	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "list":
		fs := flag.NewFlagSet("praxis model list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			providerID     string
			includeRemoved bool
			asJSON         bool
		)
		fs.StringVar(&providerID, "provider", "", "filtra por provedor")
		fs.BoolVar(&includeRemoved, "include-removed", false, "inclui registros históricos de modelos removidos")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis model list: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis model list: %v\n", err)
			return ExitError
		}
		defer store.Close()

		models, err := store.ListModels(ctx, providerID, includeRemoved)
		if err != nil {
			fmt.Fprintf(stderr, "praxis model list: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, models)
			return ExitOK
		}
		if len(models) == 0 {
			fmt.Fprintln(stdout, "Nenhum modelo registrado no catálogo.")
			return ExitOK
		}
		for _, m := range models {
			fmt.Fprintf(stdout, "  %-16s | %-30s | state=%-17s | group=%-22s | conf=%s\n",
				m.ProviderID, m.ModelID, m.AvailabilityState, m.QuotaGroup, m.Confidence)
		}
		return ExitOK

	case "show":
		fs := flag.NewFlagSet("praxis model show", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			providerID string
			modelID    string
			asJSON     bool
		)
		fs.StringVar(&providerID, "provider", "antigravity-cli", "identificador do provedor")
		fs.StringVar(&modelID, "id", "", "identificador exato do modelo")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(modelID) == "" {
			fmt.Fprintln(stderr, "praxis model show: informe -id <model_id>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis model show: %v\n", err)
			return ExitError
		}
		defer store.Close()

		m, ok, err := store.GetModel(ctx, providerID, modelID)
		if err != nil {
			fmt.Fprintf(stderr, "praxis model show: %v\n", err)
			return ExitError
		}
		if !ok {
			fmt.Fprintf(stderr, "praxis model show: modelo %q não encontrado para %q\n", modelID, providerID)
			return ExitError
		}
		eff, _ := store.SummarizeModelEfficiency(ctx, providerID, modelID)
		out := map[string]any{"model": m, "efficiency": eff}
		if asJSON {
			_ = encodeJSONIndented(stdout, out)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Model: %s/%s (%s)\n  state=%s | family=%s | group=%s | confidence=%s | isolated=%s\n  confirmed_runs=%d | approved=%d | approval_rate=%.2f\n",
			m.ProviderID, m.ModelID, m.DisplayName, m.AvailabilityState, m.Family, m.QuotaGroup, m.Confidence, m.IsolatedCompat,
			eff.ConfirmedRuns, eff.ApprovedTechnicalRuns, eff.ApprovalRate)
		return ExitOK

	case "history":
		fs := flag.NewFlagSet("praxis model history", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			providerID string
			modelID    string
			asJSON     bool
		)
		fs.StringVar(&providerID, "provider", "", "filtra por provedor")
		fs.StringVar(&modelID, "model", "", "filtra por modelo")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis model history: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis model history: %v\n", err)
			return ExitError
		}
		defer store.Close()

		recs, err := store.ListModelPerformance(ctx, providerID, modelID)
		if err != nil {
			fmt.Fprintf(stderr, "praxis model history: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, recs)
			return ExitOK
		}
		if len(recs) == 0 {
			fmt.Fprintln(stdout, "Nenhum registro de desempenho encontrado.")
			return ExitOK
		}
		for _, r := range recs {
			fmt.Fprintf(stdout, "  %s | task=%s | req=%s | obs=%s (confirmed=%v) | verdict=%s | tokens=%d\n",
				r.RecordedAt.UTC().Format(time.RFC3339), r.TaskID, r.RequestedModel, r.ObservedModel, r.IdentityConfirmed, r.TechnicalVerdict, r.TotalTokens)
		}
		return ExitOK

	case "recommend":
		fs := flag.NewFlagSet("praxis model recommend", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			providerID      string
			projectID       string
			taskID          string
			title           string
			objective       string
			kindStr         string
			scopeCSV        string
			valProfile      string
			riskLevel       string
			opProfileStr    string
			finModeStr      string
			explicitModel   string
			effort          string
			catOverride     string
			requireEvidence bool
			asJSON          bool
		)
		fs.StringVar(&providerID, "provider", "", "filtra por provedor")
		fs.StringVar(&projectID, "project", "", "ID do projeto cadastrado (opcional)")
		fs.StringVar(&taskID, "task", "", "ID da tarefa cadastrada (opcional)")
		fs.StringVar(&title, "title", "", "título da tarefa")
		fs.StringVar(&objective, "objective", "", "objetivo da tarefa")
		fs.StringVar(&kindStr, "kind", "agent", "tipo da tarefa (agent|deterministic)")
		fs.StringVar(&scopeCSV, "scope", "", "escopo separado por vírgula")
		fs.StringVar(&valProfile, "profile", "", "perfil de validação (go|python|documentation)")
		fs.StringVar(&riskLevel, "risk", "", "risco observável (low|medium|high|critical)")
		fs.StringVar(&opProfileStr, "op-profile", "balanced", "perfil operacional (economy|balanced|performance|maximum_quality|overnight)")
		fs.StringVar(&finModeStr, "financial-mode", string(provider.FinancialModeUnknown), "modo financeiro verificado (unknown|existing_subscription|...)")
		fs.StringVar(&explicitModel, "explicit-model", "", "modelo explícito opcional")
		fs.StringVar(&effort, "effort", "", "esforço explícito opcional para checagem de conflito")
		fs.StringVar(&catOverride, "category-override", "", "override explícito de categoria T0..T4")
		fs.BoolVar(&requireEvidence, "require-evidence", true, "exige histórico observado para recomendação automática")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis model recommend: %v\n", err)
			return ExitUsage
		}

		opProfile, err := selector.ParseOperationalProfile(opProfileStr)
		if err != nil {
			fmt.Fprintf(stderr, "praxis model recommend: %v\n", err)
			return ExitUsage
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis model recommend: %v\n", err)
			return ExitError
		}
		defer store.Close()

		clsIn := selector.TaskClassificationInput{
			TaskKind:          task.Kind(kindStr),
			Title:             title,
			Objective:         objective,
			Scope:             splitCSV(scopeCSV),
			ValidationProfile: valProfile,
			RiskLevel:         riskLevel,
			UserOverride:      selector.TaskCategory(strings.ToUpper(strings.TrimSpace(catOverride))),
		}
		authLvl := task.AuthLevelDevLocal
		maxAuthLvl := task.AuthLevelDevLocal

		if taskID != "" {
			if t, tErr := store.Get(ctx, taskID); tErr == nil {
				clsIn.TaskKind = t.Kind
				if clsIn.Title == "" {
					clsIn.Title = t.Title
				}
				if clsIn.Objective == "" {
					clsIn.Objective = t.Objective
				}
				if len(clsIn.Scope) == 0 {
					clsIn.Scope = t.Scope
				}
				if clsIn.ValidationProfile == "" {
					clsIn.ValidationProfile = t.ValidationProfile
				}
				if explicitModel == "" {
					explicitModel = t.RequestedModel
				}
				if projectID == "" {
					projectID = t.ProjectID
				}
				authLvl = t.AuthLevel
			}
		}
		if projectID != "" {
			if p, pErr := store.GetProject(ctx, projectID); pErr == nil {
				maxAuthLvl = p.MaxAuthLevel
				clsIn.ProtectedScopes = p.ProtectedScopes
				if providerID == "" {
					providerID = p.DefaultProvider
				}
				if explicitModel == "" {
					explicitModel = p.DefaultModel
				}
			}
		}

		cls := selector.ClassifyTask(clsIn)
		catalog, _ := store.ListModels(ctx, providerID, true)
		quotas, _ := store.LatestQuotaObservations(ctx, providerID)
		qStatus := ""
		if snaps, sErr := store.ListProviderSnapshots(ctx, providerID, "quota", 1); sErr == nil && len(snaps) > 0 {
			qStatus = snaps[0].ParseStatus
		}
		perfMap := make(map[string]provider.ModelEfficiencySummary)
		for _, m := range catalog {
			if sum, sErr := store.SummarizeModelEfficiency(ctx, m.ProviderID, m.ModelID); sErr == nil {
				perfMap[m.ProviderID+"/"+m.ModelID] = sum
			}
		}

		pol := selector.DefaultSelectionPolicy()
		pol.Profile = opProfile
		pol.FinancialMode = provider.FinancialAccessMode(strings.TrimSpace(finModeStr))
		pol.ExplicitEffort = effort
		pol.RequireObservedEvidence = requireEvidence
		pol.RequireFreshQuota = len(quotas) > 0

		dec := selector.SelectModel(selector.SelectionInput{
			Now:                 time.Now().UTC(),
			TaskID:              taskID,
			ProjectID:           projectID,
			ProviderFilter:      providerID,
			Classification:      cls,
			ExplicitModel:       explicitModel,
			Catalog:             catalog,
			Quotas:              quotas,
			QuotaSnapshotStatus: qStatus,
			Performance:         perfMap,
			Policy:              pol,
			AuthLevel:           authLvl,
			MaxAuthLevel:        maxAuthLvl,
		})

		payload := map[string]any{
			"dry_run":        true,
			"classification": cls,
			"decision":       dec,
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, payload)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Dry-run recommendation | category=%s (needs_ai=%v, uncertain=%v) | profile=%s\n  recommended=%s | confidence=%s | human_approval=%v\n  reason=%s\n  decision_hash=%s\n",
			cls.Category, cls.NeedsAI, cls.Uncertain, dec.Profile, dec.RecommendedModel, dec.Confidence, dec.RequiresHumanApproval, dec.Reason, dec.DecisionHash)
		return ExitOK

	default:
		fmt.Fprintf(stderr, "praxis model: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}

func runQuota(args []string, dbPath string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Uso: praxis quota <status|refresh> [flags]")
		return ExitOK
	}
	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "status":
		fs := flag.NewFlagSet("praxis quota status", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			providerID string
			asJSON     bool
		)
		fs.StringVar(&providerID, "provider", "", "filtra por provedor")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis quota status: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis quota status: %v\n", err)
			return ExitError
		}
		defer store.Close()

		obs, err := store.LatestQuotaObservations(ctx, providerID)
		if err != nil {
			fmt.Fprintf(stderr, "praxis quota status: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, obs)
			return ExitOK
		}
		if len(obs) == 0 {
			fmt.Fprintln(stdout, "Nenhuma observação de cota registrada.")
			return ExitOK
		}
		for _, q := range obs {
			remStr := "unknown"
			if q.RemainingPercent != nil {
				remStr = fmt.Sprintf("%.1f%%", *q.RemainingPercent)
			}
			resetStr := "unknown"
			if q.ResetAt != nil {
				resetStr = q.ResetAt.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(stdout, "  %-16s | %-22s | win=%-7s | rem=%-8s | disabled=%-5v | reset=%s | validity=%s\n",
				q.ProviderID, q.QuotaGroup, q.Window, remStr, q.Disabled, resetStr, q.Validity)
		}
		return ExitOK

	case "refresh":
		// Reutiliza o mesmo fluxo sem inferência de `praxis provider refresh` focado em cotas.
		return runProvider(append([]string{"refresh"}, rest...), dbPath, stdout, stderr)

	default:
		fmt.Fprintf(stderr, "praxis quota: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}
