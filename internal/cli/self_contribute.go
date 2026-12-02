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
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
	"praxis/internal/selfcycle"
	"praxis/internal/validator"
)

const (
	selfContributeDefaultModel       = "gemini-4-hydrogen-low"
	selfContributeDefaultTimeout     = 120 * time.Second
	selfContributeDefaultMemoryMB    = 1536
	selfContributeDefaultPIDsMax     = 256
	selfContributeDefaultCPUs        = 1.5
	selfContributeDefaultImage       = "localhost/praxis-antigravity-agent:bookworm-slim"
	selfContributeDefaultImageDigest = "sha256:31d245c206114c2e3a12b6f7e1987194b5049204f28df57a2257fd5d68bad76e"
	selfContributeDefaultExecMode    = "accept-edits"
	selfContributeTaskID             = "self-task-real-001"
)

// ContributionRiskCodes define os riscos residuais específicos para a primeira contribuição
// real de código com edição (distintos da autorização da inferência PRAXIS_OK; uso único;
// jamais substituem requisitos obrigatórios de confinamento).
var ContributionRiskCodes = []string{
	"dedicated_profile_tool_access",
	"no_egress_filtering",
	"lan_access_possible",
	"shared_kernel_rootless",
	"internal_sandbox_unverified_for_edits",
	"edit_mode_unverified_non_interactive",
	"no_external_billing_confirmation",
}

// ContributionAuthorization vincula explicitamente a autorização de uso único da
// contribuição real à tarefa, escopo permitido, fingerprint exato e riscos específicos.
type ContributionAuthorization struct {
	SingleRunOnly         bool     `json:"single_run_only"`
	TaskID                string   `json:"task_id"`
	ScopeHash             string   `json:"scope_hash"`
	ExpectedFingerprint   string   `json:"expected_fingerprint"`
	AuthorizedFingerprint string   `json:"authorized_fingerprint,omitempty"`
	FingerprintMatched    bool     `json:"fingerprint_matched"`
	AcceptedRisks         []string `json:"accepted_risks,omitempty"`
	MissingRisks          []string `json:"missing_risks,omitempty"`
	AllRisksAccepted      bool     `json:"all_risks_accepted"`
	AllAuthorized         bool     `json:"all_authorized"`
	Note                  string   `json:"note"`
}

// EvaluateContributionAuthorization avalia deterministicamente a autorização de uso único
// vinculada à tarefa, ao escopo, ao fingerprint exato e aos riscos específicos de contribuição.
func EvaluateContributionAuthorization(taskID string, allowedScope []string, expectedFP, providedFP, rawRisksCSV string) ContributionAuthorization {
	scopeSum := sha256.Sum256([]byte(strings.Join(allowedScope, "\n")))
	seen := make(map[string]bool)
	for _, part := range strings.Split(rawRisksCSV, ",") {
		k := strings.TrimSpace(part)
		if k != "" {
			seen[k] = true
		}
	}
	auth := ContributionAuthorization{
		SingleRunOnly:         true,
		TaskID:                taskID,
		ScopeHash:             hex.EncodeToString(scopeSum[:]),
		ExpectedFingerprint:   expectedFP,
		AuthorizedFingerprint: strings.TrimSpace(providedFP),
		FingerprintMatched:    expectedFP != "" && strings.TrimSpace(providedFP) == expectedFP,
		Note:                  "autorização exclusiva para 1 contribuição supervisionada vinculada a tarefa, escopo e fingerprint; não reutiliza autorizações anteriores nem libera requisitos obrigatórios de confinamento",
	}
	for _, code := range ContributionRiskCodes {
		if seen[code] {
			auth.AcceptedRisks = append(auth.AcceptedRisks, code)
		} else {
			auth.MissingRisks = append(auth.MissingRisks, code)
		}
	}
	auth.AllRisksAccepted = len(auth.MissingRisks) == 0
	auth.AllAuthorized = auth.FingerprintMatched && auth.AllRisksAccepted
	return auth
}

// ValidationStagesSummary resume o status objetivo de cada etapa do validador independente.
type ValidationStagesSummary struct {
	Format validator.CheckStatus `json:"format"`
	Vet    validator.CheckStatus `json:"vet"`
	Test   validator.CheckStatus `json:"test"`
	Race   validator.CheckStatus `json:"race"`
	Build  validator.CheckStatus `json:"build"`
}

// SelfContributeReport consolida o plano completo (dry-run, sem segredos) ou o
// resultado supervisionado da primeira tarefa real N2 no Project Self.
type SelfContributeReport struct {
	Mode                                string                             `json:"mode"` // "dry_run" ou "real_supervised"
	TaskID                              string                             `json:"task_id"`
	AuthLevel                           string                             `json:"auth_level"`
	Backend                             isolation.BackendKind              `json:"backend"`
	BackendRuntimeVersion               string                             `json:"backend_runtime_version,omitempty"`
	Image                               string                             `json:"image"`
	ImageDigest                         string                             `json:"image_digest"`
	BinarySHA256                        string                             `json:"binary_sha256,omitempty"`
	ConfigFingerprint                   string                             `json:"config_fingerprint,omitempty"`
	WorkspaceStrategy                   string                             `json:"workspace_strategy"`
	Mounts                              []isolation.MountSpec              `json:"mounts"`
	XDGEnv                              []string                           `json:"xdg_env,omitempty"`
	NetworkPolicy                       isolation.NetworkPolicy            `json:"network_policy"`
	ResourceLimits                      isolation.ResourceLimits           `json:"resource_limits"`
	ContainerMetrics                    *isolation.ResourceMetrics         `json:"container_metrics,omitempty"`
	ContainerCleanedUp                  *bool                              `json:"container_cleaned_up,omitempty"`
	StageTimings                        *selfcycle.StageTimings            `json:"stage_timings,omitempty"`
	ExecutionMode                       string                             `json:"execution_mode"`
	InternalSandboxRequested            bool                               `json:"internal_sandbox_requested"`
	AuthState                           string                             `json:"auth_state"`
	ProviderID                          string                             `json:"provider_id"`
	ProviderVersion                     string                             `json:"provider_version"`
	RequestedModel                      string                             `json:"requested_model"`
	Timeout                             string                             `json:"timeout"`
	AllowedScope                        []string                           `json:"allowed_scope"`
	SettingsRequested                   string                             `json:"settings_requested"`
	Settings                            provider.SettingsEnforcementStatus `json:"settings"`
	SanitizedArgs                       []string                           `json:"sanitized_args,omitempty"`
	ConfinementCheck                    selfcycle.AgentConfinementCheck    `json:"confinement_check"`
	ContributionAuth                    *ContributionAuthorization         `json:"contribution_auth,omitempty"`
	ProviderUnknownProperties           []string                           `json:"provider_unknown_properties,omitempty"`
	BlockingReasons                     []string                           `json:"blocking_reasons,omitempty"`
	ResidualRisksRequiringHumanDecision []string                           `json:"residual_risks_requiring_human_decision,omitempty"`
	PromptPreview                       string                             `json:"prompt_preview,omitempty"`
	CandidateStatus                     string                             `json:"candidate_status,omitempty"`
	Verdict                             string                             `json:"verdict,omitempty"`
	VerdictReasons                      []string                           `json:"verdict_reasons,omitempty"`
	ValidationStages                    *ValidationStagesSummary           `json:"validation_stages,omitempty"`
	FailureClass                        selfcycle.FailureClass             `json:"failure_class,omitempty"`
	FindingsCount                       int                                `json:"findings_count,omitempty"`
	EvidenceDir                         string                             `json:"evidence_dir,omitempty"`
	ManifestHash                        string                             `json:"manifest_hash,omitempty"`
	HumanApproval                       string                             `json:"human_approval"`
	ProviderMeta                        *provider.CLIExecutionMetadata     `json:"provider_meta,omitempty"`
	Error                               string                             `json:"error,omitempty"`
	ExecutedAt                          time.Time                          `json:"executed_at"`
}

func runSelfContribute(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis self-contribute", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		model                   string
		timeout                 time.Duration
		repoDir                 string
		binaryPath              string
		podmanBinary            string
		image                   string
		imageDigest             string
		dedicatedHomeDir        string
		memoryMB                int
		pidsMax                 int
		cpus                    float64
		authorizeFingerprint    string
		acceptContributionRisks string
		dryRun                  bool
		authorizeRealInference  bool
		confirmNoPaidFallback   bool
	)

	fs.StringVar(&model, "model", selfContributeDefaultModel, "modelo explicitamente selecionado (sem substituição automática)")
	fs.DurationVar(&timeout, "timeout", selfContributeDefaultTimeout, "timeout explícito da execução única (ex.: 120s)")
	fs.StringVar(&repoDir, "repo", ".", "caminho do repositório Praxis alvo (nunca modifica a branch principal)")
	fs.StringVar(&binaryPath, "binary", "", "caminho opcional para o executável oficial agy (padrão: descoberta via PATH)")
	fs.StringVar(&podmanBinary, "podman-binary", isolation.DefaultPodmanBinary, "caminho opcional para o executável podman")
	fs.StringVar(&image, "image", selfContributeDefaultImage, "imagem OCI local autorizada para o agente (sem download implícito)")
	fs.StringVar(&imageDigest, "image-digest", selfContributeDefaultImageDigest, "digest verificável da imagem OCI")
	fs.StringVar(&dedicatedHomeDir, "dedicated-home", "", "diretório HOME dedicado do perfil de autenticação (nunca o $HOME pessoal)")
	fs.IntVar(&memoryMB, "memory-mb", selfContributeDefaultMemoryMB, "limite de memória do container em MiB (configurável por tarefa)")
	fs.IntVar(&pidsMax, "pids-max", selfContributeDefaultPIDsMax, "limite de processos do container")
	fs.Float64Var(&cpus, "cpus", selfContributeDefaultCPUs, "limite de CPU do container")
	fs.StringVar(&authorizeFingerprint, "authorize-fingerprint", "", "fingerprint exato exibido no dry-run ao qual esta autorização de uso único está vinculada")
	fs.StringVar(&acceptContributionRisks, "accept-contribution-risks", "", "lista separada por vírgula dos códigos de risco residual específicos desta contribuição")
	fs.BoolVar(&dryRun, "dry-run", false, "inspeciona backend, imagem, mounts, rede, limites e bloqueios sem executar inferência")
	fs.BoolVar(&authorizeRealInference, "authorize-real-inference", false, "autorização explícita do proprietário para executar 1 tarefa real")
	fs.BoolVar(&confirmNoPaidFallback, "confirm-no-paid-fallback", false, "confirmação explícita de Google AI Pro com useG1Credits=false e zero fallback pago")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeSelfContributeHelp(stdout)
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis self-contribute: %v\n", err)
		return ExitUsage
	}

	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "praxis self-contribute: argumentos inesperados: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}

	if !dryRun && (!authorizeRealInference || !confirmNoPaidFallback) {
		fmt.Fprintln(stderr, "praxis self-contribute: bloqueado fail-closed.")
		fmt.Fprintln(stderr, "A primeira contribuição real exige revisão financeira/contratual e autorização explícita:")
		fmt.Fprintln(stderr, "  -authorize-real-inference -confirm-no-paid-fallback -authorize-fingerprint <fp> -accept-contribution-risks <csv>")
		fmt.Fprintln(stderr, "Para inspecionar plano e confinamento sem inferência, utilize -dry-run.")
		return ExitUsage
	}

	ctx := context.Background()
	backend := isolation.NewPodmanRootlessBackend(isolation.PodmanRootlessConfig{
		BinaryPath: podmanBinary,
	})
	caps, capErr := backend.Capabilities(ctx)

	// Descobre o executável oficial agy, calcula SHA-256 e consulta versão (sem inferência).
	agyBin := strings.TrimSpace(binaryPath)
	if agyBin == "" {
		agyBin = provider.DefaultAntigravityCLIBinary
	}
	agyResolved, agyErr := exec.LookPath(agyBin)
	if agyErr == nil {
		if realP, err := filepath.EvalSymlinks(agyResolved); err == nil {
			agyResolved = realP
		}
	}
	var agySHA string
	agyVersion := "unknown"
	if agyErr == nil {
		agySHA, _ = isolation.ComputeFileSHA256(agyResolved)
		verCtx, verCancel := context.WithTimeout(ctx, 5*time.Second)
		if verOut, err := exec.CommandContext(verCtx, agyResolved, "--version").Output(); err == nil {
			if v := strings.TrimSpace(string(verOut)); v != "" {
				agyVersion = v
			}
		}
		verCancel()
	}

	var extraMounts []isolation.MountSpec
	if agyResolved != "" {
		extraMounts = append(extraMounts, isolation.MountSpec{
			Source:   agyResolved,
			Target:   "/opt/agy",
			ReadOnly: true,
		})
	}

	absRepo, _ := filepath.Abs(repoDir)
	limits := isolation.ResourceLimits{
		MemoryMB: memoryMB,
		PIDsMax:  pidsMax,
		CPUs:     cpus,
	}
	implTelemetry := &selfcycle.ImplementerTelemetry{}
	implCfg := selfcycle.ProviderImplementerConfig{
		Backend:          backend,
		ProviderID:       "antigravity-cli",
		ProviderVersion:  agyVersion,
		TaskID:           selfContributeTaskID,
		Model:            strings.TrimSpace(model),
		Timeout:          timeout,
		Image:            strings.TrimSpace(image),
		ImageDigest:      strings.TrimSpace(imageDigest),
		BinarySHA256:     agySHA,
		ExecutionMode:    selfContributeDefaultExecMode,
		DedicatedHomeDir: strings.TrimSpace(dedicatedHomeDir),
		ExtraMounts:      extraMounts,
		ForbiddenPaths:   []string{absRepo},
		Network:          isolation.NetworkIsolatedPasta,
		Limits:           limits,
		TelemetryOut:     implTelemetry,
	}
	spec := selfcycle.BuildAgentExecutionSpec(implCfg, "<disposable-exported-workspace-without-.git>")
	confCheck := selfcycle.EvaluateAgentConfinement(backend, caps, spec, nil)
	contribAuth := EvaluateContributionAuthorization(
		implCfg.TaskID,
		selfcycle.FirstRealContributionAllowedScope,
		confCheck.ConfigFingerprint,
		authorizeFingerprint,
		acceptContributionRisks,
	)

	var sanitizedArgs []string
	if len(spec.Command) > 1 {
		sanitizedArgs = provider.SanitizeArgsForReport(spec.Command[1:])
	}

	authState := "unconfigured_manual_dedicated_profile_required"
	if strings.TrimSpace(dedicatedHomeDir) != "" {
		authState = "dedicated_profile_path_configured_unverified_for_edits"
	}

	var blocking []string
	if capErr != nil {
		blocking = append(blocking, fmt.Sprintf("PodmanRootlessBackend indisponível: %v", capErr))
	}
	if agyErr != nil {
		blocking = append(blocking, fmt.Sprintf("executável oficial agy não encontrado: %v", agyErr))
	}
	blocking = append(blocking, confCheck.BlockingReasons...)
	if !contribAuth.FingerprintMatched {
		blocking = append(blocking, fmt.Sprintf("autorização não vinculada ao fingerprint atual (%s)", confCheck.ConfigFingerprint))
	}
	if !contribAuth.AllRisksAccepted {
		blocking = append(blocking, fmt.Sprintf("riscos residuais específicos da contribuição não aceitos: %s", strings.Join(contribAuth.MissingRisks, ", ")))
	}

	imgLabel := strings.TrimSpace(image)
	if imgLabel == "" {
		imgLabel = "not_configured"
	}
	digestLabel := strings.TrimSpace(imageDigest)
	if digestLabel == "" {
		digestLabel = "not_configured"
	}

	rep := SelfContributeReport{
		Mode:                     "real_supervised",
		TaskID:                   implCfg.TaskID,
		AuthLevel:                "N2",
		Backend:                  backend.Kind(),
		BackendRuntimeVersion:    caps.RuntimeVersion,
		Image:                    imgLabel,
		ImageDigest:              digestLabel,
		BinarySHA256:             agySHA,
		ConfigFingerprint:        confCheck.ConfigFingerprint,
		WorkspaceStrategy:        "controlled_export_without_git_metadata",
		Mounts:                   spec.EffectiveMounts(),
		XDGEnv:                   isolation.DedicatedHomeEnv(),
		NetworkPolicy:            spec.Network,
		ResourceLimits:           limits,
		ExecutionMode:            selfContributeDefaultExecMode,
		InternalSandboxRequested: true,
		AuthState:                authState,
		ProviderID:               implCfg.ProviderID,
		ProviderVersion:          agyVersion,
		RequestedModel:           implCfg.Model,
		Timeout:                  timeout.String(),
		AllowedScope:             append([]string(nil), selfcycle.FirstRealContributionAllowedScope...),
		SettingsRequested:        `{"useG1Credits":false}`,
		Settings: provider.SettingsEnforcementStatus{
			Requested:           `{"useG1Credits":false}`,
			PreparedLocally:     true,
			AppliedLocally:      false,
			ConfirmedExternally: "unknown",
		},
		SanitizedArgs:    sanitizedArgs,
		ConfinementCheck: confCheck,
		ContributionAuth: &contribAuth,
		ProviderUnknownProperties: []string{
			"compatibilidade do --sandbox interno do agy 1.5.22 com ferramentas de edição dentro do container rootless ainda não comprovada empiricamente",
			"comportamento não interativo de --mode accept-edits sob --print em tarefa de edição ainda não comprovado empiricamente",
			"observed_model permanece unknown no schema JSON retornado pelo agy",
			"tool_invocations_observed permanece unknown no schema JSON retornado pelo agy",
			"confirmação financeira externa pelo servidor do fornecedor permanece unknown (confirmed_externally=unknown)",
		},
		BlockingReasons: blocking,
		ResidualRisksRequiringHumanDecision: []string{
			"dedicated_profile_tool_access: acesso potencial das ferramentas do agente ao perfil OAuth dedicado montado em /agent-home (Arquitetura A)",
			"no_egress_filtering: conectividade externa via pasta sem filtragem integral de egress por allowlist de destinos",
			"lan_access_possible: possível acesso de rede a outros serviços expostos na LAN/gateway",
			"shared_kernel_rootless: limitações inerentes ao isolamento de containers rootless (kernel Linux compartilhado)",
			"internal_sandbox_unverified_for_edits: compatibilidade integral do --sandbox interno do agy 1.5.22 em tarefas de edição no container ainda não comprovada",
			"edit_mode_unverified_non_interactive: modo --mode accept-edits em execução não interativa (--print) anunciado em --help, ainda não validado em edição real",
			"no_external_billing_confirmation: ausência de confirmação financeira externa pelo servidor do fornecedor (confirmed_externally=unknown)",
		},
		HumanApproval: "not_issued",
		ExecutedAt:    time.Now().UTC(),
	}

	if dryRun {
		rep.Mode = "dry_run"
		rep.PromptPreview = selfcycle.BuildFirstContributionPrompt()
		if err := encodeJSONIndented(stdout, rep); err != nil {
			fmt.Fprintf(stderr, "praxis self-contribute: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	// 1. Gate de autorização vinculada (fingerprint + escopo + riscos específicos da contribuição).
	// Aceitação de riscos jamais substitui requisitos obrigatórios de confinamento abaixo.
	if capErr != nil || agyErr != nil || !contribAuth.AllAuthorized || strings.TrimSpace(dedicatedHomeDir) == "" {
		if !contribAuth.AllAuthorized {
			rep.FailureClass = selfcycle.FailureAuthorization
		} else {
			rep.FailureClass = selfcycle.FailureInfrastructure
		}
		rep.Error = fmt.Sprintf("%v: %s", selfcycle.ErrAgentConfinementBlocked, strings.Join(blocking, "; "))
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	// 2. Verificação real determinística de pré-condições de confinamento para o fingerprint atual
	// (sem inferência) antes de emitir ConfinementEvidence de uso único.
	totalStart := time.Now()
	prepStart := time.Now()
	ev, verifyErr := verifyAndIssueContributionConfinement(ctx, backend, caps, spec, agyVersion)
	prepDur := time.Since(prepStart)
	if verifyErr != nil {
		rep.ConfinementCheck = selfcycle.EvaluateAgentConfinement(backend, caps, spec, nil)
		rep.BlockingReasons = append([]string(nil), rep.ConfinementCheck.BlockingReasons...)
		rep.FailureClass = selfcycle.FailureInfrastructure
		rep.StageTimings = &selfcycle.StageTimings{Preparation: prepDur.String(), Total: time.Since(totalStart).String()}
		rep.Error = fmt.Sprintf("%v: %v", selfcycle.ErrAgentConfinementBlocked, verifyErr)
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	implCfg.ConfinementEvidence = ev
	confCheck = selfcycle.EvaluateAgentConfinement(backend, caps, spec, ev)
	rep.ConfinementCheck = confCheck
	// Atualiza blocking_reasons com o estado efetivo pós-emissão de ConfinementEvidence.
	rep.BlockingReasons = append([]string(nil), confCheck.BlockingReasons...)
	if !confCheck.ExternalConfinementGuaranteed {
		rep.FailureClass = selfcycle.FailureInfrastructure
		rep.StageTimings = &selfcycle.StageTimings{Preparation: prepDur.String(), Total: time.Since(totalStart).String()}
		rep.Error = fmt.Sprintf("%v: %s", selfcycle.ErrAgentConfinementBlocked, strings.Join(confCheck.BlockingReasons, "; "))
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	// 3. Caminho de execução real supervisionada (zero retries, zero fallback pago/nativo,
	// sem promoção automática, validação independente com race detector).
	auth, err := provider.NewFinancialAuthority()
	if err != nil {
		rep.FailureClass = selfcycle.FailureSupervisor
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	tmpRoot, err := os.MkdirTemp("", "praxis-self-real-*")
	if err != nil {
		rep.FailureClass = selfcycle.FailureSupervisor
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	finStatus, err := auth.Issue(
		provider.EvidenceSourceHostPolicy,
		"first-real-contribution:"+implCfg.TaskID,
		"owner explicitly authorized single supervised N2 contribution bound to fingerprint "+confCheck.ConfigFingerprint+" under Google AI Pro with useG1Credits=false",
		time.Now().UTC(),
		2*timeout,
	)
	if err != nil {
		rep.FailureClass = selfcycle.FailureAuthorization
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	implCfg.Authority = auth
	implCfg.Financial = finStatus

	isoProbe := isolation.Probe(ctx)
	var capturedMeta *provider.CLIExecutionMetadata
	cycleRes, cycleErr := selfcycle.RunCycle(ctx, selfcycle.CycleRequest{
		SupervisorRoot:     absRepo,
		TargetRepoDir:      absRepo,
		WorktreeBaseDir:    filepath.Join(tmpRoot, "worktrees"),
		EvidenceDir:        filepath.Join(tmpRoot, "evidence"),
		DBPath:             filepath.Join(tmpRoot, "praxis.db"),
		TaskID:             rep.TaskID,
		TaskTitle:          "Adicionar Info.Short() e TestInfoShort em internal/version/",
		TaskObjective:      "Primeira contribuição real N2 supervisionada via PodmanRootlessBackend.",
		AllowedScope:       selfcycle.FirstRealContributionAllowedScope,
		ProviderID:         implCfg.ProviderID,
		Implementer:        selfcycle.NewProviderImplementer(implCfg, &capturedMeta),
		ProviderMetaRef:    &capturedMeta,
		RequiredIsolation:  isolation.LevelSandbox,
		IsolationProbe:     &isoProbe,
		RunRace:            true,
		AllowSimulatedRun:  false,
		CleanupWorktreeEnd: false,
	})
	rep.ProviderMeta = capturedMeta
	if capturedMeta != nil {
		rep.Settings = capturedMeta.Settings
	}
	rep.ContainerMetrics = implTelemetry.ContainerMetrics
	rep.ContainerCleanedUp = implTelemetry.ContainerCleanedUp
	timings := &selfcycle.StageTimings{
		Preparation: prepDur.String(),
		Total:       time.Since(totalStart).String(),
	}
	if implTelemetry.ImplementationDur > 0 {
		timings.Implementation = implTelemetry.ImplementationDur.String()
	}
	if implTelemetry.SyncDur > 0 {
		timings.Sync = implTelemetry.SyncDur.String()
	}
	if cycleErr != nil {
		rep.StageTimings = timings
		rep.FailureClass = selfcycle.ClassifyCycleFailure(cycleErr, nil, capturedMeta)
		rep.Error = cycleErr.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	timings.Audit = cycleRes.StageTimings.Audit
	timings.Validation = cycleRes.StageTimings.Validation
	rep.StageTimings = timings
	rep.CandidateStatus = string(cycleRes.Task.State)
	rep.Verdict = string(cycleRes.Report.Comparison.Verdict)
	rep.VerdictReasons = append([]string(nil), cycleRes.Report.Comparison.Reasons...)
	if cycleRes.Report.CandidateRun != nil {
		cr := cycleRes.Report.CandidateRun
		rep.ValidationStages = &ValidationStagesSummary{
			Format: cr.FormatStatus,
			Vet:    cr.VetStatus,
			Test:   cr.TestStatus,
			Race:   cr.RaceStatus,
			Build:  cr.BuildStatus,
		}
	}
	rep.FailureClass = cycleRes.FailureClass
	rep.FindingsCount = len(cycleRes.Report.Audit.Findings)
	rep.EvidenceDir = cycleRes.Bundle.RunDir
	rep.ManifestHash = cycleRes.Bundle.Manifest.ManifestHash

	raw, _ := json.MarshalIndent(rep, "", "  ")
	_, _ = stdout.Write(append(raw, '\n'))
	return ExitOK
}

// verifyAndIssueContributionConfinement executa verificação determinística offline no
// PodmanRootlessBackend (imagem, digest, perfil dedicado isolado, /opt/agy --version e
// limpeza garantida) antes de emitir uma ConfinementEvidence de uso único vinculada ao fingerprint.
func verifyAndIssueContributionConfinement(
	ctx context.Context,
	backend *isolation.PodmanRootlessBackend,
	caps isolation.BackendCapabilityReport,
	targetSpec isolation.ExecutionSpec,
	expectedAgyVersion string,
) (*selfcycle.ConfinementEvidence, error) {
	probeWS, err := os.MkdirTemp("", "praxis-confinement-probe-*")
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
		"praxis-supervisor-preflight:"+backend.InstanceID(),
		true, true, true,
		time.Now().UTC(),
		ttl,
	)
}

func writeSelfContributeHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis self-contribute [opções]

Prepara ou executa a primeira contribuição real supervisionada (N2) no Project Self
através do PodmanRootlessBackend (com exportação controlada sem .git) e validação
independente em Bubblewrap (sem promoção automática).

Opções:
  -model <id>                       Modelo explicitamente selecionado (padrão: gemini-4-hydrogen-low)
  -timeout <dur>                    Timeout explícito da execução única (padrão: 120s)
  -repo <dir>                       Repositório Praxis alvo (padrão: .)
  -binary <path>                    Caminho opcional para o executável oficial agy (padrão: PATH)
  -image <ref>                      Imagem OCI local autorizada (download implícito desabilitado)
  -image-digest <sha256:...>        Digest verificável da imagem OCI
  -dedicated-home <dir>             Diretório HOME dedicado do perfil de autenticação
  -memory-mb <n>                    Limite de memória em MiB (padrão: 1536)
  -pids-max <n>                     Limite de PIDs (padrão: 256)
  -cpus <f>                         Limite de CPU (padrão: 1.5)
  -authorize-fingerprint <sha256>   Fingerprint exato do dry-run vinculado a esta execução única
  -accept-contribution-risks <csv>  Aceitação explícita (uso único) dos riscos residuais desta contribuição
  -dry-run                          Exibe backend, imagem, mounts, rede, limites e bloqueios sem inferência
  -authorize-real-inference         Autorização explícita para executar 1 tarefa real
  -confirm-no-paid-fallback         Confirmação de Google AI Pro com useG1Credits=false e zero fallback pago
`)
}
