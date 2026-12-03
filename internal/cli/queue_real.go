package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/config"
	"praxis/internal/isolation"
	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/scheduler"
	"praxis/internal/selector"
	"praxis/internal/selfcycle"
	"praxis/internal/storage"
	"praxis/internal/task"
	"praxis/internal/tools"
	"praxis/internal/validator"
)

// QueueRealExecOptions concentra os parâmetros explícitos e fail-closed para execução
// real supervisionada (ou dry-run real) de tarefas de agente pela fila operacional.
type QueueRealExecOptions struct {
	GrantID                string
	ExecutionMode          string // "supervised" | "unattended"
	DedicatedHomeDir       string
	Image                  string
	ImageDigest            string
	MemoryMB               int
	PIDsMax                int
	CPUs                   float64
	AuthorizeRealInference bool
	ConfirmNoPaidFallback  bool
	AuthorizeFingerprint   string
	AcceptRisksCSV         string
	DryRun                 bool
	VerifyConfinement      bool // em -dry-run, executa verificação ativa offline do backend sem iniciar inferência
	Now                    time.Time

	// Hooks opcionais exclusivos para testes de integração (nunca expostos por CLI).
	BackendOverride             isolation.ExecutionBackend
	ConfinementEvidenceOverride *selfcycle.ConfinementEvidence
	BinaryPathOverride          string
	BinaryVersionOverride       string
}

// QueueRealPreflightPlan representa a inspeção completa pré-execução real (usada em dry-run e validação).
type QueueRealPreflightPlan struct {
	TaskID                     string                          `json:"task_id"`
	ProjectID                  string                          `json:"project_id"`
	ExecutionMode              string                          `json:"execution_mode"`
	GrantID                    string                          `json:"grant_id,omitempty"`
	GrantHash                  string                          `json:"grant_hash,omitempty"`
	GrantBudgetUsed            int                             `json:"grant_budget_used"`
	GrantBudgetLimit           int                             `json:"grant_budget_limit,omitempty"`
	WindowKey                  string                          `json:"window_key,omitempty"`
	WindowBudgetUsed           int                             `json:"window_budget_used"`
	WindowBudgetLimit          int                             `json:"window_budget_limit,omitempty"`
	PlannedCategory            string                          `json:"planned_category,omitempty"`
	EffectiveCategory          string                          `json:"effective_category,omitempty"`
	RequestedTimeout           string                          `json:"requested_timeout,omitempty"`
	EffectiveTimeout           string                          `json:"effective_timeout,omitempty"`
	TimeoutSource              string                          `json:"timeout_source,omitempty"`
	StartupTimeout             string                          `json:"startup_timeout,omitempty"`
	ImplementationTimeout      string                          `json:"implementation_timeout,omitempty"`
	ValidationTimeout          string                          `json:"validation_timeout,omitempty"`
	ShutdownCleanupTimeout     string                          `json:"shutdown_cleanup_timeout,omitempty"`
	ExternalProcessTimeout     string                          `json:"external_process_timeout,omitempty"`
	TotalOperationalBudget     string                          `json:"total_operational_budget,omitempty"`
	EffectiveDeadline          string                          `json:"effective_deadline,omitempty"`
	WindowRemaining            string                          `json:"window_remaining,omitempty"`
	GrantRemaining             string                          `json:"grant_remaining,omitempty"`
	GrantMaxDuration           string                          `json:"grant_max_duration,omitempty"`
	DeadlineCompatible         bool                            `json:"deadline_compatible"`
	BaseCommit                 string                          `json:"base_commit"`
	DedicatedHomeDir           string                          `json:"dedicated_home_dir,omitempty"`
	Backend                    isolation.BackendKind           `json:"backend"`
	BackendVersion             string                          `json:"backend_version"`
	Image                      string                          `json:"image"`
	ImageDigest                string                          `json:"image_digest"`
	ProviderID                 string                          `json:"provider_id"`
	ProviderVersion            string                          `json:"provider_version"`
	BinaryPath                 string                          `json:"binary_path,omitempty"`
	BinarySHA256               string                          `json:"binary_sha256,omitempty"`
	RequestedModel             string                          `json:"requested_model"`
	EffectiveEffort            string                          `json:"effective_effort,omitempty"`
	EffectiveEffortMode        string                          `json:"effective_effort_mode"`
	ContextBundleHash          string                          `json:"context_bundle_hash"`
	PlannedPromptSHA256        string                          `json:"planned_prompt_sha256,omitempty"`
	PromptSHA256               string                          `json:"prompt_sha256"`
	PromptBytes                int                             `json:"prompt_bytes"`
	PromptStage                string                          `json:"prompt_stage,omitempty"` // "prepared_authorized" | "delivered"
	SpecFingerprint            string                          `json:"spec_fingerprint"`
	ExecutionFingerprint       string                          `json:"execution_fingerprint"`
	PreparedSanitizedArgs      []string                        `json:"prepared_sanitized_args,omitempty"`
	ConfinementCheck           selfcycle.AgentConfinementCheck `json:"confinement_check"`
	ConfinementEvidenceState   string                          `json:"confinement_evidence_state"` // valid|missing|expired|incompatible|not_verified_in_dry_run|verification_failed
	ConfinementVerifiedThisRun bool                            `json:"confinement_verified_this_run,omitempty"`
	ContributionAuth           ContributionAuthorization       `json:"contribution_auth"`
	BlockingReasons            []string                        `json:"blocking_reasons,omitempty"`
	PreConfinementBlocking     []string                        `json:"-"`
	ReadyForExecution          bool                            `json:"ready_for_execution"`
}

// ValidateDedicatedProfileDir garante que o perfil dedicado do provedor existe, é diretório real,
// não aponta para o HOME real do usuário e não se sobrepõe ao repositório-alvo nem ao supervisor.
func ValidateDedicatedProfileDir(dedicatedDir, repoDir, supervisorRoot string) (string, error) {
	if strings.TrimSpace(dedicatedDir) == "" {
		return "", fmt.Errorf("dedicated provider profile directory (-dedicated-home) is required for real execution")
	}
	abs, err := filepath.Abs(strings.TrimSpace(dedicatedDir))
	if err != nil {
		return "", fmt.Errorf("resolve dedicated profile path: %w", err)
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return "", fmt.Errorf("dedicated profile directory %q unavailable: %w", abs, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("dedicated profile directory %q cannot be a symlink", abs)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("dedicated profile path %q is not a directory", abs)
	}
	canon, err := filepath.EvalSymlinks(abs)
	if err != nil {
		canon = abs
	}
	if hostHome, hErr := os.UserHomeDir(); hErr == nil && strings.TrimSpace(hostHome) != "" {
		canonHome, _ := filepath.EvalSymlinks(hostHome)
		if canonHome == "" {
			canonHome = filepath.Clean(hostHome)
		}
		if canon == canonHome {
			return "", fmt.Errorf("dedicated profile directory cannot be the host HOME directory (%s)", canonHome)
		}
	}
	for _, forbidden := range []string{repoDir, supervisorRoot} {
		if strings.TrimSpace(forbidden) == "" {
			continue
		}
		cForb, _ := filepath.EvalSymlinks(forbidden)
		if cForb == "" {
			cForb, _ = filepath.Abs(forbidden)
		}
		if canon == cForb || strings.HasPrefix(canon, cForb+string(filepath.Separator)) || strings.HasPrefix(cForb, canon+string(filepath.Separator)) {
			return "", fmt.Errorf("dedicated profile directory %q overlaps protected path %q", canon, cForb)
		}
	}
	return canon, nil
}

// prepareRealQueueExecution prepara integralmente o preflight real de uma tarefa de agente da fila,
// reutilizando PodmanRootlessBackend, ProviderImplementerConfig, OperationalGrant, EvaluateQuotaGate,
// ProviderBinaryFingerprint e ComputeExternalExecutionFingerprintWithDocPolicy.
func prepareRealQueueExecution(
	ctx context.Context,
	store *storage.SQLiteStore,
	appPaths config.AppPaths,
	supervisorRoot string,
	proj project.Project,
	claimed *task.Task,
	profile validator.ValidationProfile,
	ctxBundle tools.ContextBundle,
	effectiveModel string,
	opts QueueRealExecOptions,
) (QueueRealPreflightPlan, selfcycle.ProviderImplementerConfig, isolation.ExecutionBackend, isolation.BackendCapabilityReport, *scheduler.OperationalGrant, *scheduler.ProviderBinaryFingerprint) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	mode := strings.TrimSpace(opts.ExecutionMode)
	if mode == "" {
		mode = "supervised"
	}
	image := strings.TrimSpace(opts.Image)
	if image == "" {
		image = selfContributeDefaultImage
	}
	imageDigest := strings.TrimSpace(opts.ImageDigest)
	if imageDigest == "" {
		imageDigest = selfContributeDefaultImageDigest
	}
	memMB := opts.MemoryMB
	if memMB <= 0 {
		memMB = 1536
	}
	pidsMax := opts.PIDsMax
	if pidsMax <= 0 {
		pidsMax = 256
	}
	cpus := opts.CPUs
	if cpus <= 0 {
		cpus = 1.5
	}

	absRepo, _ := filepath.Abs(proj.RootPath)
	canonRepo, err := filepath.EvalSymlinks(absRepo)
	if err != nil {
		canonRepo = absRepo
	}
	absSup, _ := filepath.Abs(supervisorRoot)
	canonSup, err := filepath.EvalSymlinks(absSup)
	if err != nil {
		canonSup = absSup
	}

	var blocking []string

	// 1. Resolve e valida o perfil dedicado do provedor (nunca HOME real).
	dedHome := strings.TrimSpace(opts.DedicatedHomeDir)
	if dedHome == "" {
		dedHome = filepath.Join(appPaths.ProfilesDir, "antigravity")
	}
	validHome, homeErr := ValidateDedicatedProfileDir(dedHome, canonRepo, canonSup)
	if homeErr != nil {
		blocking = append(blocking, fmt.Sprintf("perfil dedicado inválido: %v", homeErr))
	}

	// 2. Valida concessão operacional (OperationalGrant) + bloqueios financeiro e contratual.
	var grant *scheduler.OperationalGrant
	if strings.TrimSpace(opts.GrantID) == "" {
		blocking = append(blocking, "concessão operacional (-grant <id>) é obrigatória para execução real pela fila")
	} else {
		g, ok, gErr := store.GetGrant(ctx, opts.GrantID)
		if gErr != nil || !ok {
			blocking = append(blocking, fmt.Sprintf("concessão operacional %q não encontrada", opts.GrantID))
		} else {
			grant = &g
			if err := scheduler.ValidateGrantForRealInference(g, proj, *claimed, "antigravity-cli", effectiveModel, now); err != nil {
				blocking = append(blocking, fmt.Sprintf("concessão bloqueada: %v", err))
			}
			if mode == "unattended" && !g.ContractualCompatibilityOK {
				blocking = append(blocking, "execução não assistida bloqueada: compatibilidade contratual não confirmada")
			}
		}
	}

	// 3. Verifica integridade e possível rotação do binário oficial do provedor (`agy`).
	binPath := strings.TrimSpace(opts.BinaryPathOverride)
	binVer := strings.TrimSpace(opts.BinaryVersionOverride)
	var binFP *scheduler.ProviderBinaryFingerprint
	if binPath == "" {
		resolved, _, ver, rErr := resolveRealAgyBinary(ctx)
		if rErr != nil {
			blocking = append(blocking, fmt.Sprintf("executável oficial agy indisponível: %v", rErr))
		} else {
			binPath = resolved
			binVer = ver
		}
	}
	if binPath != "" {
		fp, fpErr := scheduler.InspectProviderBinary("antigravity-cli", binPath, binVer, now)
		if fpErr != nil {
			blocking = append(blocking, fmt.Sprintf("falha ao inspecionar binário do provedor: %v", fpErr))
		} else {
			binFP = &fp
			prevFP, _ := store.GetProviderBinaryFingerprint(ctx, "antigravity-cli")
			binCheck := scheduler.VerifyProviderBinaryConsistency(prevFP, fp)
			if !binCheck.Consistent {
				blocking = append(blocking, fmt.Sprintf("provider_binary_changed: %s", binCheck.Reason))
			}
		}
	}

	// 4. Verifica cotas observadas do grupo do modelo selecionado e disponibilidade de orçamento
	// (concessão individual + janela operacional) somente leitura para antecipar bloqueios já no -dry-run.
	schedCfg, _, _ := store.GetScheduleConfig(ctx)
	quotas, _ := store.LatestQuotaObservations(ctx, "antigravity-cli")
	if len(quotas) > 0 {
		qGroup := ""
		if cm, ok, _ := store.GetModel(ctx, "antigravity-cli", effectiveModel); ok && cm.QuotaGroup != "" {
			qGroup = cm.QuotaGroup
		}
		if qGroup != "" {
			qg := scheduler.EvaluateQuotaGate(now, qGroup, quotas, 15*time.Minute, schedCfg.MinimumQuotaRemainingPercent, schedCfg.MinQuotaPollInterval)
			if !qg.Allowed {
				blocking = append(blocking, fmt.Sprintf("cota insuficiente/inválida: %s", qg.Reason))
			}
		}
	}
	winEval := schedCfg.EvaluateWindow(now, 0)
	winKey := winEval.WindowKey
	if winKey == "" {
		winKey = "supervised-" + now.Format("2006-01-02")
	}
	var grantUsed, winUsed, grantLimit int
	winLimit := schedCfg.MaxAICalls
	if grant != nil {
		grantLimit = grant.MaxRealAICalls
		var bErr error
		grantUsed, winUsed, bErr = store.CheckBudgetAvailability(ctx, grant.ID, winKey, grant.MaxRealAICalls, schedCfg.MaxAICalls)
		if bErr != nil {
			blocking = append(blocking, fmt.Sprintf("orçamento esgotado: %v", bErr))
		}
	}

	// 4b. Separa os deadlines (startup, implementação, validação independente, encerramento e total operacional)
	// e verifica compatibilidade com janela, concessão e eventual reclassificação SEM reduzir timeout silenciosamente.
	plannedCatStr := extractEvidenceRefValue(claimed.EvidenceRefs, "planned_category:")
	timeoutSource := extractEvidenceRefValue(claimed.EvidenceRefs, "timeout_source:")
	effectiveCls := selector.ClassifyTask(selector.TaskClassificationInput{
		TaskKind:          claimed.Kind,
		Title:             claimed.Title,
		Objective:         claimed.Objective,
		Scope:             claimed.Scope,
		ProtectedScopes:   proj.ProtectedScopes,
		RelevantFileCount: len(ctxBundle.SelectedFiles),
		ContextBytes:      ctxBundle.BudgetReport.PreparedBundleBytes,
		DependencyCount:   len(ctxBundle.Dependencies),
		ValidationProfile: string(profile),
		PreviousAttempts:  max(claimed.Attempts-1, 0),
	})
	effectiveCatStr := string(effectiveCls.Category)
	deadlines := scheduler.ComputeExecutionDeadlines(now, claimed.Timeout, string(profile))
	hasExplicitOverride := timeoutSource == "plan_override" || timeoutSource == "task_override" || timeoutSource == ""
	dlCompat := scheduler.EvaluateDeadlineCompatibility(
		now,
		deadlines,
		winEval,
		grant,
		selector.TaskCategory(plannedCatStr),
		effectiveCls.Category,
		hasExplicitOverride,
	)
	if !dlCompat.Compatible {
		blocking = append(blocking, dlCompat.BlockingReasons...)
	}
	// Em modo unattended, exige que AMBAS as janelas (scheduler E concessão, quando configurada) estejam compatíveis.
	if mode == "unattended" && grant != nil {
		grantWin := grant.EvaluateWindow(now)
		if !grantWin.Allowed {
			blocking = append(blocking, fmt.Sprintf("janela da concessão %q incompatível com execução unattended: %s", grant.ID, grantWin.Reason))
		} else if grantWin.Remaining < deadlines.TotalOperationalBudget {
			blocking = append(blocking, fmt.Sprintf("tempo restante da janela da concessão %q (%s) é insuficiente para o orçamento operacional total (%s)",
				grant.ID, grantWin.Remaining.Truncate(time.Second), deadlines.TotalOperationalBudget))
		}
	}

	// 5. Constrói o prompt efetivo (usando os bytes exatos autorizados na tarefa/ContextBundle).
	promptBody := ""
	if claimed.AgentRequest != nil {
		promptBody = claimed.AgentRequest.Prompt
	}
	promptSum := sha256.Sum256([]byte(promptBody))
	promptSHA := hex.EncodeToString(promptSum[:])

	// 6. Configura o backend PodmanRootlessBackend (ou override de teste) e monta spec de confinamento.
	backend := opts.BackendOverride
	if backend == nil {
		backend = isolation.NewPodmanRootlessBackend(isolation.PodmanRootlessConfig{})
	}
	caps, capErr := backend.Capabilities(ctx)
	if capErr != nil {
		blocking = append(blocking, fmt.Sprintf("PodmanRootlessBackend indisponível: %v", capErr))
	}

	effEffort, effEffortMode, effortErr := provider.ResolveModelEffort(strings.TrimSpace(effectiveModel), "")
	if effortErr != nil {
		blocking = append(blocking, fmt.Sprintf("seleção de modelo/esforço inválida: %v", effortErr))
	}

	var extraMounts []isolation.MountSpec
	if binPath != "" {
		extraMounts = append(extraMounts, isolation.MountSpec{Source: binPath, Target: "/opt/agy", ReadOnly: true})
	}
	binSHA := ""
	if binFP != nil {
		binSHA = binFP.BinarySHA256
	}
	if binVer == "" {
		binVer = "unknown"
	}

	implCfg := selfcycle.ProviderImplementerConfig{
		Backend:                backend,
		ProviderID:             "antigravity-cli",
		ProviderVersion:        binVer,
		TaskID:                 claimed.ID,
		Model:                  strings.TrimSpace(effectiveModel),
		Effort:                 effEffort,
		Timeout:                deadlines.ImplementationTimeout,
		ExternalProcessTimeout: deadlines.ExternalProcessTimeout,
		Prompt:                 promptBody,
		Image:                  image,
		ImageDigest:            imageDigest,
		BinarySHA256:           binSHA,
		ExecutionMode:          selfContributeDefaultExecMode,
		DedicatedHomeDir:       validHome,
		ExtraMounts:            extraMounts,
		ForbiddenPaths:         []string{absRepo, canonRepo, absSup, canonSup},
		Network:                isolation.NetworkIsolatedPasta,
		Limits:                 isolation.ResourceLimits{MemoryMB: memMB, PIDsMax: pidsMax, CPUs: cpus},
		EvidenceDir:            appPaths.EvidenceDir,
		TelemetryOut:           &selfcycle.ImplementerTelemetry{},
	}
	spec := selfcycle.BuildAgentExecutionSpec(implCfg, "<disposable-exported-workspace-without-.git>")
	ev := opts.ConfinementEvidenceOverride
	evState := "missing"
	verifiedThisRun := false

	// Se -verify-confinement foi solicitado em -dry-run e a infraestrutura básica (backend, perfil, binário)
	// está presente, executa a verificação ativa offline real (sem iniciar inferência!) para emitir evidência efêmera.
	if opts.DryRun && opts.VerifyConfinement && ev == nil && capErr == nil && homeErr == nil && binPath != "" {
		issuedEv, verErr := verifyAndIssueQueueConfinement(ctx, backend, caps, spec, binVer, now)
		if verErr != nil {
			evState = "verification_failed"
			blocking = append(blocking, fmt.Sprintf("verificação ativa de confinamento falhou: %v", verErr))
		} else {
			ev = issuedEv
			verifiedThisRun = true
		}
	}

	confCheck := selfcycle.EvaluateAgentConfinement(backend, caps, spec, ev)
	if evState != "verification_failed" {
		evState = classifyConfinementEvidenceState(ev, confCheck, opts.DryRun && !opts.VerifyConfinement, now)
	}

	// Separa bloqueios pré-confinamento (autorização, grant, cota, binário, perfil, fingerprint, riscos)
	// para que executeRealQueueAgentTask saiba se deve emitir a evidência de confinamento de uso único.
	preConfBlocking := append([]string(nil), blocking...)
	for _, r := range confCheck.BlockingReasons {
		if !strings.Contains(r, "nenhuma evidência de verificação de confinamento") {
			preConfBlocking = append(preConfBlocking, r)
		}
	}
	blocking = append(blocking, confCheck.BlockingReasons...)

	var docPolicy *validator.DocValidationPolicy
	if profile == validator.ProfileDocumentation {
		dp := validator.NormalizeDocValidationPolicy(validator.DefaultDocValidationPolicy())
		docPolicy = &dp
	}
	baseCommit := ctxBundle.BaselineCommit
	if baseCommit == "" {
		baseCommit = "unknown"
	}
	timeoutFingerprintPart := fmt.Sprintf("impl=%s|ext=%s|val=%s|total=%s",
		deadlines.ImplementationTimeout, deadlines.ExternalProcessTimeout, deadlines.ValidationTimeout, deadlines.TotalOperationalBudget)
	execFP := ComputeExternalExecutionFingerprintWithDocPolicy(
		proj.ID, canonRepo, baseCommit, claimed.ID,
		claimed.Scope, promptSHA, profile, "", "", docPolicy,
		strings.TrimSpace(effectiveModel), effEffort, fmt.Sprintf("N%d", claimed.AuthLevel),
		timeoutFingerprintPart, selfContributeDefaultExecMode, confCheck.ConfigFingerprint,
	)
	contribAuth := EvaluateContributionAuthorization(
		claimed.ID, claimed.Scope, execFP, opts.AuthorizeFingerprint, opts.AcceptRisksCSV,
	)

	if !opts.AuthorizeRealInference {
		msg := "autorização explícita -authorize-real-inference não fornecida"
		blocking = append(blocking, msg)
		preConfBlocking = append(preConfBlocking, msg)
	}
	if !opts.ConfirmNoPaidFallback {
		msg := "confirmação financeira -confirm-no-paid-fallback não fornecida"
		blocking = append(blocking, msg)
		preConfBlocking = append(preConfBlocking, msg)
	}
	if !contribAuth.FingerprintMatched {
		msg := fmt.Sprintf("autorização não vinculada ao execution_fingerprint atual (%s)", execFP)
		blocking = append(blocking, msg)
		preConfBlocking = append(preConfBlocking, msg)
	}
	if !contribAuth.AllRisksAccepted {
		msg := fmt.Sprintf("riscos residuais não aceitos: %s", strings.Join(contribAuth.MissingRisks, ", "))
		blocking = append(blocking, msg)
		preConfBlocking = append(preConfBlocking, msg)
	}

	preflight := QueueRealPreflightPlan{
		TaskID:                     claimed.ID,
		ProjectID:                  proj.ID,
		ExecutionMode:              mode,
		GrantID:                    opts.GrantID,
		GrantBudgetUsed:            grantUsed,
		GrantBudgetLimit:           grantLimit,
		WindowKey:                  winKey,
		WindowBudgetUsed:           winUsed,
		WindowBudgetLimit:          winLimit,
		PlannedCategory:            plannedCatStr,
		EffectiveCategory:          effectiveCatStr,
		RequestedTimeout:           claimed.Timeout.String(),
		EffectiveTimeout:           deadlines.ImplementationTimeout.String(),
		TimeoutSource:              timeoutSource,
		StartupTimeout:             deadlines.StartupTimeout.String(),
		ImplementationTimeout:      deadlines.ImplementationTimeout.String(),
		ValidationTimeout:          deadlines.ValidationTimeout.String(),
		ShutdownCleanupTimeout:     deadlines.ShutdownCleanupTimeout.String(),
		ExternalProcessTimeout:     deadlines.ExternalProcessTimeout.String(),
		TotalOperationalBudget:     deadlines.TotalOperationalBudget.String(),
		EffectiveDeadline:          deadlines.EffectiveDeadline.Format(time.RFC3339),
		WindowRemaining:            dlCompat.WindowRemaining.Truncate(time.Second).String(),
		GrantRemaining:             dlCompat.GrantRemaining.Truncate(time.Second).String(),
		GrantMaxDuration:           dlCompat.GrantMaxDur.String(),
		DeadlineCompatible:         dlCompat.Compatible,
		BaseCommit:                 baseCommit,
		DedicatedHomeDir:           validHome,
		Backend:                    backend.Kind(),
		BackendVersion:             caps.RuntimeVersion,
		Image:                      image,
		ImageDigest:                imageDigest,
		ProviderID:                 "antigravity-cli",
		ProviderVersion:            binVer,
		BinaryPath:                 binPath,
		BinarySHA256:               binSHA,
		RequestedModel:             strings.TrimSpace(effectiveModel),
		EffectiveEffort:            effEffort,
		EffectiveEffortMode:        effEffortMode,
		ContextBundleHash:          ctxBundle.BundleHash,
		PlannedPromptSHA256:        extractEvidenceRefValue(claimed.EvidenceRefs, "prompt_hash:"),
		PromptSHA256:               promptSHA,
		PromptBytes:                len(promptBody),
		PromptStage:                "prepared_authorized",
		SpecFingerprint:            confCheck.ConfigFingerprint,
		ExecutionFingerprint:       execFP,
		PreparedSanitizedArgs:      provider.SanitizeCommandArgsForReport(spec.Command, promptSHA),
		ConfinementCheck:           confCheck,
		ConfinementEvidenceState:   evState,
		ConfinementVerifiedThisRun: verifiedThisRun,
		ContributionAuth:           contribAuth,
		BlockingReasons:            blocking,
		PreConfinementBlocking:     preConfBlocking,
		ReadyForExecution:          len(blocking) == 0,
	}
	if grant != nil {
		preflight.GrantHash = grant.GrantHash
	}
	return preflight, implCfg, backend, caps, grant, binFP
}

func resolveRealAgyBinary(ctx context.Context) (string, string, string, error) {
	agyProv := provider.NewAntigravityCLIProvider(provider.DefaultSafeAntigravityCLIConfig(nil))
	rawPath, err := agyProv.ResolveBinary()
	if err != nil {
		return "", "", "unknown", err
	}
	resolved, err := filepath.EvalSymlinks(rawPath)
	if err != nil {
		resolved = rawPath
	}
	pCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ver := "unknown"
	if pr, pErr := agyProv.Probe(pCtx); pErr == nil && strings.TrimSpace(pr.Info.Version) != "" {
		ver = pr.Info.Version
	}
	return resolved, rawPath, ver, nil
}

// executeRealQueueAgentTask executa uma única tarefa real supervisionada pela fila usando o caminho
// completo validado (PodmanRootlessBackend + ProviderImplementer + FinancialAuthority + RunCycle +
// reserva atômica de orçamento + evidências + validação independente).
func executeRealQueueAgentTask(
	ctx context.Context,
	store *storage.SQLiteStore,
	appPaths config.AppPaths,
	supervisorRoot string,
	proj project.Project,
	claimed *task.Task,
	item *QueueExecutionItem,
	profile validator.ValidationProfile,
	ctxBundle tools.ContextBundle,
	effectiveModel string,
	opts QueueRealExecOptions,
	finish func(task.State, string, string, string, *task.Result) QueueExecutionItem,
) QueueExecutionItem {
	preflight, implCfg, backend, caps, grant, binFP := prepareRealQueueExecution(
		ctx, store, appPaths, supervisorRoot, proj, claimed, profile, ctxBundle, effectiveModel, opts,
	)
	item.ExecutionFingerprint = preflight.ExecutionFingerprint
	claimed.EvidenceRefs = append(claimed.EvidenceRefs, "exec_fingerprint:"+preflight.ExecutionFingerprint, "prompt_sha256:"+preflight.PromptSHA256)

	// 1. Verifica TODOS os bloqueios pré-confinamento ANTES de executar o probe ou reservar orçamento.
	if len(preflight.PreConfinementBlocking) > 0 {
		if rawPre, mErr := json.MarshalIndent(preflight, "", "  "); mErr == nil {
			prePath := filepath.Join(appPaths.EvidenceDir, fmt.Sprintf("preflight-%s.json", claimed.ID))
			_ = os.WriteFile(prePath, append(rawPre, '\n'), 0o600)
			claimed.EvidenceRefs = append(claimed.EvidenceRefs, prePath)
		}
		return finish(task.StateAwaitingApproval, "authorization_failure", "",
			"real queue execution blocked fail-closed: "+strings.Join(preflight.PreConfinementBlocking, "; "), nil)
	}

	// 2. Emite a evidência de confinamento real de uso único no processo atual ANTES de reservar orçamento.
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	spec := selfcycle.BuildAgentExecutionSpec(implCfg, "<disposable-exported-workspace-without-.git>")
	ev := opts.ConfinementEvidenceOverride
	if ev == nil {
		var verErr error
		ev, verErr = verifyAndIssueQueueConfinement(ctx, backend, caps, spec, preflight.ProviderVersion, now)
		if verErr != nil {
			preflight.ConfinementEvidenceState = "verification_failed"
			preflight.BlockingReasons = append(preflight.BlockingReasons, fmt.Sprintf("confinement verification failed: %v", verErr))
			if rawPre, mErr := json.MarshalIndent(preflight, "", "  "); mErr == nil {
				prePath := filepath.Join(appPaths.EvidenceDir, fmt.Sprintf("preflight-%s.json", claimed.ID))
				_ = os.WriteFile(prePath, append(rawPre, '\n'), 0o600)
				claimed.EvidenceRefs = append(claimed.EvidenceRefs, prePath)
			}
			return finish(task.StateFailed, "infrastructure_failure", "",
				fmt.Sprintf("confinement verification failed: %v", verErr), nil)
		}
		preflight.ConfinementVerifiedThisRun = true
	}

	// Reavalia confinamento com a evidência efetivamente emitida (verifica expiração, fingerprint e atestação).
	confCheck := selfcycle.EvaluateAgentConfinement(backend, caps, spec, ev)
	preflight.ConfinementCheck = confCheck
	preflight.ConfinementEvidenceState = classifyConfinementEvidenceState(ev, confCheck, false, now)
	preflight.BlockingReasons = append([]string(nil), confCheck.BlockingReasons...)
	preflight.ReadyForExecution = confCheck.ExternalConfinementGuaranteed

	if rawPre, mErr := json.MarshalIndent(preflight, "", "  "); mErr == nil {
		prePath := filepath.Join(appPaths.EvidenceDir, fmt.Sprintf("preflight-%s.json", claimed.ID))
		_ = os.WriteFile(prePath, append(rawPre, '\n'), 0o600)
		claimed.EvidenceRefs = append(claimed.EvidenceRefs, prePath)
	}

	if !confCheck.ExternalConfinementGuaranteed {
		return finish(task.StateFailed, "infrastructure_failure", "",
			"confinement check failed after evidence issuance: "+strings.Join(confCheck.BlockingReasons, "; "), nil)
	}

	implCfg.ConfinementEvidence = ev
	if binFP != nil {
		_ = store.SaveProviderBinaryFingerprint(ctx, *binFP)
	}

	// 3. Emite autoridade financeira fail-closed assinada por HMAC para esta execução única.
	finAuth, finErr := provider.NewFinancialAuthority()
	if finErr != nil {
		return finish(task.StateFailed, "infrastructure_failure", "", fmt.Sprintf("init financial authority: %v", finErr), nil)
	}
	finStatus, finIssueErr := finAuth.Issue(
		provider.EvidenceSourceHostPolicy,
		fmt.Sprintf("queue:%s:%s:%s", proj.ID, claimed.ID, preflight.ExecutionFingerprint),
		fmt.Sprintf("grant=%s hash=%s confirm_no_paid_fallback=true", grant.ID, grant.GrantHash),
		now,
		10*time.Minute,
	)
	if finIssueErr != nil {
		return finish(task.StateFailed, "authorization_failure", "", fmt.Sprintf("issue financial attestation: %v", finIssueErr), nil)
	}
	implCfg.Authority = finAuth
	implCfg.Financial = finStatus

	// 4. Preserva o prompt efetivamente entregue em arquivo de evidência com permissão 0600,
	// registrando separadamente o SHA-256 original (autorizado/entregue) e o SHA-256 sanitizado.
	preflight.PromptStage = "delivered"
	if pPath, origSHA, sanSHA, redacted, pErr := persistDeliveredPromptEvidence(appPaths.EvidenceDir, claimed.ID, implCfg.Prompt); pErr == nil {
		item.PromptOriginalSHA256 = origSHA
		item.PromptSanitizedSHA256 = sanSHA
		item.PromptEvidencePath = pPath
		claimed.EvidenceRefs = append(claimed.EvidenceRefs,
			pPath,
			"prompt_original_sha256:"+origSHA,
			"prompt_sanitized_sha256:"+sanSHA,
		)
		if redacted {
			claimed.EvidenceRefs = append(claimed.EvidenceRefs, "prompt_evidence_redacted:true")
		}
	} else {
		item.PromptOriginalSHA256 = preflight.PromptSHA256
	}

	// Reserva atômica de orçamento ANTES de iniciar qualquer inferência real.
	schedCfg, _, _ := store.GetScheduleConfig(ctx)
	winEval := schedCfg.EvaluateWindow(now, 0)
	winKey := winEval.WindowKey
	if winKey == "" {
		winKey = "supervised-" + now.Format("2006-01-02")
	}
	reservation, resErr := store.ReserveBudgetSlot(ctx, scheduler.BudgetReservation{
		GrantID:    grant.ID,
		WindowKey:  winKey,
		TaskID:     claimed.ID,
		ProviderID: implCfg.ProviderID,
		ModelID:    implCfg.Model,
		Simulated:  false,
		ReservedAt: now,
	}, grant.MaxRealAICalls, schedCfg.MaxAICalls)
	if resErr != nil {
		return finish(task.StateBlocked, "budget_exhausted", "", resErr.Error(), nil)
	}
	claimed.EvidenceRefs = append(claimed.EvidenceRefs, "budget_reservation:"+reservation.ReservationID)

	var providerMeta *provider.CLIExecutionMetadata
	impl := selfcycle.NewProviderImplementer(implCfg, &providerMeta)

	cycleDB := filepath.Join(appPaths.StateDir, fmt.Sprintf("cycle-%s-%d.db", claimed.ID, time.Now().UTC().UnixNano()))
	defer os.Remove(cycleDB)
	defer os.Remove(cycleDB + ".lock")

	startRun := time.Now()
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
		Timeout:            implCfg.ExternalProcessTimeout,
		ValidationTimeout:  scheduler.ComputeExecutionDeadlines(now, claimed.Timeout, string(profile)).ValidationTimeout,
		ValidatorProfile:   profile,
		ProviderID:         implCfg.ProviderID,
		Implementer:        impl,
		ProviderMetaRef:    &providerMeta,
		RequiredIsolation:  isolation.LevelSandbox,
		AllowSimulatedRun:  false,
		CleanupWorktreeEnd: false,
	})
	runDur := time.Since(startRun)

	// Finaliza reserva de orçamento com rigor: consumo incerto nunca é liberado automaticamente!
	var resState scheduler.ReservationState
	if providerMeta != nil && providerMeta.ProviderStatus != "" && providerMeta.ProviderStatus != "unknown" {
		resState = scheduler.ReservationConfirmedConsumed
		_ = store.FinalizeReservation(ctx, reservation.ReservationID, resState, "provider returned status "+providerMeta.ProviderStatus, time.Now().UTC())
		item.ObservedModel = providerMeta.ObservedModel
		_ = store.RecordModelPerformance(ctx, provider.ModelPerformanceRecord{
			TaskID:             claimed.ID,
			ProjectID:          proj.ID,
			ProviderID:         implCfg.ProviderID,
			RequestedModel:     implCfg.Model,
			ObservedModel:      providerMeta.ObservedModel,
			IdentityConfirmed:  providerMeta.ObservedModel != "" && providerMeta.ObservedModel != "unknown",
			TaskCategory:       item.TaskCategory,
			ValidationProfile:  string(profile),
			ContextHash:        ctxBundle.BundleHash,
			ContextBytes:       ctxBundle.BudgetReport.PreparedBundleBytes,
			InputTokens:        providerMeta.Tokens.InputTokens,
			OutputTokens:       providerMeta.Tokens.OutputTokens,
			ThinkingTokens:     providerMeta.Tokens.ThinkingTokens,
			CacheReadTokens:    providerMeta.Tokens.CacheReadTokens,
			TotalTokens:        providerMeta.Tokens.TotalTokens,
			TokensObserved:     providerMeta.Tokens.Available,
			DurationMS:         runDur.Milliseconds(),
			TechnicalVerdict:   string(res.Report.Comparison.Verdict),
			OperationalOutcome: deriveOperationalOutcome(res.Report.Comparison.Verdict, res.FailureClass),
			Attempts:           claimed.Attempts,
			RecordedAt:         time.Now().UTC(),
		})
	} else {
		resState = scheduler.ReservationUncertainConsumed
		_ = store.FinalizeReservation(ctx, reservation.ReservationID, resState, "execution ended without confirmed provider response; budget not auto-released", time.Now().UTC())
	}

	// Preserva telemetria completa e caminho sanitizado da resposta do fornecedor em TODOS os desfechos
	// (aprovado, rejeitado pela validação independente como DOC_NO_CHANGES, ou falha de infraestrutura).
	item.ProviderTelemetry = buildQueueProviderTelemetry(implCfg, providerMeta, reservation.ReservationID, resState, runDur)
	if providerMeta != nil && strings.TrimSpace(providerMeta.DiagnosticEvidencePath) != "" {
		item.ProviderResponsePath = providerMeta.DiagnosticEvidencePath
		claimed.EvidenceRefs = append(claimed.EvidenceRefs, providerMeta.DiagnosticEvidencePath)
	}

	if err != nil {
		fc := selfcycle.ClassifyCycleFailure(err, nil, providerMeta)
		return finish(task.StateFailed, deriveOperationalOutcome("", fc), "", err.Error(), &task.Result{Summary: err.Error(), ExitCode: 1})
	}

	item.ContextDelivered = true
	claimed.EvidenceRefs = append(claimed.EvidenceRefs, "context_delivered:"+ctxBundle.BundleHash, res.Bundle.RunDir, "manifest:"+res.Bundle.Manifest.ManifestHash)
	verdict := res.Report.Comparison.Verdict
	outcome := deriveOperationalOutcome(verdict, res.FailureClass)
	summary := fmt.Sprintf("verdict=%s manifest=%s", verdict, res.Bundle.Manifest.ManifestHash)
	taskRes := &task.Result{Summary: summary, ExitCode: 0, Duration: runDur}
	if verdict == validator.VerdictApprovedTechnical {
		promoNow := opts.Now
		if promoNow.IsZero() {
			promoNow = time.Now().UTC()
		}
		if autoRes, autoAttempted, autoErr := tryAutoPromoteN4(ctx, store, appPaths, proj, claimed, grant.ID, profile, res, promoNow); autoAttempted {
			if autoErr != nil {
				summary += " | auto_n4_blocked=" + autoErr.Error()
				return finish(task.StateAwaitingApproval, outcome, string(verdict), summary, taskRes)
			}
			claimed.EvidenceRefs = append(claimed.EvidenceRefs,
				"integrated_commit:"+autoRes.ResultCommit,
				"approval_hash:"+autoRes.Approval.ApprovalHash,
				"auth_origin:"+autoRes.Approval.ApprovedBy,
			)
			summary = fmt.Sprintf("verdict=%s manifest=%s promoted_auto_n4=%s", verdict, res.Bundle.Manifest.ManifestHash, autoRes.ResultCommit)
			taskRes.Summary = summary
			doneItem := finish(task.StateSucceeded, "promoted_local_auto_n4", string(verdict), summary, taskRes)
			planID := extractEvidenceRefValue(claimed.EvidenceRefs, "plan_id:")
			if _, syncErr := store.AdvancePlanBaselineAfterIntegration(
				ctx, planID, claimed.ID, res.Bundle.Manifest.BaseCommit, autoRes.ResultCommit, autoRes.Approval.ApprovedBy, promoNow,
			); syncErr != nil {
				doneItem.Reason = summary + " | lineage_sync_error=" + syncErr.Error()
			}
			return doneItem
		}
		return finish(task.StateAwaitingApproval, outcome, string(verdict), summary, taskRes)
	}
	if verdict == validator.VerdictNeedsHumanReview {
		return finish(task.StateAwaitingApproval, outcome, string(verdict), summary, taskRes)
	}
	taskRes.ExitCode = 1
	return finish(task.StateFailed, outcome, string(verdict), summary+": "+strings.Join(res.Report.Comparison.Reasons, "; "), taskRes)
}

// tryAutoPromoteN4 avalia todas as 13 pré-condições de promoção automática N4 (re-validando a
// concessão no momento exato da promoção contra revogação/expiração) e executa
// PromoteApprovedCandidate vinculada à concessão operacional (nunca fabricando aprovador humano).
func tryAutoPromoteN4(
	ctx context.Context,
	store *storage.SQLiteStore,
	appPaths config.AppPaths,
	proj project.Project,
	claimed *task.Task,
	grantID string,
	profile validator.ValidationProfile,
	cycleRes selfcycle.CycleResult,
	now time.Time,
) (selfcycle.PromotionResult, bool, error) {
	if cycleRes.Report.Comparison.Verdict != validator.VerdictApprovedTechnical || cycleRes.Bundle.Manifest.Simulated {
		return selfcycle.PromotionResult{}, false, nil
	}
	if profile == validator.ProfileDocumentation {
		return selfcycle.PromotionResult{}, false, nil
	}
	if proj.PromotionPolicy != string(scheduler.PromotionExplicitAutoLocal) || proj.MaxAuthLevel < task.AuthLevelMerge {
		return selfcycle.PromotionResult{}, false, nil
	}
	freshGrant, ok, gErr := store.GetGrant(ctx, grantID)
	if gErr != nil || !ok {
		return selfcycle.PromotionResult{}, true, fmt.Errorf("concessão %q indisponível no momento da promoção", grantID)
	}
	if freshGrant.PromotionPolicy != scheduler.PromotionExplicitAutoLocal || freshGrant.MaxAuthLevel < task.AuthLevelMerge {
		return selfcycle.PromotionResult{}, false, nil
	}
	if err := scheduler.ValidateGrant(freshGrant, proj, now); err != nil {
		return selfcycle.PromotionResult{}, true, fmt.Errorf("concessão %q inválida/revogada/expirada no momento da promoção: %w", freshGrant.ID, err)
	}

	inspectReq := selfcycle.PromotionRequest{
		TargetRepoDir:         proj.RootPath,
		SourceEvidenceDir:     cycleRes.Bundle.RunDir,
		SourceWorktreeDir:     cycleRes.Workspace.WorktreePath,
		ExpectedManifestHash:  cycleRes.Bundle.Manifest.ManifestHash,
		ExpectedCandidateHash: cycleRes.Bundle.Manifest.CandidateHash,
		AllowedScope:          claimed.Scope,
		ApprovalLedgerPath:    filepath.Join(appPaths.DataDir, "promotion-ledger.json"),
		AuthorizePromotion:    true,
		GrantAuth: &selfcycle.GrantPromotionAuth{
			GrantID:           freshGrant.ID,
			GrantHash:         freshGrant.GrantHash,
			AuthorizedBy:      freshGrant.AuthorizedBy,
			Policy:            string(freshGrant.PromotionPolicy),
			GrantMaxAuthLevel: int(freshGrant.MaxAuthLevel),
		},
		Now: func() time.Time { return now },
	}
	plan, inspectErr := selfcycle.InspectPromotionCandidate(ctx, inspectReq)
	if inspectErr != nil {
		return selfcycle.PromotionResult{}, true, inspectErr
	}
	inspectReq.ExpectedDiffSHA256 = plan.DiffSHA256
	inspectReq.CommitTitle = fmt.Sprintf("feat(%s): auto-promote approved candidate %s", proj.ID, claimed.ID)

	promoRes, promoErr := selfcycle.PromoteApprovedCandidate(ctx, inspectReq)
	return promoRes, true, promoErr
}

// verifyAndIssueQueueConfinement executa a verificação determinística offline real do backend
// (reutilizando verifyAndIssueContributionConfinement para PodmanRootlessBackend, e executando
// o mesmo probe Prepare+Run offline para qualquer ExecutionBackend controlado em testes) antes
// de emitir uma ConfinementEvidence de uso único vinculada ao ExecutionSpec exato.
func verifyAndIssueQueueConfinement(
	ctx context.Context,
	backend isolation.ExecutionBackend,
	caps isolation.BackendCapabilityReport,
	targetSpec isolation.ExecutionSpec,
	expectedAgyVersion string,
	now time.Time,
) (*selfcycle.ConfinementEvidence, error) {
	if pb, ok := backend.(*isolation.PodmanRootlessBackend); ok {
		return verifyAndIssueContributionConfinement(ctx, pb, caps, targetSpec, expectedAgyVersion)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	probeWS, err := os.MkdirTemp("", "praxis-queue-confinement-probe-*")
	if err != nil {
		return nil, fmt.Errorf("create confinement probe dir: %w", err)
	}
	defer os.RemoveAll(probeWS)

	probeSpec := targetSpec
	probeSpec.TaskID = targetSpec.TaskID + "-probe"
	probeSpec.WorkDir = probeWS
	probeSpec.Network = isolation.NetworkDisabled
	probeSpec.Timeout = 15 * time.Second
	probeSpec.Command = []string{"/opt/agy", "--version"}

	if err := backend.Prepare(ctx, probeSpec); err != nil {
		return nil, fmt.Errorf("backend prepare verification failed: %w", err)
	}
	out, err := backend.Run(ctx, probeSpec)
	if err != nil || out.ExitCode != 0 || !out.CleanedUp {
		return nil, fmt.Errorf("offline container probe failed (exit=%d cleaned=%t): %v", out.ExitCode, out.CleanedUp, err)
	}
	if expectedAgyVersion != "" && expectedAgyVersion != "unknown" && strings.TrimSpace(out.Stdout) != expectedAgyVersion {
		return nil, fmt.Errorf("container agy version mismatch: got %q want %q", strings.TrimSpace(out.Stdout), expectedAgyVersion)
	}

	fp := targetSpec.Fingerprint(backend.Kind(), caps.RuntimeVersion)
	ttl := 2 * targetSpec.Timeout
	if ttl < 2*time.Minute {
		ttl = 2 * time.Minute
	}
	return selfcycle.IssueConfinementEvidence(
		backend.Kind(),
		fp,
		"praxis-queue-preflight",
		true, true, true,
		time.Now().UTC(),
		ttl,
	)
}

func classifyConfinementEvidenceState(ev *selfcycle.ConfinementEvidence, check selfcycle.AgentConfinementCheck, dryRunUnverified bool, now time.Time) string {
	if ev == nil {
		if dryRunUnverified {
			return "not_verified_in_dry_run"
		}
		return "missing"
	}
	if !ev.ExpiresAt.IsZero() && !now.Before(ev.ExpiresAt) {
		return "expired"
	}
	if !check.EvidenceMatched {
		return "incompatible"
	}
	if check.ExternalConfinementGuaranteed {
		return "valid"
	}
	return "incompatible"
}

// persistDeliveredPromptEvidence grava o prompt efetivamente entregue ao fornecedor em
// <evidenceDir>/prompt-<taskID>.txt com permissão 0600, sanitizando segredos sem alterar
// quebras de linha/espaços e retornando separadamente os hashes original e sanitizado.
func persistDeliveredPromptEvidence(evidenceDir, taskID, promptBody string) (path, originalSHA, sanitizedSHA string, redacted bool, err error) {
	origSum := sha256.Sum256([]byte(promptBody))
	originalSHA = hex.EncodeToString(origSum[:])

	sanitized := provider.SanitizeTextPreservingWhitespace(promptBody)
	sanSum := sha256.Sum256([]byte(sanitized))
	sanitizedSHA = hex.EncodeToString(sanSum[:])
	redacted = originalSHA != sanitizedSHA

	if err = os.MkdirAll(evidenceDir, 0o700); err != nil {
		return "", originalSHA, sanitizedSHA, redacted, err
	}
	safeTask := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(strings.TrimSpace(taskID))
	if safeTask == "" {
		safeTask = "task"
	}
	path = filepath.Join(evidenceDir, fmt.Sprintf("prompt-%s.txt", safeTask))
	if err = os.WriteFile(path, []byte(sanitized), 0o600); err != nil {
		return "", originalSHA, sanitizedSHA, redacted, err
	}
	return path, originalSHA, sanitizedSHA, redacted, nil
}

// buildQueueProviderTelemetry constrói a telemetria sanitizada da execução real do fornecedor,
// distinguindo explicitamente campos desconhecidos/não observados de valores zero.
func buildQueueProviderTelemetry(
	cfg selfcycle.ProviderImplementerConfig,
	meta *provider.CLIExecutionMetadata,
	reservationID string,
	reservationState scheduler.ReservationState,
	fallbackDur time.Duration,
) *QueueProviderTelemetry {
	tel := &QueueProviderTelemetry{
		ProviderID:               cfg.ProviderID,
		ProviderVersion:          cfg.ProviderVersion,
		ProviderStatus:           "unknown",
		RequestedModel:           cfg.Model,
		ObservedModel:            "unknown",
		IdentityConfirmed:        false,
		ProviderDurationMS:       fallbackDur.Milliseconds(),
		TokensObserved:           false,
		TokenUsageState:          "not_observed",
		WorkspaceState:           "unknown",
		ToolInvocationsObserved:  "unknown",
		NoEditToolsExecutedState: "unknown",
		BudgetReservationID:      reservationID,
		BudgetReservationState:   string(reservationState),
	}
	if cfg.TelemetryOut != nil {
		if cfg.TelemetryOut.ImplementationDur > 0 {
			tel.ProviderDurationMS = cfg.TelemetryOut.ImplementationDur.Milliseconds()
		}
		if cfg.TelemetryOut.ContainerCleanedUp != nil {
			cleaned := *cfg.TelemetryOut.ContainerCleanedUp
			tel.ContainerCleanedUp = &cleaned
		}
	}
	if meta == nil {
		return tel
	}
	if strings.TrimSpace(meta.ProviderID) != "" {
		tel.ProviderID = meta.ProviderID
	}
	if strings.TrimSpace(meta.ProviderVersion) != "" {
		tel.ProviderVersion = meta.ProviderVersion
	}
	if strings.TrimSpace(meta.ProviderStatus) != "" {
		tel.ProviderStatus = meta.ProviderStatus
	}
	ec := meta.ExitCode
	tel.ExitCode = &ec
	if strings.TrimSpace(meta.ObservedModel) != "" {
		tel.ObservedModel = meta.ObservedModel
	}
	tel.IdentityConfirmed = tel.ObservedModel != "" && tel.ObservedModel != "unknown"
	if meta.ProviderDurationSeconds > 0 {
		tel.ProviderDurationMS = int64(meta.ProviderDurationSeconds * 1000)
	}
	if strings.TrimSpace(meta.TokenUsageState) != "" {
		tel.TokenUsageState = meta.TokenUsageState
	}
	tel.TokensObserved = meta.Tokens.Available
	if meta.Tokens.Available {
		inTok := int64(meta.Tokens.InputTokens)
		outTok := int64(meta.Tokens.OutputTokens)
		thinkTok := int64(meta.Tokens.ThinkingTokens)
		cacheTok := int64(meta.Tokens.CacheReadTokens)
		totTok := int64(meta.Tokens.TotalTokens)
		tel.InputTokens = &inTok
		tel.OutputTokens = &outTok
		tel.ThinkingTokens = &thinkTok
		tel.CacheReadTokens = &cacheTok
		tel.TotalTokens = &totTok
	}
	if strings.TrimSpace(meta.WorkspaceState) != "" {
		tel.WorkspaceState = meta.WorkspaceState
	}
	if strings.TrimSpace(meta.ToolInvocationsObserved) != "" {
		tel.ToolInvocationsObserved = meta.ToolInvocationsObserved
	}
	if strings.TrimSpace(meta.NoEditToolsExecutedState) != "" {
		tel.NoEditToolsExecutedState = meta.NoEditToolsExecutedState
	}
	tel.StdoutTruncated = meta.StdoutTruncated
	tel.StderrTruncated = meta.StderrTruncated
	tel.ErrorKind = string(meta.ErrorKind)
	tel.FailureStage = meta.FailureStage
	tel.DiagnosticEvidencePath = meta.DiagnosticEvidencePath
	return tel
}

// suppress unused import warning if selector is only referenced via types
var _ = selector.ProfileBalanced
