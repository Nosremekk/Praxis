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
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
)

const (
	experimentDefaultModel   = "gemini-4-hydrogen-low"
	experimentFixedPrompt    = "Responda exatamente com: PRAXIS_OK"
	experimentExpectedOutput = "PRAXIS_OK"
	experimentDefaultTimeout = 30 * time.Second
)

// AllResidualRiskCodes define os 6 riscos residuais distintos que exigem aceitação
// explícita por execução única (jamais permanente, jamais substitui confinamento obrigatório).
var AllResidualRiskCodes = []string{
	"dedicated_profile_tool_access",
	"no_egress_filtering",
	"lan_access_possible",
	"shared_kernel_rootless",
	"internal_sandbox_unverified",
	"no_external_billing_confirmation",
}

// ResidualRiskAuthorization registra quais riscos residuais foram explicitamente
// aceitos para esta execução única supervisionada (sem declarar que foram eliminados).
type ResidualRiskAuthorization struct {
	SingleRunOnly bool     `json:"single_run_only"`
	Accepted      []string `json:"accepted,omitempty"`
	Missing       []string `json:"missing,omitempty"`
	AllAccepted   bool     `json:"all_accepted"`
	Note          string   `json:"note"`
}

// EvaluateResidualRiskAcceptance valida deterministicamente a aceitação explícita
// de todos os 6 riscos residuais para uma única execução supervisionada.
func EvaluateResidualRiskAcceptance(rawCSV string) ResidualRiskAuthorization {
	seen := make(map[string]bool)
	for _, part := range strings.Split(rawCSV, ",") {
		k := strings.TrimSpace(part)
		if k != "" {
			seen[k] = true
		}
	}
	auth := ResidualRiskAuthorization{
		SingleRunOnly: true,
		Note:          "aceitação válida exclusivamente para uma única execução supervisionada; não elimina os riscos nem substitui requisitos obrigatórios de confinamento",
	}
	for _, code := range AllResidualRiskCodes {
		if seen[code] {
			auth.Accepted = append(auth.Accepted, code)
		} else {
			auth.Missing = append(auth.Missing, code)
		}
	}
	auth.AllAccepted = len(auth.Missing) == 0
	return auth
}

// ProviderExperimentCriteria consolida os 8 critérios objetivos de sucesso da primeira inferência real.
type ProviderExperimentCriteria struct {
	RealProviderIdentified bool `json:"real_provider_identified"`
	ModelIdentified        bool `json:"model_identified"`
	ExpectedResponseOK     bool `json:"expected_response_ok"`
	CleanTermination       bool `json:"clean_termination"`
	FinancialGuardsApplied bool `json:"financial_guards_applied"`
	EvidencePreserved      bool `json:"evidence_preserved"`
	NoEditToolsExecuted    bool `json:"no_edit_tools_executed"`
	NotSimulated           bool `json:"not_simulated"`
}

func (c ProviderExperimentCriteria) AllMet() bool {
	return c.RealProviderIdentified &&
		c.ModelIdentified &&
		c.ExpectedResponseOK &&
		c.CleanTermination &&
		c.FinancialGuardsApplied &&
		c.EvidencePreserved &&
		c.NoEditToolsExecuted &&
		c.NotSimulated
}

// ProviderExperimentReport representa o artefato sanitizado salvo para auditoria humana.
type ProviderExperimentReport struct {
	Mode                     string                             `json:"mode"` // "dry_run" ou "real_supervised"
	Backend                  string                             `json:"backend"`
	Simulated                bool                               `json:"simulated"`
	ProviderID               string                             `json:"provider_id"`
	ProviderVersion          string                             `json:"provider_version"`
	Transport                provider.TransportKind             `json:"transport"`
	Image                    string                             `json:"image,omitempty"`
	ImageDigest              string                             `json:"image_digest,omitempty"`
	BinarySHA256             string                             `json:"binary_sha256,omitempty"`
	ConfigFingerprint        string                             `json:"config_fingerprint,omitempty"`
	NetworkPolicy            isolation.NetworkPolicy            `json:"network_policy,omitempty"`
	ResourceLimits           *isolation.ResourceLimits          `json:"resource_limits,omitempty"`
	Mounts                   []isolation.MountSpec              `json:"mounts,omitempty"`
	ContainerMetrics         *isolation.ResourceMetrics         `json:"container_metrics,omitempty"`
	ContainerCleanedUp       *bool                              `json:"container_cleaned_up,omitempty"`
	ResidualRisks            *ResidualRiskAuthorization         `json:"residual_risks,omitempty"`
	RequestedModel           string                             `json:"requested_model"`
	ObservedModel            string                             `json:"observed_model"`
	ProviderStatus           string                             `json:"provider_status,omitempty"`
	ProviderDurationSeconds  float64                            `json:"provider_duration_seconds,omitempty"`
	NumTurns                 int                                `json:"num_turns,omitempty"`
	Tokens                   provider.CLITokenUsage             `json:"tokens"`
	Prompt                   string                             `json:"prompt"`
	ExpectedOutput           string                             `json:"expected_output"`
	ObservedOutput           string                             `json:"observed_output,omitempty"`
	Outcome                  provider.Outcome                   `json:"outcome,omitempty"`
	ExitCode                 int                                `json:"exit_code"`
	FailureStage             string                             `json:"failure_stage,omitempty"`
	ErrorKind                provider.ErrorKind                 `json:"error_kind,omitempty"`
	Duration                 string                             `json:"duration,omitempty"`
	UsageObserved            string                             `json:"usage_observed"`
	Settings                 provider.SettingsEnforcementStatus `json:"settings"`
	WorkspaceClean           bool                               `json:"workspace_clean"`
	ToolInvocationsObserved  string                             `json:"tool_invocations_observed"`
	NoEditToolsExecutedState string                             `json:"no_edit_tools_executed_state"`
	EnvBlockedCount          int                                `json:"env_blocked_count"`
	SanitizedArgs            []string                           `json:"sanitized_args,omitempty"`
	StderrPreview            string                             `json:"stderr_preview,omitempty"`
	StderrTruncated          bool                               `json:"stderr_truncated"`
	StdoutPreview            string                             `json:"stdout_preview,omitempty"`
	StdoutTruncated          bool                               `json:"stdout_truncated"`
	Events                   []provider.Event                   `json:"events,omitempty"`
	Criteria                 ProviderExperimentCriteria         `json:"criteria"`
	AllCriteriaMet           bool                               `json:"all_criteria_met"`
	EvidenceFile             string                             `json:"evidence_file,omitempty"`
	BlockingReasons          []string                           `json:"blocking_reasons,omitempty"`
	Error                    string                             `json:"error,omitempty"`
	ExecutedAt               time.Time                          `json:"executed_at"`
	CommandPreview           []string                           `json:"command_preview,omitempty"`
	FinancialNotice          string                             `json:"financial_notice"`
}

func runProviderExperiment(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis provider-experiment", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		backendMode            string
		model                  string
		timeout                time.Duration
		evidenceDir            string
		binaryPath             string
		podmanBinary           string
		image                  string
		imageDigest            string
		dedicatedHomeDir       string
		memoryMB               int
		pidsMax                int
		cpus                   float64
		acceptResidualRisks    string
		dryRun                 bool
		authorizeRealInference bool
		confirmNoPaidFallback  bool
	)

	fs.StringVar(&backendMode, "backend", "native", "backend de execução: native ou podman (PodmanRootlessBackend)")
	fs.StringVar(&model, "model", experimentDefaultModel, "modelo explicitamente selecionado (sem substituição automática)")
	fs.DurationVar(&timeout, "timeout", experimentDefaultTimeout, "timeout explícito da solicitação única (ex.: 30s ou 60s)")
	fs.StringVar(&evidenceDir, "evidence-dir", "", "diretório para preservar o relatório sanitizado (padrão: /tmp/praxis-real-exp-*)")
	fs.StringVar(&binaryPath, "binary", "", "caminho opcional para o executável oficial agy (padrão: descoberta via PATH)")
	fs.StringVar(&podmanBinary, "podman-binary", isolation.DefaultPodmanBinary, "caminho opcional para o executável podman (usado com -backend podman)")
	fs.StringVar(&image, "image", selfContributeDefaultImage, "imagem OCI local autorizada (usada com -backend podman)")
	fs.StringVar(&imageDigest, "image-digest", selfContributeDefaultImageDigest, "digest verificável da imagem OCI (usado com -backend podman)")
	fs.StringVar(&dedicatedHomeDir, "dedicated-home", "", "diretório HOME dedicado do perfil de autenticação (obrigatório com -backend podman)")
	fs.IntVar(&memoryMB, "memory-mb", selfContributeDefaultMemoryMB, "limite de memória do container em MiB (usado com -backend podman)")
	fs.IntVar(&pidsMax, "pids-max", selfContributeDefaultPIDsMax, "limite de PIDs do container (usado com -backend podman)")
	fs.Float64Var(&cpus, "cpus", selfContributeDefaultCPUs, "limite de CPU do container (usado com -backend podman)")
	fs.StringVar(&acceptResidualRisks, "accept-residual-risks", "", "lista separada por vírgula dos 6 códigos de risco residual aceitos para esta execução única")
	fs.BoolVar(&dryRun, "dry-run", false, "executa apenas verificações determinísticas e exibe o plano sem realizar inferência")
	fs.BoolVar(&authorizeRealInference, "authorize-real-inference", false, "autorização explícita do proprietário para executar 1 inferência real")
	fs.BoolVar(&confirmNoPaidFallback, "confirm-no-paid-fallback", false, "confirmação explícita de Google AI Pro sem AI Credits habilitados nem fallback pago")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeProviderExperimentHelp(stdout)
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis provider-experiment: %v\n", err)
		return ExitUsage
	}

	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "praxis provider-experiment: argumentos inesperados: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}

	if !dryRun && (!authorizeRealInference || !confirmNoPaidFallback) {
		fmt.Fprintln(stderr, "praxis provider-experiment: bloqueado fail-closed.")
		fmt.Fprintln(stderr, "A primeira inferência real requer revisão financeira/contratual e autorização explícita:")
		fmt.Fprintln(stderr, "  -authorize-real-inference -confirm-no-paid-fallback")
		fmt.Fprintln(stderr, "Para inspecionar sem inferência, utilize -dry-run.")
		return ExitUsage
	}

	if strings.EqualFold(strings.TrimSpace(backendMode), "podman") {
		return runProviderExperimentPodman(podmanExpOpts{
			model:               strings.TrimSpace(model),
			timeout:             timeout,
			evidenceDir:         evidenceDir,
			binaryPath:          binaryPath,
			podmanBinary:        podmanBinary,
			image:               strings.TrimSpace(image),
			imageDigest:         strings.TrimSpace(imageDigest),
			dedicatedHomeDir:    strings.TrimSpace(dedicatedHomeDir),
			limits:              isolation.ResourceLimits{MemoryMB: memoryMB, PIDsMax: pidsMax, CPUs: cpus},
			acceptResidualRisks: acceptResidualRisks,
			dryRun:              dryRun,
		}, stdout, stderr)
	}

	if !strings.EqualFold(strings.TrimSpace(backendMode), "native") {
		fmt.Fprintf(stderr, "praxis provider-experiment: backend inválido %q (use native ou podman)\n", backendMode)
		return ExitUsage
	}

	return runProviderExperimentNative(model, timeout, evidenceDir, binaryPath, dryRun, stdout, stderr)
}

type podmanExpOpts struct {
	model               string
	timeout             time.Duration
	evidenceDir         string
	binaryPath          string
	podmanBinary        string
	image               string
	imageDigest         string
	dedicatedHomeDir    string
	limits              isolation.ResourceLimits
	acceptResidualRisks string
	dryRun              bool
}

func runProviderExperimentPodman(opts podmanExpOpts, stdout, stderr io.Writer) int {
	ctx := context.Background()
	riskAuth := EvaluateResidualRiskAcceptance(opts.acceptResidualRisks)

	backend := isolation.NewPodmanRootlessBackend(isolation.PodmanRootlessConfig{
		BinaryPath: opts.podmanBinary,
	})
	caps, capErr := backend.Capabilities(ctx)

	// Descobre e calcula SHA-256 do executável oficial agy montado externamente.
	agyBin := strings.TrimSpace(opts.binaryPath)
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

	// Constrói argumentos via AntigravityCLIProvider (reutilizando o adaptador existente,
	// sem --disable-slash-commands para manter --mode plan efetivo e preservando --sandbox).
	auth, err := provider.NewFinancialAuthority()
	if err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: inicializar autoridade financeira: %v\n", err)
		return ExitError
	}
	cliCfg := provider.DefaultSafeAntigravityCLIConfig(auth)
	cliCfg.DisableSlashCmds = false // preserva efetividade de --mode plan no agy 1.5.21+
	cliProv := provider.NewAntigravityCLIProvider(cliCfg)
	agyArgs := cliProv.BuildArgs(opts.model, opts.timeout, `{"useG1Credits":false}`, nil, experimentFixedPrompt)

	mounts := []isolation.MountSpec{}
	if agyResolved != "" {
		mounts = append(mounts, isolation.MountSpec{Source: agyResolved, Target: "/opt/agy", ReadOnly: true})
	}

	spec := isolation.ExecutionSpec{
		TaskID:           "confined-exp-001",
		Image:            opts.image,
		ImageDigest:      opts.imageDigest,
		BinarySHA256:     agySHA,
		WorkDir:          "<disposable-empty-workspace>",
		ContainerWorkDir: isolation.DefaultContainerWorkDir,
		DedicatedHomeDir: opts.dedicatedHomeDir,
		Mounts:           mounts,
		Network:          isolation.NetworkIsolatedPasta,
		Limits:           opts.limits,
		Timeout:          opts.timeout,
		Command:          append([]string{"/opt/agy"}, agyArgs...),
	}
	fp := spec.Fingerprint(backend.Kind(), caps.RuntimeVersion)

	var blocking []string
	if capErr != nil {
		blocking = append(blocking, fmt.Sprintf("PodmanRootlessBackend indisponível: %v", capErr))
	}
	if agyErr != nil {
		blocking = append(blocking, fmt.Sprintf("executável oficial agy não encontrado: %v", agyErr))
	}
	if opts.dedicatedHomeDir == "" {
		blocking = append(blocking, "perfil dedicado (-dedicated-home) não informado")
	}
	if !riskAuth.AllAccepted {
		blocking = append(blocking, fmt.Sprintf("riscos residuais ainda não aceitos explicitamente para esta execução: %s", strings.Join(riskAuth.Missing, ", ")))
	}

	report := ProviderExperimentReport{
		Mode:                     "real_supervised",
		Backend:                  string(backend.Kind()),
		Simulated:                false,
		ProviderID:               "antigravity-cli",
		ProviderVersion:          agyVersion,
		Transport:                provider.TransportCLI,
		Image:                    opts.image,
		ImageDigest:              opts.imageDigest,
		BinarySHA256:             agySHA,
		ConfigFingerprint:        fp,
		NetworkPolicy:            spec.Network,
		ResourceLimits:           &opts.limits,
		Mounts:                   spec.EffectiveMounts(),
		ResidualRisks:            &riskAuth,
		RequestedModel:           opts.model,
		ObservedModel:            "unknown",
		Prompt:                   experimentFixedPrompt,
		ExpectedOutput:           experimentExpectedOutput,
		ExitCode:                 -1,
		UsageObserved:            "unavailable",
		ToolInvocationsObserved:  "unknown",
		NoEditToolsExecutedState: "unknown",
		SanitizedArgs:            provider.SanitizeArgsForReport(agyArgs),
		Settings: provider.SettingsEnforcementStatus{
			Requested:           `{"useG1Credits":false}`,
			PreparedLocally:     true,
			AppliedLocally:      false,
			ConfirmedExternally: "unknown",
		},
		BlockingReasons: blocking,
		ExecutedAt:      time.Now().UTC(),
		FinancialNotice: "Execução confinada via PodmanRootlessBackend (sem fallback nativo); --settings {\"useG1Credits\":false} preparado localmente (não executado em dry-run); confirmação externa permanece unknown.",
	}

	if opts.dryRun {
		report.Mode = "dry_run"
		report.ExitCode = 0
		report.CommandPreview = append([]string{"/opt/agy"}, agyArgs...)
		if err := encodeJSONIndented(stdout, report); err != nil {
			fmt.Fprintf(stderr, "praxis provider-experiment: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	// Bloqueio fail-closed se houver qualquer pré-condição ou risco residual não aceito (sem fallback nativo!).
	if len(blocking) > 0 {
		report.FailureStage = "confinement_or_risk_gate"
		report.ErrorKind = provider.ErrKindFinancialBlocked
		report.Error = "execução confinada bloqueada fail-closed: " + strings.Join(blocking, "; ")
		_ = encodeJSONIndented(stdout, report)
		return ExitError
	}

	// Workspace descartável vazio (nenhum código de projeto real).
	disposableWorkspace, err := os.MkdirTemp("", "praxis-confined-exp-ws-*")
	if err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: criar workspace descartável: %v\n", err)
		return ExitError
	}
	defer os.RemoveAll(disposableWorkspace)

	spec.WorkDir = disposableWorkspace
	report.Mounts = spec.EffectiveMounts()
	beforeSnap, _ := snapshotDirSimple(disposableWorkspace)

	if err := backend.Prepare(ctx, spec); err != nil {
		report.FailureStage = "backend_prepare"
		report.ErrorKind = provider.ErrKindUnavailable
		report.Error = err.Error()
		_ = encodeJSONIndented(stdout, report)
		return ExitError
	}

	// Emissão de atestação financeira HMAC para esta execução única.
	finStatus, err := auth.Issue(
		provider.EvidenceSourceHostPolicy,
		"single-confined-experiment:antigravity-cli",
		"owner explicitly authorized single confined request under Google AI Pro with useG1Credits=false",
		time.Now().UTC(),
		2*opts.timeout,
	)
	if err != nil {
		report.Error = err.Error()
		_ = encodeJSONIndented(stdout, report)
		return ExitError
	}

	// Execução única exclusivamente dentro do PodmanRootlessBackend (zero retries, zero fallback nativo).
	report.Settings.AppliedLocally = true
	report.FinancialNotice = "Execução confinada via PodmanRootlessBackend (sem fallback nativo); --settings {\"useG1Credits\":false} aplicado localmente na invocação; confirmação externa permanece unknown."
	outcome, runErr := backend.Run(ctx, spec)
	afterSnap, _ := snapshotDirSimple(disposableWorkspace)
	workspaceClean := mapsEqualSimple(beforeSnap, afterSnap)

	cleaned := outcome.CleanedUp
	report.ContainerCleanedUp = &cleaned
	report.ContainerMetrics = &outcome.Metrics
	report.ExitCode = outcome.ExitCode
	report.Duration = outcome.Metrics.WallDuration.String()
	report.WorkspaceClean = workspaceClean
	report.StdoutPreview, report.StdoutTruncated = provider.SanitizeDiagnosticText(outcome.Stdout, provider.DefaultDiagnosticPreviewMax)
	report.StderrPreview, report.StderrTruncated = provider.SanitizeDiagnosticText(outcome.Stderr, provider.DefaultDiagnosticPreviewMax)

	if runErr != nil {
		report.Outcome = provider.OutcomeFailed
		if outcome.TimedOut {
			report.Outcome = provider.OutcomeTimeout
		} else if outcome.Canceled {
			report.Outcome = provider.OutcomeCanceled
		}
		report.FailureStage = "podman_run"
		report.Error = runErr.Error()
	} else {
		report.Outcome = provider.OutcomeSucceeded
		var raw map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(outcome.Stdout)), &raw); err == nil {
			if s, ok := raw["response"].(string); ok {
				report.ObservedOutput = strings.TrimSpace(s)
			}
			if st, ok := raw["status"].(string); ok {
				report.ProviderStatus = st
			}
			if d, ok := raw["duration_seconds"].(float64); ok {
				report.ProviderDurationSeconds = d
			}
			if n, ok := raw["num_turns"].(float64); ok {
				report.NumTurns = int(n)
			}
			if m, ok := raw["model"].(string); ok && strings.TrimSpace(m) != "" {
				report.ObservedModel = strings.TrimSpace(m)
			}
			if uRaw, ok := raw["usage"]; ok && uRaw != nil {
				if b, err := json.Marshal(uRaw); err == nil {
					report.UsageObserved = string(b)
					var u provider.CLITokenUsage
					if json.Unmarshal(b, &u) == nil {
						u.Available = true
						report.Tokens = u
					}
				}
			}
		}
	}

	evDir := strings.TrimSpace(opts.evidenceDir)
	if evDir == "" {
		evDir, err = os.MkdirTemp("", "praxis-confined-exp-*")
		if err != nil {
			fmt.Fprintf(stderr, "praxis provider-experiment: criar diretório de evidências: %v\n", err)
			return ExitError
		}
	} else if err := os.MkdirAll(evDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: preparar diretório de evidências: %v\n", err)
		return ExitError
	}
	evFile := filepath.Join(evDir, "experiment-report.json")
	report.EvidenceFile = evFile

	report.Criteria = ProviderExperimentCriteria{
		RealProviderIdentified: report.ProviderID == "antigravity-cli" && report.BinarySHA256 != "",
		ModelIdentified:        report.ObservedModel != "" && report.ObservedModel != "unknown" && report.ObservedModel == report.RequestedModel,
		ExpectedResponseOK:     report.ObservedOutput == experimentExpectedOutput,
		CleanTermination:       runErr == nil && report.Outcome == provider.OutcomeSucceeded && report.ExitCode == 0 && outcome.CleanedUp,
		FinancialGuardsApplied: report.Settings.AppliedLocally && finStatus.IsAttested(),
		EvidencePreserved:      true,
		NoEditToolsExecuted:    report.NoEditToolsExecutedState == "verified_no_tools",
		NotSimulated:           !report.Simulated,
	}
	report.AllCriteriaMet = report.Criteria.AllMet()

	rawReport, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: serializar relatório: %v\n", err)
		return ExitError
	}
	if err := os.WriteFile(evFile, append(rawReport, '\n'), 0o600); err != nil {
		report.Error = fmt.Sprintf("failed to save evidence: %v", err)
		_ = encodeJSONIndented(stdout, report)
		return ExitError
	}
	_, _ = stdout.Write(append(rawReport, '\n'))
	if !report.AllCriteriaMet {
		return ExitError
	}
	return ExitOK
}

func runProviderExperimentNative(model string, timeout time.Duration, evidenceDir, binaryPath string, dryRun bool, stdout, stderr io.Writer) int {
	auth, err := provider.NewFinancialAuthority()
	if err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: falha ao inicializar autoridade financeira: %v\n", err)
		return ExitError
	}

	cfg := provider.DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = binaryPath
	cliProv := provider.NewAntigravityCLIProvider(cfg)

	var prov provider.Provider = cliProv

	ctx := context.Background()
	probeRes, probeErr := prov.Probe(ctx)
	info := prov.Info()

	report := ProviderExperimentReport{
		Mode:                     "real_supervised",
		Backend:                  "native",
		Simulated:                false,
		ProviderID:               info.ID,
		ProviderVersion:          info.Version,
		Transport:                info.Transport,
		RequestedModel:           strings.TrimSpace(model),
		ObservedModel:            "unknown",
		Prompt:                   experimentFixedPrompt,
		ExpectedOutput:           experimentExpectedOutput,
		ExitCode:                 -1,
		UsageObserved:            "unavailable",
		ToolInvocationsObserved:  "unknown",
		NoEditToolsExecutedState: "unknown",
		Settings: provider.SettingsEnforcementStatus{
			Requested:           `{"useG1Credits":false}`,
			AppliedLocally:      false,
			ConfirmedExternally: "unknown",
		},
		ExecutedAt:      time.Now().UTC(),
		FinancialNotice: "Google AI Pro supervisionado; --settings {\"useG1Credits\":false} e BuildSafeEnv aplicados localmente; confirmação externa pelo servidor permanece unknown.",
	}

	if probeErr != nil {
		report.FailureStage = "probe"
		report.ErrorKind = provider.KindOf(probeErr)
		report.Error = probeErr.Error()
		_ = encodeJSONIndented(stdout, report)
		return ExitError
	}

	report.ProviderVersion = probeRes.Info.Version

	if dryRun {
		report.Mode = "dry_run"
		report.ExitCode = 0
		report.Settings.PreparedLocally = true
		report.Settings.AppliedLocally = false
		previewArgs := cliProv.BuildArgs(strings.TrimSpace(model), timeout, `{"useG1Credits":false}`, nil, experimentFixedPrompt)
		report.SanitizedArgs = provider.SanitizeArgsForReport(previewArgs)
		report.CommandPreview = append([]string{provider.DefaultAntigravityCLIBinary}, previewArgs...)
		if err := encodeJSONIndented(stdout, report); err != nil {
			fmt.Fprintf(stderr, "praxis provider-experiment: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	disposableWorkspace, err := os.MkdirTemp("", "praxis-exp-workspace-*")
	if err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: criar workspace descartável: %v\n", err)
		return ExitError
	}
	defer os.RemoveAll(disposableWorkspace)

	now := time.Now().UTC()
	ttl := 2 * timeout
	if ttl < time.Minute {
		ttl = time.Minute
	}
	finStatus, err := auth.Issue(
		provider.EvidenceSourceHostPolicy,
		"single-supervised-experiment:antigravity-cli",
		"owner explicitly authorized single supervised request under Google AI Pro with useG1Credits=false and zero paid fallback",
		now,
		ttl,
	)
	if err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: emitir atestação financeira: %v\n", err)
		return ExitError
	}

	execRes, execErr := prov.Execute(ctx, provider.ExecutionRequest{
		TaskID:       "first-real-inference-exp-001",
		Prompt:       experimentFixedPrompt,
		Model:        strings.TrimSpace(model),
		WorkspaceDir: disposableWorkspace,
		Timeout:      timeout,
		Financial:    finStatus,
	}, nil)

	report.Outcome = execRes.Outcome
	report.ObservedOutput = strings.TrimSpace(execRes.Output)
	report.Duration = execRes.Duration.String()
	report.Events = execRes.Events

	var meta provider.CLIExecutionMetadata
	if execRes.Note != "" && json.Unmarshal([]byte(execRes.Note), &meta) == nil {
		report.ObservedModel = meta.ObservedModel
		report.ProviderStatus = meta.ProviderStatus
		report.ProviderDurationSeconds = meta.ProviderDurationSeconds
		report.NumTurns = meta.NumTurns
		report.Tokens = meta.Tokens
		report.UsageObserved = meta.UsageObserved
		report.WorkspaceClean = meta.WorkspaceClean
		report.ToolInvocationsObserved = meta.ToolInvocationsObserved
		report.NoEditToolsExecutedState = meta.NoEditToolsExecutedState
		report.EnvBlockedCount = meta.EnvBlockedCount
		report.ExitCode = meta.ExitCode
		report.FailureStage = meta.FailureStage
		report.ErrorKind = meta.ErrorKind
		report.SanitizedArgs = meta.SanitizedArgs
		report.StderrPreview = meta.StderrPreview
		report.StderrTruncated = meta.StderrTruncated
		report.StdoutPreview = meta.StdoutPreview
		report.StdoutTruncated = meta.StdoutTruncated
		report.Settings = meta.Settings
	}

	if execErr != nil {
		report.Error = execErr.Error()
		if report.ErrorKind == "" {
			report.ErrorKind = provider.KindOf(execErr)
		}
	}

	evDir := strings.TrimSpace(evidenceDir)
	if evDir == "" {
		evDir, err = os.MkdirTemp("", "praxis-real-exp-*")
		if err != nil {
			fmt.Fprintf(stderr, "praxis provider-experiment: criar diretório de evidências: %v\n", err)
			return ExitError
		}
	} else if err := os.MkdirAll(evDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: preparar diretório de evidências: %v\n", err)
		return ExitError
	}
	evFile := filepath.Join(evDir, "experiment-report.json")
	report.EvidenceFile = evFile

	report.Criteria = ProviderExperimentCriteria{
		RealProviderIdentified: report.ProviderID == "antigravity-cli" && report.ProviderVersion != "" && report.ProviderVersion != "unknown",
		ModelIdentified:        report.ObservedModel != "" && report.ObservedModel != "unknown" && report.ObservedModel == report.RequestedModel,
		ExpectedResponseOK:     report.ObservedOutput == experimentExpectedOutput,
		CleanTermination:       execErr == nil && report.Outcome == provider.OutcomeSucceeded && report.ExitCode == 0,
		FinancialGuardsApplied: report.Settings.AppliedLocally && report.Settings.Requested == `{"useG1Credits":false}` && finStatus.IsAttested(),
		EvidencePreserved:      true,
		NoEditToolsExecuted:    report.NoEditToolsExecutedState == "verified_no_tools",
		NotSimulated:           !report.Simulated,
	}
	report.AllCriteriaMet = report.Criteria.AllMet()

	rawReport, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: serializar relatório: %v\n", err)
		return ExitError
	}
	if err := os.WriteFile(evFile, append(rawReport, '\n'), 0o600); err != nil {
		report.Criteria.EvidencePreserved = false
		report.AllCriteriaMet = false
		report.Error = fmt.Sprintf("failed to save evidence: %v", err)
		_ = encodeJSONIndented(stdout, report)
		return ExitError
	}

	_, _ = stdout.Write(append(rawReport, '\n'))
	if !report.AllCriteriaMet {
		return ExitError
	}
	return ExitOK
}

func snapshotDirSimple(root string) (map[string]string, error) {
	snap := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." {
			return nil
		}
		if d.IsDir() {
			snap[rel] = "dir"
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		_, _ = io.Copy(h, f)
		snap[rel] = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	return snap, err
}

func mapsEqualSimple(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func encodeJSONIndented(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func writeProviderExperimentHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis provider-experiment [opções]

Executa o experimento mínimo supervisionado ("Responda exatamente com: PRAXIS_OK")
via transporte CLI (native) ou confinado via PodmanRootlessBackend (-backend podman).

Opções:
  -backend <native|podman>       Backend de execução (padrão: native)
  -model <id>                    Modelo explicitamente selecionado (padrão: gemini-4-hydrogen-low)
  -timeout <dur>                 Timeout explícito da solicitação única (padrão: 30s)
  -image <ref>                   Imagem OCI local (com -backend podman)
  -image-digest <sha256:...>     Digest verificável da imagem OCI (com -backend podman)
  -dedicated-home <dir>          HOME dedicado do perfil de autenticação (com -backend podman)
  -memory-mb <n>                 Limite de memória em MiB (padrão: 1536)
  -pids-max <n>                  Limite de PIDs (padrão: 256)
  -cpus <f>                      Limite de CPU (padrão: 1.5)
  -accept-residual-risks <csv>   Aceitação explícita (uso único) dos 6 códigos de risco residual
  -evidence-dir <dir>            Diretório para preservar o relatório sanitizado
  -dry-run                       Executa apenas verificações e exibe o plano sem inferência
  -authorize-real-inference      Autorização explícita para executar 1 inferência real
  -confirm-no-paid-fallback      Confirmação de Google AI Pro sem AI Credits / sem fallback pago
`)
}
