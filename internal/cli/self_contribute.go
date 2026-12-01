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
	selfContributeDefaultModel   = "gemini-4-hydrogen-low"
	selfContributeDefaultTimeout = 60 * time.Second
)

// SelfContributeReport consolida o plano (dry-run) ou o resultado supervisionado
// da primeira tarefa real N2 no Project Self.
type SelfContributeReport struct {
	Mode              string                          `json:"mode"` // "dry_run" ou "real_supervised"
	TaskID            string                          `json:"task_id"`
	AuthLevel         string                          `json:"auth_level"`
	ProviderID        string                          `json:"provider_id"`
	ProviderVersion   string                          `json:"provider_version"`
	RequestedModel    string                          `json:"requested_model"`
	Timeout           string                          `json:"timeout"`
	AllowedScope      []string                        `json:"allowed_scope"`
	SettingsRequested string                          `json:"settings_requested"`
	ConfinementCheck  selfcycle.AgentConfinementCheck `json:"confinement_check"`
	CommandPreview    []string                        `json:"command_preview,omitempty"`
	PromptPreview     string                          `json:"prompt_preview,omitempty"`
	CandidateStatus   string                          `json:"candidate_status,omitempty"`
	Verdict           string                          `json:"verdict,omitempty"`
	FindingsCount     int                             `json:"findings_count,omitempty"`
	EvidenceDir       string                          `json:"evidence_dir,omitempty"`
	ManifestHash      string                          `json:"manifest_hash,omitempty"`
	HumanApproval     string                          `json:"human_approval"`
	ProviderMeta      *provider.CLIExecutionMetadata  `json:"provider_meta,omitempty"`
	Error             string                          `json:"error,omitempty"`
	ExecutedAt        time.Time                       `json:"executed_at"`
}

func runSelfContribute(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis self-contribute", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		model                  string
		timeout                time.Duration
		repoDir                string
		binaryPath             string
		dryRun                 bool
		authorizeRealInference bool
		confirmNoPaidFallback  bool
	)

	fs.StringVar(&model, "model", selfContributeDefaultModel, "modelo explicitamente selecionado (sem substituição automática)")
	fs.DurationVar(&timeout, "timeout", selfContributeDefaultTimeout, "timeout explícito da execução única (ex.: 60s)")
	fs.StringVar(&repoDir, "repo", ".", "caminho do repositório Praxis alvo (nunca modifica a branch principal)")
	fs.StringVar(&binaryPath, "binary", "", "caminho opcional para o executável oficial agy (padrão: PATH)")
	fs.BoolVar(&dryRun, "dry-run", false, "inspeciona confinamento, probe e plano completo sem executar inferência")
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

	auth, err := provider.NewFinancialAuthority()
	if err != nil {
		fmt.Fprintf(stderr, "praxis self-contribute: inicializar autoridade financeira: %v\n", err)
		return ExitError
	}

	cfg := provider.DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = binaryPath
	cfg.Mode = "accept-edits"
	cfg.AllowWorkspaceEdits = true
	cliProv := provider.NewAntigravityCLIProvider(cfg)
	var prov provider.Provider = cliProv

	ctx := context.Background()
	probeRes, probeErr := prov.Probe(ctx)
	isoProbe := isolation.Probe(ctx)
	confCheck := selfcycle.CheckAgentConfinement(isoProbe, prov.Info().Transport)

	prompt := selfcycle.BuildFirstContributionPrompt()
	rep := SelfContributeReport{
		Mode:              "real_supervised",
		TaskID:            "self-task-real-001",
		AuthLevel:         "N2",
		ProviderID:        prov.Info().ID,
		ProviderVersion:   probeRes.Info.Version,
		RequestedModel:    strings.TrimSpace(model),
		Timeout:           timeout.String(),
		AllowedScope:      append([]string(nil), selfcycle.FirstRealContributionAllowedScope...),
		SettingsRequested: `{"useG1Credits":false}`,
		ConfinementCheck:  confCheck,
		HumanApproval:     "not_issued",
		ExecutedAt:        time.Now().UTC(),
	}

	if probeErr != nil {
		rep.Error = probeErr.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	if dryRun {
		rep.Mode = "dry_run"
		rep.PromptPreview = prompt
		previewArgs := cliProv.BuildArgs(strings.TrimSpace(model), timeout, `{"useG1Credits":false}`, nil, prompt)
		rep.CommandPreview = append([]string{provider.DefaultAntigravityCLIBinary}, previewArgs...)
		if err := encodeJSONIndented(stdout, rep); err != nil {
			fmt.Fprintf(stderr, "praxis self-contribute: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	// Gate de confinamento externo obrigatório (fail-closed) antes de criar worktree ou chamar fornecedor.
	if !confCheck.ExternalConfinementGuaranteed {
		rep.Error = fmt.Sprintf("%v: %s", selfcycle.ErrAgentConfinementBlocked, strings.Join(confCheck.BlockingReasons, "; "))
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		rep.Error = fmt.Sprintf("resolve repo path: %v", err)
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	tmpRoot, err := os.MkdirTemp("", "praxis-self-real-*")
	if err != nil {
		rep.Error = fmt.Sprintf("create temp dir: %v", err)
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	now := time.Now().UTC()
	ttl := 2 * timeout
	if ttl < 2*time.Minute {
		ttl = 2 * time.Minute
	}
	finStatus, err := auth.Issue(
		provider.EvidenceSourceHostPolicy,
		"first-real-contribution:self-task-real-001",
		"owner explicitly authorized single supervised N2 contribution under Google AI Pro with useG1Credits=false",
		now,
		ttl,
	)
	if err != nil {
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	var capturedMeta *provider.CLIExecutionMetadata
	impl := selfcycle.NewProviderImplementer(selfcycle.ProviderImplementerConfig{
		Provider:       prov,
		Authority:      auth,
		Financial:      finStatus,
		TaskID:         rep.TaskID,
		Model:          strings.TrimSpace(model),
		Timeout:        timeout,
		Prompt:         prompt,
		IsolationProbe: isoProbe,
	}, &capturedMeta)

	cycleRes, cycleErr := selfcycle.RunCycle(ctx, selfcycle.CycleRequest{
		SupervisorRoot:     absRepo,
		TargetRepoDir:      absRepo,
		WorktreeBaseDir:    filepath.Join(tmpRoot, "worktrees"),
		EvidenceDir:        filepath.Join(tmpRoot, "evidence"),
		DBPath:             filepath.Join(tmpRoot, "praxis.db"),
		TaskID:             rep.TaskID,
		TaskTitle:          "Adicionar Info.Short() e TestInfoShort em internal/version/",
		TaskObjective:      "Primeira contribuição real N2 supervisionada via AntigravityCLIProvider.",
		AllowedScope:       selfcycle.FirstRealContributionAllowedScope,
		ProviderID:         prov.Info().ID,
		Implementer:        impl,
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
	if cycleRes.ProviderMeta != nil {
		rep.ProviderMeta = cycleRes.ProviderMeta
	}

	raw, _ := json.MarshalIndent(rep, "", "  ")
	_, _ = stdout.Write(append(raw, '\n'))
	return ExitOK
}

func writeSelfContributeHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis self-contribute [opções]

Prepara ou executa a primeira contribuição real supervisionada (N2) no Project Self
utilizando AntigravityCLIProvider, worktree isolada, confinamento obrigatório e
validação independente (sem promoção automática).

Opções:
  -model <id>                 Modelo explicitamente selecionado (padrão: gemini-4-hydrogen-low)
  -timeout <dur>              Timeout explícito da execução única (padrão: 60s)
  -repo <dir>                 Repositório Praxis alvo (padrão: .)
  -dry-run                    Exibe plano, escopo e diagnóstico de confinamento sem inferência
  -authorize-real-inference   Autorização explícita para executar 1 tarefa real
  -confirm-no-paid-fallback   Confirmação de Google AI Pro com useG1Credits=false e zero fallback pago
`)
}
