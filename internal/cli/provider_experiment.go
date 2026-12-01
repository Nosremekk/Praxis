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

	"praxis/internal/provider"
)

const (
	experimentDefaultModel   = "gemini-4-hydrogen-low"
	experimentFixedPrompt    = "Responda exatamente com: PRAXIS_OK"
	experimentExpectedOutput = "PRAXIS_OK"
	experimentDefaultTimeout = 30 * time.Second
)

// ProviderExperimentCriteria consolida os 8 critérios objetivos de sucesso da primeira inferência real.
// Nenhum critério é enfraquecido para obter artificialmente all_criteria_met=true:
//   - ModelIdentified exige evidência explícita de modelo retornada pelo fornecedor (não o modelo solicitado).
//   - NoEditToolsExecuted exige evidência explícita de zero ferramentas executadas além de workspace intacto.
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
	Simulated                bool                               `json:"simulated"`
	ProviderID               string                             `json:"provider_id"`
	ProviderVersion          string                             `json:"provider_version"`
	Transport                provider.TransportKind             `json:"transport"`
	RequestedModel           string                             `json:"requested_model"`
	ObservedModel            string                             `json:"observed_model"`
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
	Error                    string                             `json:"error,omitempty"`
	ExecutedAt               time.Time                          `json:"executed_at"`
	CommandPreview           []string                           `json:"command_preview,omitempty"`
	FinancialNotice          string                             `json:"financial_notice"`
}

func runProviderExperiment(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis provider-experiment", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		model                  string
		timeout                time.Duration
		evidenceDir            string
		binaryPath             string
		dryRun                 bool
		authorizeRealInference bool
		confirmNoPaidFallback  bool
	)

	fs.StringVar(&model, "model", experimentDefaultModel, "modelo explicitamente selecionado (sem substituição automática)")
	fs.DurationVar(&timeout, "timeout", experimentDefaultTimeout, "timeout explícito da solicitação única (ex.: 30s)")
	fs.StringVar(&evidenceDir, "evidence-dir", "", "diretório para preservar o relatório sanitizado (padrão: /tmp/praxis-real-exp-*)")
	fs.StringVar(&binaryPath, "binary", "", "caminho opcional para o executável oficial agy (padrão: descoberta via PATH)")
	fs.BoolVar(&dryRun, "dry-run", false, "executa apenas Probe determinístico e exibe o plano sem realizar inferência")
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

	auth, err := provider.NewFinancialAuthority()
	if err != nil {
		fmt.Fprintf(stderr, "praxis provider-experiment: falha ao inicializar autoridade financeira: %v\n", err)
		return ExitError
	}

	cfg := provider.DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = binaryPath
	cliProv := provider.NewAntigravityCLIProvider(cfg)

	// Executa estritamente através da interface agnóstica provider.Provider.
	var prov provider.Provider = cliProv

	ctx := context.Background()
	probeRes, probeErr := prov.Probe(ctx)
	info := prov.Info()

	report := ProviderExperimentReport{
		Mode:                     "real_supervised",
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
		previewArgs := cliProv.BuildArgs(strings.TrimSpace(model), timeout, `{"useG1Credits":false}`, nil, experimentFixedPrompt)
		report.SanitizedArgs = provider.SanitizeArgsForReport(previewArgs)
		report.CommandPreview = append([]string{provider.DefaultAntigravityCLIBinary}, previewArgs...)
		if err := encodeJSONIndented(stdout, report); err != nil {
			fmt.Fprintf(stderr, "praxis provider-experiment: %v\n", err)
			return ExitError
		}
		return ExitOK
	}

	// Diretório temporário descartável completamente isolado de projetos reais.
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

	// Preserva evidências sanitizadas em diretório dedicado (inclusive em caso de falha).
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

func encodeJSONIndented(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func writeProviderExperimentHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis provider-experiment [opções]

Executa o experimento mínimo supervisionado da primeira inferência real através
da interface provider.Provider usando o transporte CLI (agy --print=<prompt>).

Opções:
  -model <id>                 Modelo explicitamente selecionado (padrão: gemini-4-hydrogen-low)
  -timeout <dur>              Timeout explícito da solicitação única (padrão: 30s)
  -evidence-dir <dir>         Diretório para preservar o relatório sanitizado
  -dry-run                    Executa apenas Probe e exibe o plano sem inferência
  -authorize-real-inference   Autorização explícita para executar 1 inferência real
  -confirm-no-paid-fallback   Confirmação de Google AI Pro sem AI Credits / sem fallback pago
`)
}
