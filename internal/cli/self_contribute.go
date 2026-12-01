package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
	"praxis/internal/selfcycle"
)

const (
	selfContributeDefaultModel       = "gemini-4-hydrogen-low"
	selfContributeDefaultTimeout     = 60 * time.Second
	selfContributeDefaultMemoryMB    = 1536
	selfContributeDefaultPIDsMax     = 256
	selfContributeDefaultCPUs        = 1.5
	selfContributeDefaultImage       = "localhost/praxis-antigravity-agent:bookworm-slim"
	selfContributeDefaultImageDigest = "sha256:31d245c206114c2e3a12b6f7e1987194b5049204f28df57a2257fd5d68bad76e"
)

// SelfContributeReport consolida o plano completo (dry-run, sem segredos) ou o
// resultado supervisionado da primeira tarefa real N2 no Project Self.
type SelfContributeReport struct {
	Mode                                string                          `json:"mode"` // "dry_run" ou "real_supervised"
	TaskID                              string                          `json:"task_id"`
	AuthLevel                           string                          `json:"auth_level"`
	Backend                             isolation.BackendKind           `json:"backend"`
	Image                               string                          `json:"image"`
	ImageDigest                         string                          `json:"image_digest"`
	WorkspaceStrategy                   string                          `json:"workspace_strategy"`
	Mounts                              []isolation.MountSpec           `json:"mounts"`
	NetworkPolicy                       isolation.NetworkPolicy         `json:"network_policy"`
	ResourceLimits                      isolation.ResourceLimits        `json:"resource_limits"`
	AuthState                           string                          `json:"auth_state"`
	ProviderID                          string                          `json:"provider_id"`
	RequestedModel                      string                          `json:"requested_model"`
	Timeout                             string                          `json:"timeout"`
	AllowedScope                        []string                        `json:"allowed_scope"`
	SettingsRequested                   string                          `json:"settings_requested"`
	ConfinementCheck                    selfcycle.AgentConfinementCheck `json:"confinement_check"`
	BlockingReasons                     []string                        `json:"blocking_reasons,omitempty"`
	ResidualRisksRequiringHumanDecision []string                        `json:"residual_risks_requiring_human_decision,omitempty"`
	PromptPreview                       string                          `json:"prompt_preview,omitempty"`
	CandidateStatus                     string                          `json:"candidate_status,omitempty"`
	Verdict                             string                          `json:"verdict,omitempty"`
	FindingsCount                       int                             `json:"findings_count,omitempty"`
	EvidenceDir                         string                          `json:"evidence_dir,omitempty"`
	ManifestHash                        string                          `json:"manifest_hash,omitempty"`
	HumanApproval                       string                          `json:"human_approval"`
	ProviderMeta                        *provider.CLIExecutionMetadata  `json:"provider_meta,omitempty"`
	Error                               string                          `json:"error,omitempty"`
	ExecutedAt                          time.Time                       `json:"executed_at"`
}

func runSelfContribute(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis self-contribute", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		model                  string
		timeout                time.Duration
		repoDir                string
		podmanBinary           string
		image                  string
		imageDigest            string
		dedicatedHomeDir       string
		memoryMB               int
		pidsMax                int
		cpus                   float64
		dryRun                 bool
		authorizeRealInference bool
		confirmNoPaidFallback  bool
	)

	fs.StringVar(&model, "model", selfContributeDefaultModel, "modelo explicitamente selecionado (sem substituição automática)")
	fs.DurationVar(&timeout, "timeout", selfContributeDefaultTimeout, "timeout explícito da execução única (ex.: 60s)")
	fs.StringVar(&repoDir, "repo", ".", "caminho do repositório Praxis alvo (nunca modifica a branch principal)")
	fs.StringVar(&podmanBinary, "podman-binary", isolation.DefaultPodmanBinary, "caminho opcional para o executável podman")
	fs.StringVar(&image, "image", selfContributeDefaultImage, "imagem OCI local autorizada para o agente (sem download implícito)")
	fs.StringVar(&imageDigest, "image-digest", selfContributeDefaultImageDigest, "digest verificável da imagem OCI")
	fs.StringVar(&dedicatedHomeDir, "dedicated-home", "", "diretório HOME dedicado do perfil de autenticação (nunca o $HOME pessoal)")
	fs.IntVar(&memoryMB, "memory-mb", selfContributeDefaultMemoryMB, "limite de memória do container em MiB (configurável por tarefa)")
	fs.IntVar(&pidsMax, "pids-max", selfContributeDefaultPIDsMax, "limite de processos do container")
	fs.Float64Var(&cpus, "cpus", selfContributeDefaultCPUs, "limite de CPU do container")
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
		fmt.Fprintln(stderr, "  -authorize-real-inference -confirm-no-paid-fallback")
		fmt.Fprintln(stderr, "Para inspecionar plano e confinamento sem inferência, utilize -dry-run.")
		return ExitUsage
	}

	ctx := context.Background()
	backend := isolation.NewPodmanRootlessBackend(isolation.PodmanRootlessConfig{
		BinaryPath: podmanBinary,
	})
	caps, _ := backend.Capabilities(ctx)

	absRepo, _ := filepath.Abs(repoDir)
	limits := isolation.ResourceLimits{
		MemoryMB: memoryMB,
		PIDsMax:  pidsMax,
		CPUs:     cpus,
	}
	implCfg := selfcycle.ProviderImplementerConfig{
		Backend:          backend,
		ProviderID:       "antigravity-cli",
		TaskID:           "self-task-real-001",
		Model:            strings.TrimSpace(model),
		Timeout:          timeout,
		Image:            strings.TrimSpace(image),
		ImageDigest:      strings.TrimSpace(imageDigest),
		DedicatedHomeDir: strings.TrimSpace(dedicatedHomeDir),
		ForbiddenPaths:   []string{absRepo},
		Network:          isolation.NetworkIsolatedPasta,
		Limits:           limits,
	}
	spec := selfcycle.BuildAgentExecutionSpec(implCfg, "<disposable-exported-workspace-without-.git>")
	confCheck := selfcycle.EvaluateAgentConfinement(backend, caps, spec, nil)

	plannedMounts := []isolation.MountSpec{
		{Source: "<disposable-exported-workspace-without-.git>", Target: isolation.DefaultContainerWorkDir, ReadOnly: false},
	}
	authState := "unconfigured_manual_dedicated_profile_required"
	if strings.TrimSpace(dedicatedHomeDir) != "" {
		plannedMounts = append(plannedMounts, isolation.MountSpec{
			Source:   strings.TrimSpace(dedicatedHomeDir),
			Target:   isolation.DefaultContainerHomeDir,
			ReadOnly: false,
		})
		authState = "dedicated_profile_path_configured_unverified"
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
		Mode:              "real_supervised",
		TaskID:            implCfg.TaskID,
		AuthLevel:         "N2",
		Backend:           backend.Kind(),
		Image:             imgLabel,
		ImageDigest:       digestLabel,
		WorkspaceStrategy: "controlled_export_without_git_metadata",
		Mounts:            plannedMounts,
		NetworkPolicy:     spec.Network,
		ResourceLimits:    limits,
		AuthState:         authState,
		ProviderID:        implCfg.ProviderID,
		RequestedModel:    implCfg.Model,
		Timeout:           timeout.String(),
		AllowedScope:      append([]string(nil), selfcycle.FirstRealContributionAllowedScope...),
		SettingsRequested: `{"useG1Credits":false}`,
		ConfinementCheck:  confCheck,
		BlockingReasons:   append([]string(nil), confCheck.BlockingReasons...),
		ResidualRisksRequiringHumanDecision: []string{
			"acesso potencial das ferramentas do agente ao perfil OAuth dedicado montado em /agent-home (Arquitetura A)",
			"conectividade externa via pasta sem filtragem integral de egress por allowlist de destinos",
			"possível acesso de rede a outros serviços expostos na LAN/gateway",
			"limitações inerentes ao isolamento de containers rootless (kernel Linux compartilhado)",
			"compatibilidade integral do --sandbox interno do agy 1.5.21 dentro do container ainda não comprovada em inferência real",
			"ausência de confirmação financeira externa pelo servidor do fornecedor (confirmed_externally=unknown)",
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

	// Gate de confinamento fail-closed (permanece bloqueado enquanto houver requisitos não verificados).
	if !confCheck.ExternalConfinementGuaranteed {
		rep.Error = fmt.Sprintf("%v: %s", selfcycle.ErrAgentConfinementBlocked, strings.Join(confCheck.BlockingReasons, "; "))
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	// Caminho de execução real (alcançável somente quando todas as evidências de confinamento forem verificadas).
	auth, err := provider.NewFinancialAuthority()
	if err != nil {
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	tmpRoot, err := os.MkdirTemp("", "praxis-self-real-*")
	if err != nil {
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	finStatus, err := auth.Issue(
		provider.EvidenceSourceHostPolicy,
		"first-real-contribution:self-task-real-001",
		"owner explicitly authorized single supervised N2 contribution under Google AI Pro with useG1Credits=false",
		time.Now().UTC(),
		2*timeout,
	)
	if err != nil {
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
		AllowSimulatedRun:  false,
		CleanupWorktreeEnd: false,
	})
	rep.ProviderMeta = capturedMeta
	if cycleErr != nil {
		rep.Error = cycleErr.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	rep.CandidateStatus = string(cycleRes.Task.State)
	rep.Verdict = string(cycleRes.Report.Comparison.Verdict)
	rep.FindingsCount = len(cycleRes.Report.Audit.Findings)
	rep.EvidenceDir = cycleRes.Bundle.RunDir
	rep.ManifestHash = cycleRes.Bundle.Manifest.ManifestHash

	raw, _ := json.MarshalIndent(rep, "", "  ")
	_, _ = stdout.Write(append(raw, '\n'))
	return ExitOK
}

func writeSelfContributeHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis self-contribute [opções]

Prepara ou executa a primeira contribuição real supervisionada (N2) no Project Self
através do PodmanRootlessBackend (com exportação controlada sem .git) e validação
independente em Bubblewrap (sem promoção automática).

Opções:
  -model <id>                 Modelo explicitamente selecionado (padrão: gemini-4-hydrogen-low)
  -timeout <dur>              Timeout explícito da execução única (padrão: 60s)
  -repo <dir>                 Repositório Praxis alvo (padrão: .)
  -image <ref>                Imagem OCI local autorizada (download implícito desabilitado)
  -image-digest <sha256:...>  Digest verificável da imagem OCI
  -dedicated-home <dir>       Diretório HOME dedicado do perfil de autenticação
  -memory-mb <n>              Limite de memória em MiB (padrão: 1536)
  -pids-max <n>               Limite de PIDs (padrão: 256)
  -cpus <f>                   Limite de CPU (padrão: 1.5)
  -dry-run                    Exibe backend, imagem, mounts, rede, limites e bloqueios sem inferência
  -authorize-real-inference   Autorização explícita para executar 1 tarefa real
  -confirm-no-paid-fallback   Confirmação de Google AI Pro com useG1Credits=false e zero fallback pago
`)
}
