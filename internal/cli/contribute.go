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

// ExternalContributionReport consolida o plano completo (dry-run) ou resultado real
// de uma contribuição supervisionada em qualquer projeto Git autorizado (Go ou Python).
type ExternalContributionReport struct {
	Mode                                string                             `json:"mode"` // "dry_run" ou "real_supervised"
	ProjectID                           string                             `json:"project_id"`
	TargetRepo                          string                             `json:"target_repo"`
	TargetRepoCanonical                 string                             `json:"target_repo_canonical,omitempty"`
	SupervisorRoot                      string                             `json:"supervisor_root"`
	BaseCommit                          string                             `json:"base_commit,omitempty"`
	TaskID                              string                             `json:"task_id"`
	Objective                           string                             `json:"objective,omitempty"`
	AuthLevel                           string                             `json:"auth_level"`
	AllowedScope                        []string                           `json:"allowed_scope"`
	ValidatorProfile                    validator.ValidationProfile        `json:"validator_profile"`
	DocPolicy                           *validator.DocValidationPolicy     `json:"doc_policy,omitempty"`
	PythonInterpreter                   string                             `json:"python_interpreter,omitempty"`
	PythonFramework                     validator.PythonTestFramework      `json:"python_framework,omitempty"`
	PythonVenvDir                       string                             `json:"python_venv_dir,omitempty"`
	PythonVenvInfo                      *validator.PythonVenvInfo          `json:"python_venv_info,omitempty"`
	Backend                             isolation.BackendKind              `json:"backend"`
	BackendRuntimeVersion               string                             `json:"backend_runtime_version,omitempty"`
	Image                               string                             `json:"image"`
	ImageDigest                         string                             `json:"image_digest"`
	BinarySHA256                        string                             `json:"binary_sha256,omitempty"`
	SpecFingerprint                     string                             `json:"spec_fingerprint,omitempty"`
	ExecutionFingerprint                string                             `json:"execution_fingerprint,omitempty"`
	PromptSHA256                        string                             `json:"prompt_sha256,omitempty"`
	Mounts                              []isolation.MountSpec              `json:"mounts"`
	XDGEnv                              []string                           `json:"xdg_env,omitempty"`
	NetworkPolicy                       isolation.NetworkPolicy            `json:"network_policy"`
	ResourceLimits                      isolation.ResourceLimits           `json:"resource_limits"`
	ContainerMetrics                    *isolation.ResourceMetrics         `json:"container_metrics,omitempty"`
	ContainerCleanedUp                  *bool                              `json:"container_cleaned_up,omitempty"`
	StageTimings                        *selfcycle.StageTimings            `json:"stage_timings,omitempty"`
	ExecutionMode                       string                             `json:"execution_mode"`
	InternalSandboxRequested            bool                               `json:"internal_sandbox_requested"`
	ProviderID                          string                             `json:"provider_id"`
	ProviderVersion                     string                             `json:"provider_version"`
	RequestedModel                      string                             `json:"requested_model"`
	RequestedEffort                     string                             `json:"requested_effort,omitempty"`
	EffectiveEffortMode                 string                             `json:"effective_effort_mode,omitempty"`
	PreparedSanitizedArgs               []string                           `json:"prepared_sanitized_args,omitempty"`
	Timeout                             string                             `json:"timeout"`
	Settings                            provider.SettingsEnforcementStatus `json:"settings"`
	ConfinementCheck                    selfcycle.AgentConfinementCheck    `json:"confinement_check"`
	ContributionAuth                    *ContributionAuthorization         `json:"contribution_auth,omitempty"`
	BlockingReasons                     []string                           `json:"blocking_reasons,omitempty"`
	ResidualRisksRequiringHumanDecision []string                           `json:"residual_risks_requiring_human_decision,omitempty"`
	CandidateStatus                     string                             `json:"candidate_status,omitempty"`
	Verdict                             string                             `json:"verdict,omitempty"`
	OperationalOutcome                  string                             `json:"operational_outcome,omitempty"`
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

// ComputeExternalExecutionFingerprint vincula deterministicamente a autorização de uso único
// ao projeto, repositório, baseline, tarefa, escopo, prompt, perfil, ambiente Python,
// modelo, nível de autorização, timeout, modo de execução e spec do backend.
func ComputeExternalExecutionFingerprint(
	projectID, targetRepo, baseCommit, taskID string,
	allowedScope []string,
	promptSHA256 string,
	profile validator.ValidationProfile,
	pythonVenv, pythonFW, model, authLevel, timeoutStr, execMode, specFP string,
) string {
	return ComputeExternalExecutionFingerprintWithDocPolicy(
		projectID, targetRepo, baseCommit, taskID,
		allowedScope, promptSHA256, profile,
		pythonVenv, pythonFW, nil,
		model, "", authLevel, timeoutStr, execMode, specFP,
	)
}

// ComputeExternalExecutionFingerprintWithDocPolicy estende ComputeExternalExecutionFingerprint
// vinculando também a política documental (seções obrigatórias, extensões e limites) e a seleção efetiva de esforço.
func ComputeExternalExecutionFingerprintWithDocPolicy(
	projectID, targetRepo, baseCommit, taskID string,
	allowedScope []string,
	promptSHA256 string,
	profile validator.ValidationProfile,
	pythonVenv, pythonFW string,
	docPolicy *validator.DocValidationPolicy,
	model, effort, authLevel, timeoutStr, execMode, specFP string,
) string {
	payload := struct {
		Project   string                         `json:"project"`
		Repo      string                         `json:"repo"`
		Base      string                         `json:"base"`
		Task      string                         `json:"task"`
		Scope     []string                       `json:"scope"`
		PromptSHA string                         `json:"prompt_sha"`
		Profile   validator.ValidationProfile    `json:"profile"`
		Venv      string                         `json:"venv,omitempty"`
		PyFW      string                         `json:"py_fw,omitempty"`
		DocPolicy *validator.DocValidationPolicy `json:"doc_policy,omitempty"`
		Model     string                         `json:"model"`
		Effort    string                         `json:"effort,omitempty"`
		AuthLevel string                         `json:"auth_level"`
		Timeout   string                         `json:"timeout"`
		ExecMode  string                         `json:"exec_mode"`
		SpecFP    string                         `json:"spec_fp"`
	}{
		Project:   projectID,
		Repo:      filepath.Clean(targetRepo),
		Base:      baseCommit,
		Task:      taskID,
		Scope:     allowedScope,
		PromptSHA: promptSHA256,
		Profile:   profile,
		Venv:      pythonVenv,
		PyFW:      pythonFW,
		DocPolicy: docPolicy,
		Model:     model,
		Effort:    effort,
		AuthLevel: authLevel,
		Timeout:   timeoutStr,
		ExecMode:  execMode,
		SpecFP:    specFP,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func runContribute(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis contribute", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		projectID               string
		repoDir                 string
		supervisorRoot          string
		taskID                  string
		objective               string
		scopeCSV                string
		promptFile              string
		profileName             string
		requiredSectionsCSV     string
		docMaxBytes             int64
		pythonVenvDir           string
		pythonFramework         string
		model                   string
		effort                  string
		timeout                 time.Duration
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

	fs.StringVar(&projectID, "project", "", "ID do projeto alvo (obrigatório; ex.: lectoria)")
	fs.StringVar(&repoDir, "repo", "", "caminho do repositório Git alvo (obrigatório; nunca modifica a branch principal)")
	fs.StringVar(&supervisorRoot, "supervisor-root", ".", "caminho do repositório supervisor Praxis protegido pelo SelfGuard")
	fs.StringVar(&taskID, "task-id", "", "identificador único da tarefa (obrigatório)")
	fs.StringVar(&objective, "objective", "", "objetivo curto da tarefa")
	fs.StringVar(&scopeCSV, "scope", "", "lista separada por vírgula de arquivos/prefixos autorizados (obrigatório)")
	fs.StringVar(&promptFile, "prompt-file", "", "arquivo contendo o prompt autorizado (obrigatório)")
	fs.StringVar(&profileName, "profile", "go", "perfil de validação independente: go, python ou documentation")
	fs.StringVar(&requiredSectionsCSV, "required-sections", "", "seções Markdown obrigatórias separadas por vírgula (perfil documentation)")
	fs.Int64Var(&docMaxBytes, "doc-max-bytes", 0, "limite máximo em bytes por arquivo Markdown (perfil documentation; padrão 512 KiB)")
	fs.StringVar(&pythonVenvDir, "python-venv", "", "caminho absoluto do virtualenv Python montado :ro (opcional)")
	fs.StringVar(&pythonFramework, "python-framework", "", "framework de testes Python explícito: unittest ou pytest (auto via config se vazio)")
	fs.StringVar(&model, "model", selfContributeDefaultModel, "modelo explicitamente selecionado (sem substituição automática)")
	fs.StringVar(&effort, "effort", "", "nível de esforço opcional (low|medium|high|xhigh|max; omitido por padrão quando o ID do modelo já define o esforço)")
	fs.DurationVar(&timeout, "timeout", selfContributeDefaultTimeout, "timeout explícito da execução única (ex.: 120s)")
	fs.StringVar(&binaryPath, "binary", "", "caminho opcional para o executável oficial agy (padrão: PATH)")
	fs.StringVar(&podmanBinary, "podman-binary", isolation.DefaultPodmanBinary, "caminho opcional para o executável podman")
	fs.StringVar(&image, "image", selfContributeDefaultImage, "imagem OCI local autorizada (sem download implícito)")
	fs.StringVar(&imageDigest, "image-digest", selfContributeDefaultImageDigest, "digest verificável da imagem OCI")
	fs.StringVar(&dedicatedHomeDir, "dedicated-home", "", "diretório HOME dedicado do perfil de autenticação (nunca o $HOME pessoal)")
	fs.IntVar(&memoryMB, "memory-mb", selfContributeDefaultMemoryMB, "limite de memória do container em MiB")
	fs.IntVar(&pidsMax, "pids-max", selfContributeDefaultPIDsMax, "limite de processos do container")
	fs.Float64Var(&cpus, "cpus", selfContributeDefaultCPUs, "limite de CPU do container")
	fs.StringVar(&authorizeFingerprint, "authorize-fingerprint", "", "execution_fingerprint exato do dry-run vinculado a projeto, tarefa, prompt e perfil")
	fs.StringVar(&acceptContributionRisks, "accept-contribution-risks", "", "lista separada por vírgula dos códigos de risco residual aceitos para esta execução única")
	fs.BoolVar(&dryRun, "dry-run", false, "inspeciona plano completo, fingerprint e bloqueios sem inferência nem alterações")
	fs.BoolVar(&authorizeRealInference, "authorize-real-inference", false, "autorização explícita do proprietário para executar 1 tarefa real")
	fs.BoolVar(&confirmNoPaidFallback, "confirm-no-paid-fallback", false, "confirmação explícita de Google AI Pro com useG1Credits=false e zero fallback pago")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeContributeHelp(stdout)
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis contribute: %v\n", err)
		return ExitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "praxis contribute: argumentos inesperados: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}

	if strings.TrimSpace(projectID) == "" || strings.TrimSpace(repoDir) == "" || strings.TrimSpace(taskID) == "" || strings.TrimSpace(scopeCSV) == "" || strings.TrimSpace(promptFile) == "" {
		fmt.Fprintln(stderr, "praxis contribute: -project, -repo, -task-id, -scope e -prompt-file são obrigatórios.")
		return ExitUsage
	}

	profile, err := validator.NormalizeProfile(validator.ValidationProfile(profileName))
	if err != nil {
		fmt.Fprintf(stderr, "praxis contribute: %v\n", err)
		return ExitUsage
	}

	promptBytes, err := os.ReadFile(strings.TrimSpace(promptFile))
	if err != nil || strings.TrimSpace(string(promptBytes)) == "" {
		fmt.Fprintf(stderr, "praxis contribute: falha ao ler -prompt-file %q: %v\n", promptFile, err)
		return ExitUsage
	}
	pSum := sha256.Sum256(promptBytes)
	promptSHA := hex.EncodeToString(pSum[:])

	var allowedScope []string
	for _, part := range strings.Split(scopeCSV, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			allowedScope = append(allowedScope, p)
		}
	}

	if !dryRun && (!authorizeRealInference || !confirmNoPaidFallback) {
		fmt.Fprintln(stderr, "praxis contribute: bloqueado fail-closed.")
		fmt.Fprintln(stderr, "A execução real exige autorização financeira e vinculação ao execution_fingerprint:")
		fmt.Fprintln(stderr, "  -authorize-real-inference -confirm-no-paid-fallback -authorize-fingerprint <fp> -accept-contribution-risks <csv>")
		fmt.Fprintln(stderr, "Para inspecionar o plano completo sem inferência, utilize -dry-run.")
		return ExitUsage
	}

	ctx := context.Background()
	absRepo, _ := filepath.Abs(strings.TrimSpace(repoDir))
	absSup, _ := filepath.Abs(strings.TrimSpace(supervisorRoot))
	canonRepo := absRepo
	if realP, rErr := filepath.EvalSymlinks(absRepo); rErr == nil {
		canonRepo = filepath.Clean(realP)
	}
	canonSup := absSup
	if realP, rErr := filepath.EvalSymlinks(absSup); rErr == nil {
		canonSup = filepath.Clean(realP)
	}

	baseCommit := "unknown"
	if headOut, hErr := exec.CommandContext(ctx, "git", "-C", canonRepo, "rev-parse", "HEAD").Output(); hErr == nil {
		baseCommit = strings.TrimSpace(string(headOut))
	}

	backend := isolation.NewPodmanRootlessBackend(isolation.PodmanRootlessConfig{
		BinaryPath: podmanBinary,
	})
	caps, capErr := backend.Capabilities(ctx)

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

	effEffort, effEffortMode, effortErr := provider.ResolveModelEffort(strings.TrimSpace(model), strings.TrimSpace(effort))

	// Protege tanto o repositório alvo (caminho informado e canônico) quanto o supervisor Praxis contra mounts no container.
	forbidden := []string{absRepo, canonRepo, absSup, canonSup}
	limits := isolation.ResourceLimits{MemoryMB: memoryMB, PIDsMax: pidsMax, CPUs: cpus}
	implTelemetry := &selfcycle.ImplementerTelemetry{}
	implCfg := selfcycle.ProviderImplementerConfig{
		Backend:          backend,
		ProviderID:       "antigravity-cli",
		ProviderVersion:  agyVersion,
		TaskID:           strings.TrimSpace(taskID),
		Model:            strings.TrimSpace(model),
		Effort:           effEffort,
		Timeout:          timeout,
		Prompt:           string(promptBytes),
		Image:            strings.TrimSpace(image),
		ImageDigest:      strings.TrimSpace(imageDigest),
		BinarySHA256:     agySHA,
		ExecutionMode:    selfContributeDefaultExecMode,
		DedicatedHomeDir: strings.TrimSpace(dedicatedHomeDir),
		ExtraMounts:      extraMounts,
		ForbiddenPaths:   forbidden,
		Network:          isolation.NetworkIsolatedPasta,
		Limits:           limits,
		TelemetryOut:     implTelemetry,
	}
	spec := selfcycle.BuildAgentExecutionSpec(implCfg, "<disposable-exported-workspace-without-.git>")
	confCheck := selfcycle.EvaluateAgentConfinement(backend, caps, spec, nil)

	// Verificações específicas do perfil Python (quando profile == python).
	var pyFW validator.PythonTestFramework
	var pyInterp string
	var venvInfo *validator.PythonVenvInfo
	var blocking []string
	if profile == validator.ProfilePython {
		pyFW = validator.PythonTestFramework(strings.TrimSpace(pythonFramework))
		if pyFW == validator.PythonFrameworkAuto {
			pyFW = validator.DetectPythonFramework(absRepo)
		}
		pyInterp = "python3"
		if strings.TrimSpace(pythonVenvDir) != "" {
			hostHome, _ := os.UserHomeDir()
			vi, vErr := validator.VerifyPythonVenv(strings.TrimSpace(pythonVenvDir), hostHome)
			if vErr != nil {
				blocking = append(blocking, fmt.Sprintf("virtualenv Python incompatível: %v", vErr))
			} else {
				venvInfo = &vi
				pyInterp = vi.InterpreterPath
			}
		}
	}

	var docPolicy *validator.DocValidationPolicy
	if profile == validator.ProfileDocumentation {
		dp := validator.DefaultDocValidationPolicy()
		if docMaxBytes > 0 {
			dp.MaxFileBytes = docMaxBytes
		}
		if strings.TrimSpace(requiredSectionsCSV) != "" {
			for _, sec := range strings.Split(requiredSectionsCSV, ",") {
				if s := strings.TrimSpace(sec); s != "" {
					dp.RequiredSections = append(dp.RequiredSections, s)
				}
			}
		}
		dp = validator.NormalizeDocValidationPolicy(dp)
		docPolicy = &dp
	}

	execFP := ComputeExternalExecutionFingerprintWithDocPolicy(
		strings.TrimSpace(projectID), canonRepo, baseCommit, strings.TrimSpace(taskID),
		allowedScope, promptSHA, profile, strings.TrimSpace(pythonVenvDir), string(pyFW), docPolicy,
		strings.TrimSpace(model), effEffort, "N2", timeout.String(), selfContributeDefaultExecMode, confCheck.ConfigFingerprint,
	)
	contribAuth := EvaluateContributionAuthorization(
		strings.TrimSpace(taskID), allowedScope, execFP, authorizeFingerprint, acceptContributionRisks,
	)

	if effortErr != nil {
		blocking = append(blocking, fmt.Sprintf("seleção de modelo/esforço inválida: %v", effortErr))
	}
	if baseCommit == "unknown" {
		blocking = append(blocking, fmt.Sprintf("repositório alvo %q não é um repositório Git acessível", absRepo))
	}
	if capErr != nil {
		blocking = append(blocking, fmt.Sprintf("PodmanRootlessBackend indisponível: %v", capErr))
	}
	if agyErr != nil {
		blocking = append(blocking, fmt.Sprintf("executável oficial agy não encontrado: %v", agyErr))
	}
	blocking = append(blocking, confCheck.BlockingReasons...)
	if !contribAuth.FingerprintMatched {
		blocking = append(blocking, fmt.Sprintf("autorização não vinculada ao execution_fingerprint atual (%s)", execFP))
	}
	if !contribAuth.AllRisksAccepted {
		blocking = append(blocking, fmt.Sprintf("riscos residuais específicos da contribuição não aceitos: %s", strings.Join(contribAuth.MissingRisks, ", ")))
	}

	rep := ExternalContributionReport{
		Mode:                     "real_supervised",
		ProjectID:                strings.TrimSpace(projectID),
		TargetRepo:               absRepo,
		TargetRepoCanonical:      canonRepo,
		SupervisorRoot:           canonSup,
		BaseCommit:               baseCommit,
		TaskID:                   strings.TrimSpace(taskID),
		Objective:                strings.TrimSpace(objective),
		AuthLevel:                "N2",
		AllowedScope:             allowedScope,
		ValidatorProfile:         profile,
		DocPolicy:                docPolicy,
		PythonInterpreter:        pyInterp,
		PythonFramework:          pyFW,
		PythonVenvDir:            strings.TrimSpace(pythonVenvDir),
		PythonVenvInfo:           venvInfo,
		Backend:                  backend.Kind(),
		BackendRuntimeVersion:    caps.RuntimeVersion,
		Image:                    strings.TrimSpace(image),
		ImageDigest:              strings.TrimSpace(imageDigest),
		BinarySHA256:             agySHA,
		SpecFingerprint:          confCheck.ConfigFingerprint,
		ExecutionFingerprint:     execFP,
		PromptSHA256:             promptSHA,
		Mounts:                   spec.EffectiveMounts(),
		XDGEnv:                   isolation.DedicatedHomeEnv(),
		NetworkPolicy:            spec.Network,
		ResourceLimits:           limits,
		ExecutionMode:            selfContributeDefaultExecMode,
		InternalSandboxRequested: true,
		ProviderID:               implCfg.ProviderID,
		ProviderVersion:          agyVersion,
		RequestedModel:           implCfg.Model,
		RequestedEffort:          strings.TrimSpace(effort),
		EffectiveEffortMode:      effEffortMode,
		PreparedSanitizedArgs:    provider.SanitizeCommandArgsForReport(spec.Command, promptSHA),
		Timeout:                  timeout.String(),
		Settings: provider.SettingsEnforcementStatus{
			Requested:           `{"useG1Credits":false}`,
			PreparedLocally:     true,
			AppliedLocally:      false,
			ConfirmedExternally: "unknown",
		},
		ConfinementCheck: confCheck,
		ContributionAuth: &contribAuth,
		BlockingReasons:  blocking,
		ResidualRisksRequiringHumanDecision: []string{
			"dedicated_profile_tool_access: acesso potencial das ferramentas do agente ao perfil OAuth dedicado montado em /agent-home (Arquitetura A)",
			"no_egress_filtering: conectividade externa via pasta sem filtragem integral de egress",
			"lan_access_possible: possível acesso de rede a serviços expostos na LAN/gateway",
			"shared_kernel_rootless: limitações inerentes a containers rootless (kernel compartilhado)",
			"internal_sandbox_unverified_for_edits: --sandbox interno do agy em tarefas de edição não validado como garantia isolada",
			"edit_mode_unverified_non_interactive: comportamento de --mode accept-edits em projetos externos",
			"no_external_billing_confirmation: confirmação financeira externa permanece unknown",
		},
		HumanApproval: "not_issued",
		ExecutedAt:    time.Now().UTC(),
	}

	if dryRun {
		rep.Mode = "dry_run"
		if len(rep.BlockingReasons) == 0 {
			rep.OperationalOutcome = "dry_run_ready"
		} else {
			rep.OperationalOutcome = "dry_run_blocked"
		}
		if err := encodeJSONIndented(stdout, rep); err != nil {
			fmt.Fprintf(stderr, "praxis contribute: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	if effortErr != nil || capErr != nil || agyErr != nil || !contribAuth.AllAuthorized || strings.TrimSpace(dedicatedHomeDir) == "" || baseCommit == "unknown" || (profile == validator.ProfilePython && strings.TrimSpace(pythonVenvDir) != "" && venvInfo == nil) {
		if !contribAuth.AllAuthorized {
			rep.FailureClass = selfcycle.FailureAuthorization
			rep.OperationalOutcome = "authorization_failure"
		} else {
			rep.FailureClass = selfcycle.FailureInfrastructure
			rep.OperationalOutcome = "infrastructure_failure"
		}
		rep.Error = fmt.Sprintf("%v: %s", selfcycle.ErrAgentConfinementBlocked, strings.Join(blocking, "; "))
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	totalStart := time.Now()
	prepStart := time.Now()
	ev, verifyErr := verifyAndIssueContributionConfinement(ctx, backend, caps, spec, agyVersion)
	prepDur := time.Since(prepStart)
	if verifyErr != nil {
		rep.FailureClass = selfcycle.FailureInfrastructure
		rep.StageTimings = &selfcycle.StageTimings{Preparation: prepDur.String(), Total: time.Since(totalStart).String()}
		rep.Error = fmt.Sprintf("%v: %v", selfcycle.ErrAgentConfinementBlocked, verifyErr)
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	implCfg.ConfinementEvidence = ev
	confCheck = selfcycle.EvaluateAgentConfinement(backend, caps, spec, ev)
	rep.ConfinementCheck = confCheck
	rep.BlockingReasons = append([]string(nil), confCheck.BlockingReasons...)
	if !confCheck.ExternalConfinementGuaranteed {
		rep.FailureClass = selfcycle.FailureInfrastructure
		rep.Error = fmt.Sprintf("%v: %s", selfcycle.ErrAgentConfinementBlocked, strings.Join(confCheck.BlockingReasons, "; "))
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	auth, err := provider.NewFinancialAuthority()
	if err != nil {
		rep.FailureClass = selfcycle.FailureSupervisor
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	tmpRoot, err := os.MkdirTemp("", "praxis-ext-contrib-*")
	if err != nil {
		rep.FailureClass = selfcycle.FailureSupervisor
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	finStatus, err := auth.Issue(
		provider.EvidenceSourceHostPolicy,
		fmt.Sprintf("external-contribution:%s:%s", rep.ProjectID, rep.TaskID),
		"owner explicitly authorized single supervised N2 contribution bound to execution_fingerprint "+execFP,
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
	implCfg.EvidenceDir = filepath.Join(tmpRoot, "evidence")

	var docPolVal validator.DocValidationPolicy
	if docPolicy != nil {
		docPolVal = *docPolicy
	}
	isoProbe := isolation.Probe(ctx)
	var capturedMeta *provider.CLIExecutionMetadata
	cycleRes, cycleErr := selfcycle.RunCycle(ctx, selfcycle.CycleRequest{
		SupervisorRoot:     canonSup,
		TargetRepoDir:      canonRepo,
		ProjectID:          rep.ProjectID,
		WorktreeBaseDir:    filepath.Join(tmpRoot, "worktrees"),
		EvidenceDir:        filepath.Join(tmpRoot, "evidence"),
		DBPath:             filepath.Join(tmpRoot, "praxis.db"),
		TaskID:             rep.TaskID,
		TaskTitle:          fmt.Sprintf("%s: %s", rep.ProjectID, rep.TaskID),
		TaskObjective:      rep.Objective,
		AllowedScope:       allowedScope,
		Timeout:            timeout,
		ValidatorProfile:   profile,
		PythonVenvDir:      strings.TrimSpace(pythonVenvDir),
		PythonFramework:    pyFW,
		DocPolicy:          docPolVal,
		ProviderID:         implCfg.ProviderID,
		Implementer:        selfcycle.NewProviderImplementer(implCfg, &capturedMeta),
		ProviderMetaRef:    &capturedMeta,
		RequiredIsolation:  isolation.LevelSandbox,
		IsolationProbe:     &isoProbe,
		RunRace:            profile == validator.ProfileGo,
		AllowSimulatedRun:  false,
		CleanupWorktreeEnd: false,
	})
	rep.ProviderMeta = capturedMeta
	if capturedMeta != nil {
		rep.Settings = capturedMeta.Settings
	}
	rep.ContainerMetrics = implTelemetry.ContainerMetrics
	rep.ContainerCleanedUp = implTelemetry.ContainerCleanedUp
	timings := &selfcycle.StageTimings{Preparation: prepDur.String(), Total: time.Since(totalStart).String()}
	if implTelemetry.ImplementationDur > 0 {
		timings.Implementation = implTelemetry.ImplementationDur.String()
	}
	if implTelemetry.SyncDur > 0 {
		timings.Sync = implTelemetry.SyncDur.String()
	}
	if cycleErr != nil {
		rep.StageTimings = timings
		rep.FailureClass = selfcycle.ClassifyCycleFailure(cycleErr, nil, capturedMeta)
		rep.OperationalOutcome = deriveOperationalOutcome("", rep.FailureClass)
		rep.Error = cycleErr.Error()
		if capturedMeta != nil && capturedMeta.DiagnosticEvidencePath != "" {
			rep.EvidenceDir = filepath.Dir(capturedMeta.DiagnosticEvidencePath)
		}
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
	rep.OperationalOutcome = deriveOperationalOutcome(cycleRes.Report.Comparison.Verdict, cycleRes.FailureClass)
	rep.FindingsCount = len(cycleRes.Report.Audit.Findings)
	rep.EvidenceDir = cycleRes.Bundle.RunDir
	rep.ManifestHash = cycleRes.Bundle.Manifest.ManifestHash

	raw, _ := json.MarshalIndent(rep, "", "  ")
	_, _ = stdout.Write(append(raw, '\n'))
	return ExitOK
}

// deriveOperationalOutcome classifica deterministicamente o desfecho operacional para o
// agendador futuro, distinguindo execução concluída com aprovação técnica, rejeição de
// candidato, revisão humana, falha de provedor, falha de infraestrutura e falha de autorização.
func deriveOperationalOutcome(verdict validator.Verdict, failureClass selfcycle.FailureClass) string {
	switch verdict {
	case validator.VerdictApprovedTechnical:
		return "contribution_approved_technical"
	case validator.VerdictNeedsHumanReview:
		return "contribution_needs_human_review"
	case validator.VerdictRejected:
		return "contribution_rejected"
	case validator.VerdictBlocked:
		return "infrastructure_failure"
	}
	switch failureClass {
	case selfcycle.FailureProvider:
		return "provider_failure"
	case selfcycle.FailureAuthorization:
		return "authorization_failure"
	case selfcycle.FailureInfrastructure, selfcycle.FailureSupervisor:
		return "infrastructure_failure"
	default:
		return "contribution_rejected"
	}
}

func writeContributeHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis contribute [opções]

Prepara ou executa uma contribuição supervisionada (N2) em um projeto Git externo
autorizado (Go, Python ou documentação) via PodmanRootlessBackend, com validação
independente, proteção do supervisor Praxis e aprovação humana obrigatória.

Opções obrigatórias:
  -project <id>                     Identificador do projeto alvo (ex.: inaomi, lectoria)
  -repo <dir>                       Caminho do repositório Git alvo
  -task-id <id>                     Identificador único da tarefa
  -scope <csv>                      Arquivos/prefixos autorizados
  -prompt-file <path>               Arquivo contendo o prompt autorizado

Opções principais:
  -supervisor-root <dir>            Repositório supervisor Praxis protegido pelo SelfGuard (padrão: .)
  -objective <texto>                Objetivo curto da tarefa
  -profile <go|python|documentation> Perfil de validação independente (padrão: go)
  -required-sections <csv>          Seções Markdown obrigatórias (perfil documentation)
  -doc-max-bytes <int>              Limite máximo por arquivo Markdown em bytes (perfil documentation)
  -python-venv <dir>                Virtualenv Python somente leitura (perfil python)
  -python-framework <unittest|pytest> Framework de testes Python explícito
  -model <id>                       Modelo selecionado (padrão: gemini-4-hydrogen-low)
  -effort <nivel>                   Esforço opcional (low|medium|high|xhigh|max; omitido por padrão)
  -timeout <dur>                    Timeout explícito (padrão: 120s)
  -dedicated-home <dir>             HOME dedicado do perfil de autenticação
  -authorize-fingerprint <sha256>   execution_fingerprint exato do dry-run
  -accept-contribution-risks <csv>  Aceitação de uso único dos 7 riscos residuais
  -dry-run                          Exibe plano completo, fingerprint e bloqueios sem inferência
  -authorize-real-inference         Autorização explícita para 1 execução real
  -confirm-no-paid-fallback         Confirmação de Google AI Pro sem fallback pago
`)
}
