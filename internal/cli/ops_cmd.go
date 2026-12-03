package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"praxis/internal/config"
	"praxis/internal/provider"
	"praxis/internal/scheduler"
	"praxis/internal/selector"
	"praxis/internal/storage"
	"praxis/internal/task"
)

func runGrant(args []string, dbPath string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Uso: praxis grant <create|list|show|revoke> [flags]")
		return ExitOK
	}
	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "create":
		fs := flag.NewFlagSet("praxis grant create", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id              string
			projectID       string
			authorizedBy    string
			maxAuth         int
			scopesCSV       string
			protScopesCSV   string
			providersCSV    string
			modelsCSV       string
			selProfile      string
			kindsCSV        string
			winStart        string
			winEnd          string
			tz              string
			expiresIn       time.Duration
			maxAICalls      int
			maxTasks        int
			maxDuration     time.Duration
			maxContextBytes int
			finMode         string
			promoPolicy     string
			contractOK      bool
			risksCSV        string
			asJSON          bool
		)
		fs.StringVar(&id, "id", "", "identificador único da concessão")
		fs.StringVar(&projectID, "project", "", "ID do projeto autorizado")
		fs.StringVar(&authorizedBy, "authorized-by", "", "identidade do autorizador humano")
		fs.IntVar(&maxAuth, "max-auth", int(task.AuthLevelDevLocal), "nível máximo de autorização (0..4)")
		fs.StringVar(&scopesCSV, "scopes", "", "escopos permitidos separados por vírgula")
		fs.StringVar(&protScopesCSV, "protected-scopes", "", "escopos protegidos adicionais")
		fs.StringVar(&providersCSV, "providers", "antigravity-cli", "provedores autorizados separados por vírgula")
		fs.StringVar(&modelsCSV, "models", "", "modelos específicos autorizados (opcional)")
		fs.StringVar(&selProfile, "profile", "overnight", "perfil operacional de seleção")
		fs.StringVar(&kindsCSV, "kinds", "deterministic,agent", "tipos de tarefas permitidos")
		fs.StringVar(&winStart, "window-start", "23:00", "início da janela (HH:MM)")
		fs.StringVar(&winEnd, "window-end", "07:00", "fim da janela (HH:MM)")
		fs.StringVar(&tz, "timezone", "America/Sao_Paulo", "fuso horário IANA")
		fs.DurationVar(&expiresIn, "expires-in", 24*time.Hour, "prazo finito de expiração da concessão")
		fs.IntVar(&maxAICalls, "max-ai-calls", 10, "número máximo de chamadas reais de IA")
		fs.IntVar(&maxTasks, "max-tasks", 20, "número máximo de tarefas")
		fs.DurationVar(&maxDuration, "max-duration", 8*time.Hour, "duração máxima")
		fs.IntVar(&maxContextBytes, "max-context-bytes", 128*1024, "limite de contexto em bytes")
		fs.StringVar(&finMode, "financial-mode", string(provider.FinancialModeUnknown), "regime financeiro (unknown|existing_subscription)")
		fs.StringVar(&promoPolicy, "promotion-policy", string(scheduler.PromotionHumanApprovalRequired), "política de promoção explícita")
		fs.BoolVar(&contractOK, "contractual-confirmed", false, "confirmação explícita do titular quanto à compatibilidade contratual")
		fs.StringVar(&risksCSV, "accepted-risks", "", "riscos explicitamente aceitos separados por vírgula")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprintln(stdout, "Uso: praxis grant create [flags]")
				fs.SetOutput(stdout)
				fs.PrintDefaults()
				return ExitOK
			}
			fmt.Fprintf(stderr, "praxis grant create: %v\n", err)
			return ExitUsage
		}
		if strings.TrimSpace(projectID) == "" || strings.TrimSpace(authorizedBy) == "" {
			fmt.Fprintln(stderr, "praxis grant create: informe -project <id> e -authorized-by <usuario> (use -help para listar opções)")
			return ExitUsage
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis grant create: %v\n", err)
			return ExitError
		}
		defer store.Close()

		proj, err := store.GetProject(ctx, projectID)
		if err != nil {
			fmt.Fprintf(stderr, "praxis grant create: %v\n", err)
			return ExitError
		}
		now := time.Now().UTC()
		if strings.TrimSpace(id) == "" {
			id = fmt.Sprintf("grant-%s-%d", proj.ID, now.UnixNano())
		}
		var kinds []task.Kind
		for _, k := range splitCSV(kindsCSV) {
			kinds = append(kinds, task.Kind(k))
		}
		pol, err := scheduler.ParsePromotionPolicy(promoPolicy)
		if err != nil {
			fmt.Fprintf(stderr, "praxis grant create: %v\n", err)
			return ExitUsage
		}
		opProf, err := selector.ParseOperationalProfile(selProfile)
		if err != nil {
			fmt.Fprintf(stderr, "praxis grant create: %v\n", err)
			return ExitUsage
		}
		g := scheduler.OperationalGrant{
			ID:                         id,
			ProjectID:                  proj.ID,
			AuthorizedBy:               strings.TrimSpace(authorizedBy),
			MaxAuthLevel:               task.AuthLevel(maxAuth),
			AllowedScopes:              splitCSV(scopesCSV),
			ProtectedScopes:            splitCSV(protScopesCSV),
			AuthorizedProviders:        splitCSV(providersCSV),
			AuthorizedModels:           splitCSV(modelsCSV),
			SelectionPolicy:            opProf,
			AllowedTaskKinds:           kinds,
			WindowStart:                winStart,
			WindowEnd:                  winEnd,
			Timezone:                   tz,
			ExpiresAt:                  now.Add(expiresIn),
			MaxRealAICalls:             maxAICalls,
			MaxTasks:                   maxTasks,
			MaxDuration:                maxDuration,
			MaxContextBytes:            maxContextBytes,
			FinancialMode:              provider.FinancialAccessMode(strings.TrimSpace(finMode)),
			PaidFallbackAllowed:        false,
			ContractualCompatibilityOK: contractOK,
			PromotionPolicy:            pol,
			AcceptedRisks:              splitCSV(risksCSV),
			CreatedAt:                  now,
			UpdatedAt:                  now,
		}
		if err := scheduler.ValidateGrant(g, proj, now); err != nil {
			fmt.Fprintf(stderr, "praxis grant create: %v\n", err)
			return ExitError
		}
		g.GrantHash = scheduler.ComputeGrantHash(g)
		if err := store.SaveGrant(ctx, g); err != nil {
			fmt.Fprintf(stderr, "praxis grant create: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, g)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Grant %s criado (project=%s, max_auth=N%d, max_ai_calls=%d, promotion=%s, hash=%s)\n",
			g.ID, g.ProjectID, g.MaxAuthLevel, g.MaxRealAICalls, g.PromotionPolicy, shortHash(g.GrantHash))
		return ExitOK

	case "list":
		fs := flag.NewFlagSet("praxis grant list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			projectID string
			asJSON    bool
		)
		fs.StringVar(&projectID, "project", "", "filtra por projeto")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis grant list: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis grant list: %v\n", err)
			return ExitError
		}
		defer store.Close()
		grants, err := store.ListGrants(ctx, projectID)
		if err != nil {
			fmt.Fprintf(stderr, "praxis grant list: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, grants)
			return ExitOK
		}
		for _, g := range grants {
			fmt.Fprintf(stdout, "  %-24s | project=%-12s | N%d | ai=%d | revoked=%v | expires=%s\n",
				g.ID, g.ProjectID, g.MaxAuthLevel, g.MaxRealAICalls, g.Revoked, g.ExpiresAt.UTC().Format(time.RFC3339))
		}
		return ExitOK

	case "show":
		fs := flag.NewFlagSet("praxis grant show", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id     string
			asJSON bool
		)
		fs.StringVar(&id, "id", "", "ID da concessão")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis grant show: informe -id <grant_id>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis grant show: %v\n", err)
			return ExitError
		}
		defer store.Close()
		g, ok, err := store.GetGrant(ctx, id)
		if err != nil || !ok {
			fmt.Fprintf(stderr, "praxis grant show: concessão %q não encontrada\n", id)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, g)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Grant %s | project=%s | by=%s | N%d | revoked=%v | promotion=%s | hash=%s\n",
			g.ID, g.ProjectID, g.AuthorizedBy, g.MaxAuthLevel, g.Revoked, g.PromotionPolicy, g.GrantHash)
		return ExitOK

	case "revoke":
		fs := flag.NewFlagSet("praxis grant revoke", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id     string
			reason string
			asJSON bool
		)
		fs.StringVar(&id, "id", "", "ID da concessão")
		fs.StringVar(&reason, "reason", "revoked by operator", "motivo da revogação")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis grant revoke: informe -id <grant_id>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis grant revoke: %v\n", err)
			return ExitError
		}
		defer store.Close()
		g, err := store.RevokeGrant(ctx, id, reason, time.Now().UTC())
		if err != nil {
			fmt.Fprintf(stderr, "praxis grant revoke: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, g)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Grant %s revogado (%s).\n", g.ID, g.RevokeReason)
		return ExitOK

	default:
		fmt.Fprintf(stderr, "praxis grant: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}

func runSchedule(args []string, appPaths config.AppPaths, dbPath string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Uso: praxis schedule <configure|status|run|pause|resume> [flags]")
		return ExitOK
	}
	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "configure":
		fs := flag.NewFlagSet("praxis schedule configure", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			configFile  string
			tz          string
			winStart    string
			winEnd      string
			minQuota    float64
			maxAICalls  int
			profile     string
			promoPolicy string
			asJSON      bool
		)
		def := scheduler.DefaultScheduleConfig()
		fs.StringVar(&configFile, "config-file", "", "arquivo JSON de configuração do agendador")
		fs.StringVar(&tz, "timezone", def.Timezone, "fuso horário IANA")
		fs.StringVar(&winStart, "window-start", def.WindowStart, "início da janela (HH:MM)")
		fs.StringVar(&winEnd, "window-end", def.WindowEnd, "fim da janela (HH:MM)")
		fs.Float64Var(&minQuota, "min-quota", def.MinimumQuotaRemainingPercent, "reserva mínima de cota (%)")
		fs.IntVar(&maxAICalls, "max-ai-calls", def.MaxAICalls, "máximo de chamadas reais de IA por janela")
		fs.StringVar(&profile, "profile", string(def.Profile), "perfil operacional")
		fs.StringVar(&promoPolicy, "promotion-policy", string(def.PromotionPolicy), "política de promoção")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis schedule configure: %v\n", err)
			return ExitUsage
		}

		cfg := def
		if strings.TrimSpace(configFile) != "" {
			raw, err := os.ReadFile(configFile)
			if err != nil {
				fmt.Fprintf(stderr, "praxis schedule configure: read config-file: %v\n", err)
				return ExitError
			}
			if err := json.Unmarshal(raw, &cfg); err != nil {
				fmt.Fprintf(stderr, "praxis schedule configure: parse json: %v\n", err)
				return ExitUsage
			}
		} else {
			cfg.Timezone = tz
			cfg.WindowStart = winStart
			cfg.WindowEnd = winEnd
			cfg.MinimumQuotaRemainingPercent = minQuota
			cfg.MaxAICalls = maxAICalls
			cfg.Profile = selector.OperationalProfile(profile)
			cfg.PromotionPolicy = scheduler.PromotionPolicy(promoPolicy)
		}
		if err := cfg.Validate(); err != nil {
			fmt.Fprintf(stderr, "praxis schedule configure: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis schedule configure: %v\n", err)
			return ExitError
		}
		defer store.Close()
		if err := store.SaveScheduleConfig(ctx, cfg); err != nil {
			fmt.Fprintf(stderr, "praxis schedule configure: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, cfg)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Schedule configurado (%s %s-%s, min_quota=%.0f%%, max_ai_calls=%d, profile=%s; nenhum daemon iniciado automaticamente).\n",
			cfg.Timezone, cfg.WindowStart, cfg.WindowEnd, cfg.MinimumQuotaRemainingPercent, cfg.MaxAICalls, cfg.Profile)
		return ExitOK

	case "status":
		fs := flag.NewFlagSet("praxis schedule status", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			nowStr string
			asJSON bool
		)
		fs.StringVar(&nowStr, "now", "", "relógio simulado RFC3339 opcional")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis schedule status: %v\n", err)
			return ExitUsage
		}
		now := time.Now().UTC()
		if strings.TrimSpace(nowStr) != "" {
			if parsed, err := time.Parse(time.RFC3339, nowStr); err == nil {
				now = parsed
			}
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis schedule status: %v\n", err)
			return ExitError
		}
		defer store.Close()
		cfg, configured, _ := store.GetScheduleConfig(ctx)
		win := cfg.EvaluateWindow(now, 0)
		out := map[string]any{"configured": configured, "config": cfg, "window": win}
		if asJSON {
			_ = encodeJSONIndented(stdout, out)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Schedule | configured=%v | paused=%v | window_allowed=%v | key=%s | remaining=%s | reason=%s\n",
			configured, cfg.Paused, win.Allowed, win.WindowKey, win.Remaining.Round(time.Second), win.Reason)
		return ExitOK

	case "pause":
		fs := flag.NewFlagSet("praxis schedule pause", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			reason string
			asJSON bool
		)
		fs.StringVar(&reason, "reason", "paused by operator", "motivo da pausa")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis schedule pause: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis schedule pause: %v\n", err)
			return ExitError
		}
		defer store.Close()
		cfg, _, _ := store.GetScheduleConfig(ctx)
		cfg.Paused = true
		cfg.PauseReason = reason
		_ = store.SaveScheduleConfig(ctx, cfg)
		if asJSON {
			_ = encodeJSONIndented(stdout, cfg)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Schedule pausado (%s).\n", reason)
		return ExitOK

	case "resume":
		fs := flag.NewFlagSet("praxis schedule resume", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var asJSON bool
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis schedule resume: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis schedule resume: %v\n", err)
			return ExitError
		}
		defer store.Close()
		cfg, _, _ := store.GetScheduleConfig(ctx)
		cfg.Paused = false
		cfg.PauseReason = ""
		_ = store.SaveScheduleConfig(ctx, cfg)
		if asJSON {
			_ = encodeJSONIndented(stdout, cfg)
			return ExitOK
		}
		fmt.Fprintln(stdout, "Schedule retomado.")
		return ExitOK

	case "run":
		fs := flag.NewFlagSet("praxis schedule run", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			dryRun                 bool
			once                   bool
			grantID                string
			execMode               string
			dedicatedHome          string
			image                  string
			imageDigest            string
			authorizeRealInference bool
			confirmNoPaidFallback  bool
			authorizeFingerprint   string
			acceptRisks            string
			verifyConfinement      bool
			nowStr                 string
			simulatedAgent         bool
			supervisorRoot         string
			asJSON                 bool
		)
		fs.BoolVar(&dryRun, "dry-run", false, "avalia elegibilidade e bloqueios sem executar tarefas")
		fs.BoolVar(&once, "once", false, "executa no máximo uma tarefa")
		fs.StringVar(&grantID, "grant", "", "ID da concessão operacional autorizada")
		fs.StringVar(&execMode, "mode", "supervised", "modalidade de execução (supervised|unattended)")
		fs.StringVar(&dedicatedHome, "dedicated-home", "", "perfil dedicado do provedor (nunca HOME real)")
		fs.StringVar(&image, "image", "", "imagem OCI do container Podman rootless")
		fs.StringVar(&imageDigest, "image-digest", "", "digest SHA-256 esperado da imagem OCI")
		fs.BoolVar(&authorizeRealInference, "authorize-real-inference", false, "autorização explícita para execução real")
		fs.BoolVar(&confirmNoPaidFallback, "confirm-no-paid-fallback", false, "confirmação financeira explícita")
		fs.StringVar(&authorizeFingerprint, "authorize-fingerprint", "", "fingerprint exato do dry-run")
		fs.StringVar(&acceptRisks, "accept-risks", "", "riscos residuais aceitos separados por vírgula")
		fs.BoolVar(&verifyConfinement, "verify-confinement", false, "em -dry-run, executa verificação ativa offline de confinamento (zero inferência)")
		fs.StringVar(&nowStr, "now", "", "relógio simulado RFC3339 opcional")
		fs.BoolVar(&simulatedAgent, "simulated-agent", false, "executa tarefas de agente em modo simulado")
		fs.StringVar(&supervisorRoot, "supervisor-root", ".", "diretório raiz do Praxis")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis schedule run: %v\n", err)
			return ExitUsage
		}
		now := time.Now().UTC()
		if strings.TrimSpace(nowStr) != "" {
			if parsed, err := time.Parse(time.RFC3339, nowStr); err == nil {
				now = parsed
			}
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis schedule run: %v\n", err)
			return ExitError
		}
		cfg, _, _ := store.GetScheduleConfig(ctx)
		win := cfg.EvaluateWindow(now, 0)
		tasks, _ := store.List(ctx)
		quotas, _ := store.LatestQuotaObservations(ctx, "")
		catalog, _ := store.ListModels(ctx, "", false)
		modelQuotaGroup := make(map[string]string, len(catalog))
		for _, cm := range catalog {
			if cm.QuotaGroup != "" {
				modelQuotaGroup[cm.ModelID] = cm.QuotaGroup
			}
		}
		var grant *scheduler.OperationalGrant
		if strings.TrimSpace(grantID) != "" {
			if g, ok, _ := store.GetGrant(ctx, grantID); ok {
				grant = &g
			}
		}
		_ = store.Close()

		type taskEval struct {
			TaskID   string `json:"task_id"`
			Kind     string `json:"kind"`
			Eligible bool   `json:"eligible"`
			Reason   string `json:"reason"`
		}
		var evals []taskEval
		byID := make(map[string]task.Task, len(tasks))
		for _, t := range tasks {
			byID[t.ID] = t
		}
		for _, t := range tasks {
			if t.State != task.StateReady && t.State != task.StatePending {
				continue
			}
			if !win.Allowed {
				evals = append(evals, taskEval{TaskID: t.ID, Kind: string(t.Kind), Eligible: false, Reason: win.Reason})
				continue
			}
			if !isQueueEligible(t, byID) {
				evals = append(evals, taskEval{TaskID: t.ID, Kind: string(t.Kind), Eligible: false, Reason: "waiting_dependencies"})
				continue
			}
			if t.Kind == task.KindAgent {
				if !simulatedAgent && grant == nil {
					evals = append(evals, taskEval{TaskID: t.ID, Kind: string(t.Kind), Eligible: false, Reason: "missing_operational_grant"})
					continue
				}
				if strings.TrimSpace(execMode) == "unattended" && grant != nil {
					if gWin := grant.EvaluateWindow(now); !gWin.Allowed {
						evals = append(evals, taskEval{TaskID: t.ID, Kind: string(t.Kind), Eligible: false, Reason: "grant_window_closed: " + gWin.Reason})
						continue
					}
				}
				if len(quotas) > 0 {
					qGroup := modelQuotaGroup[t.RequestedModel]
					if qGroup == "" {
						qGroup = quotas[0].QuotaGroup
					}
					qg := scheduler.EvaluateQuotaGate(now, qGroup, quotas, 15*time.Minute, cfg.MinimumQuotaRemainingPercent, cfg.MinQuotaPollInterval)
					if !qg.Allowed {
						evals = append(evals, taskEval{TaskID: t.ID, Kind: string(t.Kind), Eligible: false, Reason: qg.Reason})
						continue
					}
				}
			}
			evals = append(evals, taskEval{TaskID: t.ID, Kind: string(t.Kind), Eligible: true, Reason: "eligible_in_window"})
		}

		if dryRun || !win.Allowed {
			out := map[string]any{"dry_run": dryRun, "window": win, "evaluations": evals}
			if asJSON {
				_ = encodeJSONIndented(stdout, out)
				return ExitOK
			}
			fmt.Fprintf(stdout, "Schedule run (dry_run=%v, window_allowed=%v): %d tarefa(s) avaliada(s).\n", dryRun, win.Allowed, len(evals))
			for _, e := range evals {
				fmt.Fprintf(stdout, "  - %s (%s): eligible=%v (%s)\n", e.TaskID, e.Kind, e.Eligible, e.Reason)
			}
			return ExitOK
		}

		// Delega execução real/simulada para a fila existente (nunca contorna verificações de queue run).
		qArgs := []string{"run", "-supervisor-root", supervisorRoot}
		if once {
			qArgs = append(qArgs, "-once")
		}
		if simulatedAgent {
			qArgs = append(qArgs, "-simulated-agent")
		}
		if strings.TrimSpace(grantID) != "" {
			qArgs = append(qArgs, "-grant", grantID)
		}
		if strings.TrimSpace(execMode) != "" {
			qArgs = append(qArgs, "-mode", execMode)
		}
		if strings.TrimSpace(dedicatedHome) != "" {
			qArgs = append(qArgs, "-dedicated-home", dedicatedHome)
		}
		if strings.TrimSpace(image) != "" {
			qArgs = append(qArgs, "-image", image)
		}
		if strings.TrimSpace(imageDigest) != "" {
			qArgs = append(qArgs, "-image-digest", imageDigest)
		}
		if authorizeRealInference {
			qArgs = append(qArgs, "-authorize-real-inference")
		}
		if confirmNoPaidFallback {
			qArgs = append(qArgs, "-confirm-no-paid-fallback")
		}
		if strings.TrimSpace(authorizeFingerprint) != "" {
			qArgs = append(qArgs, "-authorize-fingerprint", authorizeFingerprint)
		}
		if strings.TrimSpace(acceptRisks) != "" {
			qArgs = append(qArgs, "-accept-risks", acceptRisks)
		}
		if verifyConfinement {
			qArgs = append(qArgs, "-verify-confinement")
		}
		if asJSON {
			qArgs = append(qArgs, "-json")
		}
		return runQueue(qArgs, appPaths, dbPath, stdout, stderr)

	default:
		fmt.Fprintf(stderr, "praxis schedule: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}

func runReport(args []string, dbPath string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "Uso: praxis report <daily|show> [flags]")
		return ExitOK
	}
	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "daily":
		fs := flag.NewFlagSet("praxis report daily", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			windowKey string
			format    string
			save      bool
		)
		fs.StringVar(&windowKey, "window", time.Now().UTC().Format("2006-01-02"), "chave da janela operacional")
		fs.StringVar(&format, "format", "markdown", "formato de saída (text|markdown|json)")
		fs.BoolVar(&save, "save", true, "persiste o relatório gerado no SQLite")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis report daily: %v\n", err)
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis report daily: %v\n", err)
			return ExitError
		}
		defer store.Close()

		tasks, _ := store.List(ctx)
		reservations, _ := store.ListReservations(ctx, "")
		perf, _ := store.ListModelPerformance(ctx, "", "")
		quotas, _ := store.LatestQuotaObservations(ctx, "")

		now := time.Now().UTC()
		rep := scheduler.DailyReport{
			ReportID:    fmt.Sprintf("daily-%s-%d", windowKey, now.UnixNano()),
			WindowKey:   windowKey,
			GeneratedAt: now,
			QuotaAfter:  make(map[string]string),
		}
		var totalDurMS int64
		reqModels := map[string]bool{}
		obsModels := map[string]bool{}

		for _, t := range tasks {
			rep.TasksPlanned++
			if t.State != task.StatePending && t.State != task.StateReady {
				rep.TasksExecuted++
			}
			if t.Kind == task.KindDeterministic && t.State == task.StateSucceeded {
				rep.DeterministicTasks++
				if t.Result != nil && t.Result.Duration > 0 {
					totalDurMS += t.Result.Duration.Milliseconds()
				}
			}
			if t.State == task.StateAwaitingApproval {
				rep.CandidatesApproved++
				rep.PendingApprovals = append(rep.PendingApprovals, t.ID)
			}
			if t.State == task.StateFailed {
				rep.CandidatesRejected++
				rep.Failures = append(rep.Failures, fmt.Sprintf("%s: %s", t.ID, t.OperationalOutcome))
			}
			if t.State == task.StateBlocked {
				rep.InterruptionReasons = append(rep.InterruptionReasons, fmt.Sprintf("%s: %s", t.ID, t.BlockReason))
			}
			for _, ref := range t.EvidenceRefs {
				if strings.HasPrefix(ref, "integrated_commit:") {
					rep.IntegratedCommits = append(rep.IntegratedCommits, strings.TrimPrefix(ref, "integrated_commit:"))
				}
			}
		}
		for _, r := range reservations {
			if r.State == scheduler.ReservationUncertainConsumed {
				rep.UncertainAICalls++
			} else if r.Simulated {
				rep.SimulatedAICalls++
			} else if r.State == scheduler.ReservationConfirmedConsumed {
				rep.RealAICalls++
			}
		}
		for _, p := range perf {
			if p.RequestedModel != "" {
				reqModels[p.RequestedModel] = true
			}
			if p.ObservedModel != "" {
				obsModels[p.ObservedModel] = true
			}
			if p.TokensObserved {
				rep.ReportedInputTokens += p.InputTokens
				rep.ReportedOutputTokens += p.OutputTokens
				rep.ReportedThinkingTokens += p.ThinkingTokens
				rep.ReportedTotalTokens += p.TotalTokens
				rep.ProviderCacheRead += p.CacheReadTokens
			}
			totalDurMS += p.DurationMS
		}
		for m := range reqModels {
			rep.RequestedModels = append(rep.RequestedModels, m)
		}
		for m := range obsModels {
			rep.ObservedModels = append(rep.ObservedModels, m)
		}
		for _, q := range quotas {
			if q.RemainingPercent != nil {
				rep.QuotaAfter[q.QuotaGroup+"/"+q.Window] = fmt.Sprintf("%.1f%%", *q.RemainingPercent)
			} else {
				rep.QuotaAfter[q.QuotaGroup+"/"+q.Window] = "unknown"
			}
		}
		rep.TotalDuration = (time.Duration(totalDurMS) * time.Millisecond).String()
		if len(rep.PendingApprovals) > 0 {
			rep.NextActions = append(rep.NextActions, fmt.Sprintf("Review %d candidate(s) awaiting human approval via 'praxis self-promote -dry-run'", len(rep.PendingApprovals)))
		}
		if rep.UncertainAICalls > 0 {
			rep.NextActions = append(rep.NextActions, fmt.Sprintf("Audit %d uncertain AI reservation(s) after unexpected restart", rep.UncertainAICalls))
		}
		if save {
			_ = store.SaveDailyReport(ctx, rep)
		}
		rendered, err := scheduler.RenderDailyReport(rep, format)
		if err != nil {
			fmt.Fprintf(stderr, "praxis report daily: %v\n", err)
			return ExitError
		}
		fmt.Fprint(stdout, rendered)
		return ExitOK

	case "show":
		fs := flag.NewFlagSet("praxis report show", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id     string
			format string
		)
		fs.StringVar(&id, "id", "", "ID do relatório salvo")
		fs.StringVar(&format, "format", "markdown", "formato de saída (text|markdown|json)")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis report show: informe -id <report_id>")
			return ExitUsage
		}
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis report show: %v\n", err)
			return ExitError
		}
		defer store.Close()
		rep, ok, err := store.GetDailyReport(ctx, id)
		if err != nil || !ok {
			fmt.Fprintf(stderr, "praxis report show: relatório %q não encontrado\n", id)
			return ExitError
		}
		rendered, err := scheduler.RenderDailyReport(rep, format)
		if err != nil {
			fmt.Fprintf(stderr, "praxis report show: %v\n", err)
			return ExitError
		}
		fmt.Fprint(stdout, rendered)
		return ExitOK

	default:
		fmt.Fprintf(stderr, "praxis report: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}
