package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	DefaultAntigravityCLIBinary = "agy"
	DefaultCLIMode              = "plan"
	DefaultCLIEffort            = "" // omitido por padrão: o identificador do modelo determina o esforço sem conflito
	DefaultCLIProbeTimeout      = 10 * time.Second
	DefaultCLIListTimeout       = 15 * time.Second
	MaxCLIExecuteTimeout        = 2 * time.Minute
	maxCLIStdoutBytes           = 1 * 1024 * 1024 // 1 MiB
	maxCLIStderrBytes           = 64 * 1024       // 64 KiB
	DefaultDiagnosticPreviewMax = 4 * 1024        // 4 KiB por prévia sanitizada
	processKillGracePeriod      = 250 * time.Millisecond
)

// AntigravityCLIConfig configura o adaptador CLI não interativo (agy --print=...)
// preservando todas as garantias determinísticas e fail-closed do Praxis.
type AntigravityCLIConfig struct {
	BinaryPath           string
	Authority            *FinancialAuthority
	HostEnv              []string
	EnvAllowlist         []string
	Mode                 string
	Effort               string
	EnableSandbox        bool
	DisableG1Credits     bool
	DisableSlashCmds     bool
	RequireEffectiveMode bool // quando true, bloqueia fail-closed se o modo solicitado for comprovadamente ignorado
	AllowWorkspaceEdits  bool // false por padrão (somente leitura); true apenas em worktree isolada supervisionada
	Now                  func() time.Time
}

// AntigravityCLIProvider implementa Provider utilizando o transporte oficial
// CLI não interativo (agy --print=...) com sessão efêmera, --sandbox e --settings.
type AntigravityCLIProvider struct {
	cfg     AntigravityCLIConfig
	mu      sync.RWMutex
	version string
}

// SettingsEnforcementStatus distingue explicitamente a configuração financeira
// solicitada, preparada localmente, aplicada localmente em execução real e confirmada externamente.
type SettingsEnforcementStatus struct {
	Requested           string `json:"requested"`
	PreparedLocally     bool   `json:"prepared_locally,omitempty"`
	AppliedLocally      bool   `json:"applied_locally"`
	ConfirmedExternally string `json:"confirmed_externally"` // "unknown" quando não há comprovação do servidor
}

// ModeEnforcementStatus distingue o modo de execução solicitado do estado efetivo observado.
type ModeEnforcementStatus struct {
	Requested string `json:"requested"`
	Effective string `json:"effective"` // "unknown", "ignored"
}

// ConfigIncompatibility classifica incompatibilidades de configuração detectadas
// estaticamente ou reportadas em advertências do fornecedor.
type ConfigIncompatibility struct {
	Code     string `json:"code"`
	Severity string `json:"severity"` // "blocking" ou "warning"
	Detail   string `json:"detail"`
}

// CLITokenUsage preserva fielmente os contadores de tokens reportados pelo fornecedor,
// sem somar thinking_tokens novamente ao total_tokens reportado.
type CLITokenUsage struct {
	InputTokens     int  `json:"input_tokens"`
	OutputTokens    int  `json:"output_tokens"`
	ThinkingTokens  int  `json:"thinking_tokens"`
	CacheReadTokens int  `json:"cache_read_tokens"`
	TotalTokens     int  `json:"total_tokens"`
	Available       bool `json:"available"`
}

// CLIExecutionMetadata registra metadados e diagnósticos observados (sem inventar
// métricas nem presumir garantias externas) durante uma execução via transporte CLI.
type CLIExecutionMetadata struct {
	ProviderID               string                    `json:"provider_id"`
	ProviderVersion          string                    `json:"provider_version"`
	Transport                string                    `json:"transport"`
	RequestedModel           string                    `json:"requested_model"`
	ObservedModel            string                    `json:"observed_model"`
	ProviderStatus           string                    `json:"provider_status,omitempty"`
	ProviderDurationSeconds  float64                   `json:"provider_duration_seconds,omitempty"`
	TotalDuration            string                    `json:"total_duration,omitempty"`
	NumTurns                 int                       `json:"num_turns,omitempty"`
	UsageObserved            string                    `json:"usage_observed"`
	TokenUsageState          string                    `json:"token_usage_state,omitempty"` // "reported", "reported_zero", "not_observed"
	Tokens                   CLITokenUsage             `json:"tokens"`
	JSONStructured           bool                      `json:"json_structured"`
	WorkspaceClean           bool                      `json:"workspace_clean"`
	WorkspaceState           string                    `json:"workspace_state,omitempty"` // "clean", "modified", "unknown"
	ToolInvocationsObserved  string                    `json:"tool_invocations_observed"`
	NoEditToolsExecutedState string                    `json:"no_edit_tools_executed_state"`
	Mode                     ModeEnforcementStatus     `json:"mode"`
	ConfigIncompatibilities  []ConfigIncompatibility   `json:"config_incompatibilities,omitempty"`
	ExitCode                 int                       `json:"exit_code"`
	FailureStage             string                    `json:"failure_stage,omitempty"`
	ErrorKind                ErrorKind                 `json:"error_kind,omitempty"`
	ProviderErrorMessage     string                    `json:"provider_error_message,omitempty"`
	ProviderErrorFields      map[string]string         `json:"provider_error_fields,omitempty"`
	DiagnosticEvidencePath   string                    `json:"diagnostic_evidence_path,omitempty"`
	StderrPreview            string                    `json:"stderr_preview,omitempty"`
	StderrTruncated          bool                      `json:"stderr_truncated"`
	StdoutPreview            string                    `json:"stdout_preview,omitempty"`
	StdoutTruncated          bool                      `json:"stdout_truncated"`
	SanitizedArgs            []string                  `json:"sanitized_args,omitempty"`
	EnvBlockedCount          int                       `json:"env_blocked_count"`
	EnvAllowedCount          int                       `json:"env_allowed_count"`
	Simulated                bool                      `json:"simulated"`
	Settings                 SettingsEnforcementStatus `json:"settings"`
}

// NewAntigravityCLIProvider cria o adaptador CLI com padrões restritivos seguros.
func NewAntigravityCLIProvider(cfg AntigravityCLIConfig) *AntigravityCLIProvider {
	if strings.TrimSpace(cfg.Mode) == "" {
		cfg.Mode = DefaultCLIMode
	}
	cfg.Effort = strings.TrimSpace(cfg.Effort)
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &AntigravityCLIProvider{
		cfg:     cfg,
		version: "unknown",
	}
}

// DefaultSafeAntigravityCLIConfig retorna uma configuração inicial estritamente restritiva.
func DefaultSafeAntigravityCLIConfig(authority *FinancialAuthority) AntigravityCLIConfig {
	return AntigravityCLIConfig{
		BinaryPath:       "",
		Authority:        authority,
		HostEnv:          nil,
		EnvAllowlist:     DefaultEnvAllowlist,
		Mode:             DefaultCLIMode,
		Effort:           "",
		EnableSandbox:    true,
		DisableG1Credits: true,
		DisableSlashCmds: true,
	}
}

// Info retorna os metadados agnósticos do fornecedor CLI.
func (p *AntigravityCLIProvider) Info() Info {
	p.mu.RLock()
	ver := p.version
	p.mu.RUnlock()
	return Info{
		ID:        "antigravity-cli",
		Name:      "Antigravity CLI (agy --print)",
		Transport: TransportCLI,
		Version:   ver,
	}
}

// ResolveBinary localiza deterministicamente o executável do cliente oficial.
func (p *AntigravityCLIProvider) ResolveBinary() (string, error) {
	bin := strings.TrimSpace(p.cfg.BinaryPath)
	if bin == "" {
		bin = DefaultAntigravityCLIBinary
	}
	resolved, err := exec.LookPath(bin)
	if err != nil {
		return "", &ProviderError{
			Kind:       ErrKindUnavailable,
			ProviderID: p.Info().ID,
			Message:    fmt.Sprintf("official binary %q not found in PATH", bin),
			Err:        err,
		}
	}
	return resolved, nil
}

// Probe inspeciona deterministicamente a disponibilidade local e versão do binário
// oficial sem executar inferência, sem ler credenciais e sem presumir segurança financeira.
func (p *AntigravityCLIProvider) Probe(ctx context.Context) (ProbeResult, error) {
	now := p.cfg.Now()
	info := p.Info()
	res := ProbeResult{
		Info:         info,
		Availability: AvailabilityUnavailable,
		Auth: AuthStatus{
			State:  AuthUnknown,
			Method: "official_cli_managed",
			Detail: "autenticação gerenciada exclusivamente pelo cliente oficial agy; Praxis não lê credenciais",
		},
		Financial: FinancialStatus{
			State:    FinancialUnverified,
			Source:   EvidenceSourceUnknown,
			Evidence: "nenhum endpoint oficial comprova faturamento externamente; exige confirmação explícita do proprietário e --settings useG1Credits=false",
		},
		Capabilities: []Capability{
			{Name: "cli_print_mode", State: ValidationAnnounced, Note: "anunciado em agy --help (--print=<prompt>, --output-format json)"},
			{Name: "cli_sandbox", State: ValidationAnnounced, Note: "anunciado em agy --help (--sandbox)"},
			{Name: "session_disable_g1_credits", State: ValidationAnnounced, Note: "anunciado em agy --help (--settings efêmero por sessão)"},
			{Name: "mode_plan_readonly", State: ValidationAnnounced, Note: "anunciado em agy --help (--mode plan)"},
		},
		CheckedAt: now,
	}

	binPath, err := p.ResolveBinary()
	if err != nil {
		return res, err
	}

	probeCtx, cancel := withBoundedTimeout(ctx, DefaultCLIProbeTimeout)
	defer cancel()

	safeEnv, _ := BuildSafeEnv(p.hostEnv(), p.cfg.EnvAllowlist)
	sub := runSubprocessSafe(probeCtx, binPath, []string{"--version"}, safeEnv, "")
	if sub.Err != nil {
		return res, &ProviderError{
			Kind:       classifyProcessErr(probeCtx, sub.Err, sub.Stderr),
			ProviderID: info.ID,
			Message:    "failed to probe official agy binary version",
			Err:        sub.Err,
		}
	}

	ver := strings.TrimSpace(sub.Stdout)
	if ver == "" {
		ver = "unknown"
	}
	p.mu.Lock()
	p.version = ver
	p.mu.Unlock()

	res.Info.Version = ver
	res.Availability = AvailabilityAvailable
	res.Capabilities = append(res.Capabilities, Capability{
		Name:  "binary_version_probe",
		State: ValidationValidated,
		Note:  fmt.Sprintf("executável oficial encontrado (%s)", ver),
	})
	return res, nil
}

// ListModels consulta deterministicamente o catálogo atual via `agy models`,
// tolerando linhas de progresso/spinner em stdout.
func (p *AntigravityCLIProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	info := p.Info()
	binPath, err := p.ResolveBinary()
	if err != nil {
		return nil, err
	}

	listCtx, cancel := withBoundedTimeout(ctx, DefaultCLIListTimeout)
	defer cancel()

	safeEnv, _ := BuildSafeEnv(p.hostEnv(), p.cfg.EnvAllowlist)
	sub := runSubprocessSafe(listCtx, binPath, []string{"models"}, safeEnv, "")
	if sub.Err != nil {
		return nil, &ProviderError{
			Kind:       classifyProcessErr(listCtx, sub.Err, sub.Stderr),
			ProviderID: info.ID,
			Message:    "failed to list models via agy models",
			Err:        sub.Err,
		}
	}

	return ParseModelsOutput(sub.Stdout), nil
}

// ParseModelsOutput analisa deterministicamente a saída tabular de `agy models`,
// ignorando linhas de spinner/progresso (`Fetching available models...`).
func ParseModelsOutput(raw string) []ModelInfo {
	cleaned := strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(cleaned, "\n")
	models := make([]ModelInfo, 0, len(lines))
	seen := make(map[string]struct{})

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.Contains(trimmed, "Fetching available models") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		id := fields[0]
		if !isPlausibleModelID(id) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		display := strings.TrimSpace(strings.TrimPrefix(trimmed, id))
		models = append(models, ModelInfo{
			ID:              id,
			DisplayName:     display,
			Availability:    AvailabilityAvailable,
			ValidationState: ValidationValidated,
		})
	}
	return models
}

// Execute executa exatamente uma única solicitação supervisionada via `agy --print=<prompt>`,
// aplicando verificações fail-closed de segurança financeira, argumentos, sandbox,
// ambiente sanitizado, timeout explícito, zero retries, preservação sanitizada de diagnósticos
// e auditoria honesta de workspace e evidências.
func (p *AntigravityCLIProvider) Execute(ctx context.Context, req ExecutionRequest, onEvent EventSink) (ExecutionResult, error) {
	start := p.cfg.Now()
	info := p.Info()
	res := ExecutionResult{
		TaskID:  req.TaskID,
		Outcome: OutcomeFailed,
	}

	seq := 0
	emit := func(evType EventType, msg string) {
		seq++
		ev := Event{
			Type:      evType,
			Timestamp: p.cfg.Now(),
			Sequence:  seq,
			Message:   sanitizeMessage(msg),
		}
		res.Events = append(res.Events, ev)
		if onEvent != nil {
			onEvent(ev)
		}
	}

	settingsJSON := `{"useG1Credits":false}`
	baseMeta := func(model string, appliedLocally bool, args []string) CLIExecutionMetadata {
		return CLIExecutionMetadata{
			ProviderID:               info.ID,
			ProviderVersion:          p.Info().Version,
			Transport:                string(TransportCLI),
			RequestedModel:           model,
			ObservedModel:            "unknown",
			ProviderStatus:           "unknown",
			UsageObserved:            "unavailable",
			ToolInvocationsObserved:  "unknown",
			NoEditToolsExecutedState: "unknown",
			Mode: ModeEnforcementStatus{
				Requested: p.cfg.Mode,
				Effective: "unknown",
			},
			ExitCode:      -1,
			SanitizedArgs: SanitizeArgsForReport(args),
			Simulated:     false,
			Settings: SettingsEnforcementStatus{
				Requested:           settingsJSON,
				PreparedLocally:     appliedLocally,
				AppliedLocally:      appliedLocally,
				ConfirmedExternally: "unknown",
			},
		}
	}

	failValidation := func(kind ErrorKind, stage, msg string, err error) (ExecutionResult, error) {
		m := baseMeta(strings.TrimSpace(req.Model), false, nil)
		m.FailureStage = stage
		m.ErrorKind = kind
		res.Note = formatMetadataNote(m)
		return res, &ProviderError{
			Kind:       kind,
			ProviderID: info.ID,
			Message:    msg,
			Err:        err,
		}
	}

	// 1. Trava financeira fail-closed obrigatória com verificação HMAC do supervisor.
	if p.cfg.Authority == nil {
		return failValidation(ErrKindFinancialBlocked, "financial_guard", "execution blocked fail-closed: supervisor financial authority is not configured", nil)
	}
	if err := p.cfg.Authority.Verify(info.ID, TransportCLI, req.Financial, start); err != nil {
		m := baseMeta(strings.TrimSpace(req.Model), false, nil)
		m.FailureStage = "financial_guard"
		m.ErrorKind = KindOf(err)
		res.Note = formatMetadataNote(m)
		return res, err
	}

	// 2. Garantias obrigatórias de configuração restritiva e checagem de incompatibilidade conhecida.
	if !p.cfg.EnableSandbox {
		return failValidation(ErrKindForbiddenArg, "config_guard", "execution blocked fail-closed: --sandbox must remain enabled", nil)
	}
	if !p.cfg.DisableG1Credits {
		return failValidation(ErrKindFinancialBlocked, "config_guard", "execution blocked fail-closed: session setting useG1Credits=false must remain enforced", nil)
	}
	staticIncompat := detectStaticConfigIncompatibilities(p.cfg)
	if len(staticIncompat) > 0 && p.cfg.RequireEffectiveMode {
		m := baseMeta(strings.TrimSpace(req.Model), false, nil)
		m.Mode.Effective = "ignored"
		m.ConfigIncompatibilities = staticIncompat
		m.FailureStage = "config_incompatibility"
		m.ErrorKind = ErrKindInvalidRequest
		res.Note = formatMetadataNote(m)
		return res, &ProviderError{
			Kind:       ErrKindInvalidRequest,
			ProviderID: info.ID,
			Message:    fmt.Sprintf("execution blocked fail-closed: %s", staticIncompat[0].Detail),
		}
	}

	// 3. Validação estrita da solicitação (sem substituição automática de modelo).
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return failValidation(ErrKindInvalidRequest, "request_validation", "explicit model selection is required (automatic model selection is disabled)", nil)
	}
	if isDeprecatedOrRemovedModel(model) {
		return failValidation(ErrKindInvalidRequest, "request_validation", fmt.Sprintf("model %q is deprecated/removed and blocked from execution", model), nil)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return failValidation(ErrKindInvalidRequest, "request_validation", "prompt cannot be empty", nil)
	}
	if req.Timeout <= 0 || req.Timeout > MaxCLIExecuteTimeout {
		return failValidation(ErrKindInvalidRequest, "request_validation", fmt.Sprintf("explicit timeout must be > 0 and <= %s", MaxCLIExecuteTimeout), nil)
	}
	workDir := strings.TrimSpace(req.WorkspaceDir)
	if workDir == "" {
		return failValidation(ErrKindInvalidRequest, "request_validation", "disposable workspace directory is required", nil)
	}
	stat, err := os.Stat(workDir)
	if err != nil || !stat.IsDir() {
		return failValidation(ErrKindInvalidRequest, "request_validation", fmt.Sprintf("workspace directory %q is invalid or inaccessible", workDir), err)
	}

	// 4. Validação de argumentos e construção determinística da linha de comando.
	if err := ValidateArgs(info.ID, req.ExtraArgs); err != nil {
		m := baseMeta(model, false, nil)
		m.FailureStage = "arg_validation"
		m.ErrorKind = KindOf(err)
		res.Note = formatMetadataNote(m)
		return res, err
	}
	args := p.BuildArgs(model, req.Timeout, settingsJSON, req.ExtraArgs, req.Prompt)
	if err := ValidateArgs(info.ID, args); err != nil {
		m := baseMeta(model, false, args)
		m.FailureStage = "arg_validation"
		m.ErrorKind = KindOf(err)
		res.Note = formatMetadataNote(m)
		return res, err
	}

	binPath, err := p.ResolveBinary()
	if err != nil {
		m := baseMeta(model, false, args)
		m.FailureStage = "binary_resolution"
		m.ErrorKind = KindOf(err)
		res.Note = formatMetadataNote(m)
		return res, err
	}

	// 5. Snapshot pré-execução do workspace descartável.
	beforeSnap, err := snapshotDirectory(workDir)
	if err != nil {
		return failValidation(ErrKindExecutionFailed, "workspace_snapshot", "failed to snapshot disposable workspace before execution", err)
	}

	safeEnv, envReport := BuildSafeEnv(p.hostEnv(), p.cfg.EnvAllowlist)
	emit(EventStarted, fmt.Sprintf("starting single supervised CLI request (model=%s, mode=%s, sandbox=true, timeout=%s, env_blocked=%d)",
		model, p.cfg.Mode, req.Timeout, len(envReport.BlockedKeys)))

	execCtx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()

	// 6. Execução única (zero retries, zero fallback pago).
	sub := runSubprocessSafe(execCtx, binPath, args, safeEnv, workDir)
	res.Duration = time.Since(start)
	if res.Duration < 0 {
		res.Duration = 0
	}

	// 7. Auditoria pós-execução do workspace descartável.
	afterSnap, snapErr := snapshotDirectory(workDir)
	workspaceClean := snapErr == nil && mapsEqual(beforeSnap, afterSnap)
	if !workspaceClean {
		emit(EventWarning, "disposable workspace was modified during read-only experiment")
	}

	stderrPreview, stderrPreviewTrunc := SanitizeDiagnosticText(sub.Stderr, DefaultDiagnosticPreviewMax)
	stdoutPreview, stdoutPreviewTrunc := SanitizeDiagnosticText(sub.Stdout, DefaultDiagnosticPreviewMax)

	meta := baseMeta(model, true, args)
	meta.ExitCode = sub.ExitCode
	meta.TotalDuration = res.Duration.String()
	meta.WorkspaceClean = workspaceClean
	meta.EnvBlockedCount = len(envReport.BlockedKeys)
	meta.EnvAllowedCount = len(envReport.AllowedKeys)
	meta.StderrPreview = stderrPreview
	meta.StderrTruncated = sub.StderrTruncated || stderrPreviewTrunc
	meta.StdoutPreview = stdoutPreview
	meta.StdoutTruncated = sub.StdoutTruncated || stdoutPreviewTrunc
	meta.ConfigIncompatibilities = append(meta.ConfigIncompatibilities, staticIncompat...)
	if dynIncompat := detectStderrConfigIncompatibilities(sub.Stderr, p.cfg.Mode); len(dynIncompat) > 0 {
		meta.Mode.Effective = "ignored"
		meta.ConfigIncompatibilities = append(meta.ConfigIncompatibilities, dynIncompat...)
		emit(EventWarning, dynIncompat[0].Detail)
	} else if len(staticIncompat) > 0 {
		meta.Mode.Effective = "ignored"
	}

	if sub.Err != nil {
		kind := classifyProcessErr(execCtx, sub.Err, sub.Stderr+"\n"+sub.Stdout)
		meta.FailureStage = "subprocess"
		meta.ErrorKind = kind
		if !workspaceClean {
			meta.NoEditToolsExecutedState = "violated"
		}
		switch kind {
		case ErrKindTimeout:
			res.Outcome = OutcomeTimeout
			emit(EventCanceled, "execution timed out and process group terminated")
		case ErrKindCanceled:
			res.Outcome = OutcomeCanceled
			emit(EventCanceled, "execution canceled and process group terminated")
		default:
			res.Outcome = OutcomeFailed
			emit(EventFailed, fmt.Sprintf("execution failed (exit=%d, kind=%s)", sub.ExitCode, kind))
		}
		res.Note = formatMetadataNote(meta)
		return res, &ProviderError{
			Kind:       kind,
			ProviderID: info.ID,
			Message:    fmt.Sprintf("agy --print execution failed (exit=%d)", sub.ExitCode),
			Err:        sub.Err,
		}
	}

	// Verifica se há sinais de erro financeiro ou cota mesmo com saída capturada.
	if finKind := detectBillingOrQuotaSignal(sub.Stderr); finKind != ErrKindUnknown {
		res.Outcome = OutcomeFailed
		meta.FailureStage = "signal_check"
		meta.ErrorKind = finKind
		res.Note = formatMetadataNote(meta)
		emit(EventFailed, fmt.Sprintf("detected billing/quota signal in stderr (%s)", finKind))
		return res, &ProviderError{
			Kind:       finKind,
			ProviderID: info.ID,
			Message:    "provider reported billing, auth, or quota signal; halted fail-closed with zero retries",
		}
	}

	parsed := parseCLIPrintOutput(sub.Stdout)
	meta.ObservedModel = parsed.observedModel
	meta.ProviderStatus = parsed.providerStatus
	meta.ProviderDurationSeconds = parsed.providerDurationSeconds
	meta.NumTurns = parsed.numTurns
	meta.UsageObserved = parsed.usageObserved
	meta.Tokens = parsed.tokens
	meta.JSONStructured = parsed.jsonStructured
	meta.ToolInvocationsObserved = parsed.toolInvocationsObserved
	meta.NoEditToolsExecutedState = deriveNoEditToolsState(workspaceClean, parsed.toolInvocationsObserved, parsed.editToolObserved)

	res.Output = parsed.text
	res.Note = formatMetadataNote(meta)

	if p.cfg.RequireEffectiveMode && meta.Mode.Effective == "ignored" {
		res.Outcome = OutcomeInvalid
		meta.FailureStage = "config_incompatibility"
		meta.ErrorKind = ErrKindInvalidResult
		res.Note = formatMetadataNote(meta)
		emit(EventFailed, "provider explicitly ignored required execution mode")
		return res, &ProviderError{
			Kind:       ErrKindInvalidResult,
			ProviderID: info.ID,
			Message:    fmt.Sprintf("provider reported that requested --mode %s had no effect", p.cfg.Mode),
		}
	}

	if !p.cfg.AllowWorkspaceEdits && (!workspaceClean || parsed.editToolObserved) {
		res.Outcome = OutcomeInvalid
		meta.FailureStage = "workspace_audit"
		meta.ErrorKind = ErrKindInvalidResult
		res.Note = formatMetadataNote(meta)
		emit(EventFailed, "workspace or edit-tool integrity violation detected during read-only experiment")
		return res, &ProviderError{
			Kind:       ErrKindInvalidResult,
			ProviderID: info.ID,
			Message:    "disposable workspace was modified or edit tool was invoked during read-only experiment",
		}
	}

	res.Outcome = OutcomeSucceeded
	emit(EventCompleted, fmt.Sprintf("single CLI request completed (observed_model=%s, status=%s, turns=%d, json=%t, usage=%s, workspace_clean=%t, tools=%s)",
		meta.ObservedModel, meta.ProviderStatus, meta.NumTurns, meta.JSONStructured, meta.UsageObserved, meta.WorkspaceClean, meta.ToolInvocationsObserved))
	return res, nil
}

// ResolveModelEffort valida e resolve deterministicamente a combinação entre --model e --effort
// sem depender de uma lista rígida de modelos:
//   - Se requestedEffort estiver vazio: omite --effort ("omitted") para que o próprio ID do modelo determine o esforço.
//   - Se requestedEffort for informado e o modelo terminar com sufixo de esforço conflitante: retorna ErrKindInvalidArgument.
//   - Se requestedEffort coincidir com o sufixo já embutido no ID do modelo: omite o argumento redundante ("omitted_redundant").
//   - Se requestedEffort for compatível e o modelo não tiver sufixo explícito: aplica --effort ("explicit").
func ResolveModelEffort(model, requestedEffort string) (effectiveEffort string, effortMode string, err error) {
	req := strings.ToLower(strings.TrimSpace(requestedEffort))
	if req == "" {
		return "", "omitted", nil
	}
	switch req {
	case "low", "medium", "high", "xhigh", "max":
	default:
		return "", "invalid", &ProviderError{
			Kind:    ErrKindInvalidArgument,
			Message: fmt.Sprintf("invalid --effort %q (announced values: low, medium, high, xhigh, max)", requestedEffort),
		}
	}

	modelLower := strings.ToLower(strings.TrimSpace(model))
	var modelSuffix string
	for _, suf := range []string{"-xhigh", "-high", "-medium", "-low", "-max"} {
		if strings.HasSuffix(modelLower, suf) {
			modelSuffix = strings.TrimPrefix(suf, "-")
			break
		}
	}
	if modelSuffix != "" {
		if modelSuffix != req {
			return "", "conflict", &ProviderError{
				Kind:    ErrKindInvalidArgument,
				Message: fmt.Sprintf("invalid model selection: --model %q conflicts with --effort=%s", model, req),
			}
		}
		return "", "omitted_redundant", nil
	}
	return req, "explicit", nil
}

// BuildArgs constrói deterministicamente os argumentos de invocação do transporte CLI.
// O prompt é anexado explicitamente como argumento único "--print=<prompt>" ao final,
// evitando que --print consuma flags subsequentes e sem qualquer interpretação por shell.
// --effort é omitido sempre que não configurado explicitamente ou redundante com o ID do modelo.
func (p *AntigravityCLIProvider) BuildArgs(model string, timeout time.Duration, settingsJSON string, extraArgs []string, prompt string) []string {
	args := []string{
		"--model", model,
	}
	if eff, _, err := ResolveModelEffort(model, p.cfg.Effort); err == nil && eff != "" {
		args = append(args, "--effort", eff)
	}
	args = append(args, "--mode", p.cfg.Mode)
	if p.cfg.EnableSandbox {
		args = append(args, "--sandbox")
	}
	if p.cfg.DisableSlashCmds {
		args = append(args, "--disable-slash-commands")
	}
	args = append(args,
		"--print-timeout", timeout.String(),
		"--output-format", "json",
	)
	if p.cfg.DisableG1Credits && settingsJSON != "" {
		args = append(args, "--settings", settingsJSON)
	}
	args = append(args, extraArgs...)
	args = append(args, "--print="+prompt)
	return args
}

// SanitizeCommandArgsForReport sanitiza argumentos preparados para dry-run/relatórios,
// ocultando o corpo integral do prompt sob referência determinística ao SHA-256.
func SanitizeCommandArgsForReport(cmd []string, promptSHA256 string) []string {
	if len(cmd) == 0 {
		return nil
	}
	out := make([]string, 0, len(cmd))
	for _, arg := range cmd {
		if strings.HasPrefix(arg, "--print=") {
			if strings.TrimSpace(promptSHA256) != "" {
				out = append(out, "--print=<redacted:sha256:"+promptSHA256+">")
			} else {
				out = append(out, "--print=<redacted>")
			}
			continue
		}
		sanitized, _ := SanitizeDiagnosticText(arg, 512)
		out = append(out, sanitized)
	}
	return out
}

func (p *AntigravityCLIProvider) hostEnv() []string {
	if p.cfg.HostEnv != nil {
		return p.cfg.HostEnv
	}
	return os.Environ()
}

type parsedCLIOutput struct {
	text                    string
	observedModel           string
	providerStatus          string
	providerDurationSeconds float64
	numTurns                int
	usageObserved           string
	tokens                  CLITokenUsage
	toolInvocationsObserved string
	editToolObserved        bool
	jsonStructured          bool
}

// parseCLIPrintOutput extrai exclusivamente evidências presentes no stdout retornado
// pelo fornecedor. Nunca preenche observedModel a partir do modelo solicitado e
// nunca soma thinking_tokens novamente ao total_tokens reportado pelo fornecedor.
func parseCLIPrintOutput(stdout string) parsedCLIOutput {
	trimmed := strings.TrimSpace(stdout)
	out := parsedCLIOutput{
		text:                    trimmed,
		observedModel:           "unknown",
		providerStatus:          "unknown",
		usageObserved:           "unavailable",
		toolInvocationsObserved: "unknown",
		jsonStructured:          false,
	}
	if trimmed == "" {
		return out
	}

	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return out
	}

	out.jsonStructured = true
	for _, key := range []string{"result", "response", "text", "output", "content", "message"} {
		if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
			out.text = strings.TrimSpace(s)
			break
		}
	}

	if st, ok := obj["status"].(string); ok && strings.TrimSpace(st) != "" {
		out.providerStatus = strings.TrimSpace(st)
	}
	if dur, ok := obj["duration_seconds"].(float64); ok && dur >= 0 {
		out.providerDurationSeconds = dur
	}
	if turns, ok := obj["num_turns"].(float64); ok && turns >= 0 {
		out.numTurns = int(turns)
	}

	if m := extractObservedModel(obj); m != "" {
		out.observedModel = m
	}

	if usageRaw, ok := obj["usage"]; ok && usageRaw != nil {
		if b, err := json.Marshal(usageRaw); err == nil && len(b) > 0 && string(b) != "null" && string(b) != "{}" {
			out.usageObserved = string(b)
			var u CLITokenUsage
			if err := json.Unmarshal(b, &u); err == nil {
				u.Available = true
				out.tokens = u
			}
		}
	}

	out.toolInvocationsObserved, out.editToolObserved = extractToolInvocations(obj)
	return out
}

func detectStaticConfigIncompatibilities(cfg AntigravityCLIConfig) []ConfigIncompatibility {
	if strings.EqualFold(strings.TrimSpace(cfg.Mode), "plan") && cfg.DisableSlashCmds {
		sev := "warning"
		if cfg.RequireEffectiveMode {
			sev = "blocking"
		}
		return []ConfigIncompatibility{
			{
				Code:     "MODE_PLAN_IGNORED_BY_DISABLE_SLASH_COMMANDS",
				Severity: sev,
				Detail:   "--mode plan has no effect while --disable-slash-commands is enabled (empirically observed on agy 1.5.21)",
			},
		}
	}
	return nil
}

func detectStderrConfigIncompatibilities(stderr, requestedMode string) []ConfigIncompatibility {
	lower := strings.ToLower(stderr)
	if strings.Contains(lower, "has no effect") && strings.Contains(lower, "--mode") {
		return []ConfigIncompatibility{
			{
				Code:     "MODE_IGNORED_BY_PROVIDER_WARNING",
				Severity: "warning",
				Detail:   fmt.Sprintf("provider stderr warned that --mode %s has no effect", requestedMode),
			},
		}
	}
	return nil
}

func extractObservedModel(obj map[string]any) string {
	for _, key := range []string{"model", "model_id", "modelName", "model_name"} {
		if s, ok := obj[key].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	for _, nestedKey := range []string{"metadata", "meta", "response"} {
		if nested, ok := obj[nestedKey].(map[string]any); ok {
			if m := extractObservedModel(nested); m != "" {
				return m
			}
		}
	}
	return ""
}

func extractToolInvocations(obj map[string]any) (string, bool) {
	for _, key := range []string{"tool_calls", "toolCalls", "tools_used", "tool_invocations"} {
		raw, exists := obj[key]
		if !exists || raw == nil {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			continue
		}
		if len(list) == 0 {
			return "none", false
		}
		names := make([]string, 0, len(list))
		editSeen := false
		for _, item := range list {
			name := extractToolName(item)
			if name == "" {
				name = "unnamed_tool"
			}
			names = append(names, name)
			if isPotentialEditTool(name) {
				editSeen = true
			}
		}
		return fmt.Sprintf("observed(%d): %s", len(names), strings.Join(names, ",")), editSeen
	}
	return "unknown", false
}

func extractToolName(item any) string {
	switch v := item.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		for _, k := range []string{"name", "tool", "function"} {
			if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func isPotentialEditTool(name string) bool {
	lower := strings.ToLower(name)
	for _, token := range []string{"edit", "write", "patch", "replace", "delete", "remove", "mkdir", "shell", "bash", "exec", "run_command"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

func deriveNoEditToolsState(workspaceClean bool, toolInvocationsObserved string, editToolObserved bool) string {
	if !workspaceClean || editToolObserved {
		return "violated"
	}
	if toolInvocationsObserved == "none" {
		return "verified_no_tools"
	}
	return "unknown"
}

var (
	reBearerHeader  = regexp.MustCompile(`(?i)(authorization\s*:\s*bearer\s+|bearer\s+)[^\s"',;]+`)
	reCookieHeader  = regexp.MustCompile(`(?i)((?:set-)?cookie\s*:\s*)[^\r\n]+`)
	reGoogleAPIKey  = regexp.MustCompile(`AIza[0-9A-Za-z_-]{16,}`)
	reGoogleOAuth   = regexp.MustCompile(`ya29\.[0-9A-Za-z._-]{16,}`)
	reOpenAIKey     = regexp.MustCompile(`\bsk-[0-9A-Za-z_-]{16,}`)
	reGitHubToken   = regexp.MustCompile(`\bgh[pou]_[0-9A-Za-z]{16,}`)
	reSensitiveKV   = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:API_KEY|ACCESS_TOKEN|REFRESH_TOKEN|AUTH_TOKEN|OAUTH_TOKEN|ID_TOKEN|SECRET|PASSWORD|PRIVATE_KEY|COOKIE|CREDENTIAL)[A-Z0-9_]*)\s*=\s*([^\s"',;]+)`)
	reSensitiveJSON = regexp.MustCompile(`(?i)("(?:access_token|refresh_token|id_token|api_key|authorization|cookie|password|secret|private_key)")\s*:\s*"[^"]*"`)
)

// SanitizeTextPreservingWhitespace remove deterministicamente padrões de credenciais,
// tokens, chaves de API e cookies preservando integralmente quebras de linha e espaços
// originais para permitir comparação criptográfica fiel (SHA-256) quando não há segredos.
func SanitizeTextPreservingWhitespace(raw string) string {
	if raw == "" {
		return ""
	}
	s := reBearerHeader.ReplaceAllString(raw, "${1}[REDACTED]")
	s = reCookieHeader.ReplaceAllString(s, "${1}[REDACTED]")
	s = reGoogleAPIKey.ReplaceAllString(s, "[REDACTED_API_KEY]")
	s = reGoogleOAuth.ReplaceAllString(s, "[REDACTED_OAUTH_TOKEN]")
	s = reOpenAIKey.ReplaceAllString(s, "[REDACTED_API_KEY]")
	s = reGitHubToken.ReplaceAllString(s, "[REDACTED_TOKEN]")
	s = reSensitiveKV.ReplaceAllString(s, "${1}=[REDACTED]")
	s = reSensitiveJSON.ReplaceAllString(s, `${1}:"[REDACTED]"`)
	return s
}

// SanitizeDiagnosticText remove deterministicamente padrões de credenciais, tokens,
// chaves de API e cookies, aplicando limite seguro de tamanho e indicando truncamento.
func SanitizeDiagnosticText(raw string, maxBytes int) (string, bool) {
	if maxBytes <= 0 {
		maxBytes = DefaultDiagnosticPreviewMax
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}

	s = SanitizeTextPreservingWhitespace(s)

	if len(s) > maxBytes {
		return s[:maxBytes] + "...[truncated]", true
	}
	return s, false
}

// SanitizeArgsForReport sanitiza argumentos de linha de comando antes de incluí-los em relatórios.
func SanitizeArgsForReport(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, 0, len(args))
	for _, arg := range args {
		sanitized, _ := SanitizeDiagnosticText(arg, 512)
		out = append(out, sanitized)
	}
	return out
}

func formatMetadataNote(meta CLIExecutionMetadata) string {
	b, err := json.Marshal(meta)
	if err != nil {
		return ""
	}
	return string(b)
}

type subprocessResult struct {
	Stdout          string
	Stderr          string
	StdoutTruncated bool
	StderrTruncated bool
	ExitCode        int
	Err             error
}

func runSubprocessSafe(ctx context.Context, binPath string, args []string, safeEnv []string, workDir string) subprocessResult {
	cmd := exec.Command(binPath, args...)
	cmd.Env = safeEnv
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdoutBuf := &limitedBuffer{limit: maxCLIStdoutBytes}
	stderrBuf := &limitedBuffer{limit: maxCLIStderrBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		return subprocessResult{ExitCode: -1, Err: err}
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var runErr error
	select {
	case runErr = <-waitCh:
	case <-ctx.Done():
		pgid := cmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case <-waitCh:
		case <-time.After(processKillGracePeriod):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			<-waitCh
		}
		runErr = ctx.Err()
	}

	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return subprocessResult{
		Stdout:          stdoutBuf.String(),
		Stderr:          stderrBuf.String(),
		StdoutTruncated: stdoutBuf.Truncated(),
		StderrTruncated: stderrBuf.Truncated(),
		ExitCode:        exitCode,
		Err:             runErr,
	}
}

type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	remaining := l.limit - l.buf.Len()
	if remaining <= 0 {
		if len(p) > 0 {
			l.truncated = true
		}
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = l.buf.Write(p[:remaining])
		l.truncated = true
	} else {
		_, _ = l.buf.Write(p)
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *limitedBuffer) Truncated() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.truncated
}

func withBoundedTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		if time.Until(deadline) <= d {
			return ctx, func() {}
		}
	}
	return context.WithTimeout(ctx, d)
}

// ClassifyProviderDiagnosticError classifica deterministicamente falhas de execução do provedor
// em categorias canônicas a partir do erro de processo e das mensagens sanitizadas de stdout/stderr.
func ClassifyProviderDiagnosticError(runErr error, stdout, stderr string) ErrorKind {
	if errors.Is(runErr, context.DeadlineExceeded) {
		return ErrKindTimeout
	}
	if errors.Is(runErr, context.Canceled) {
		return ErrKindCanceled
	}
	combined := strings.ToLower(stderr + "\n" + stdout)
	switch {
	case strings.Contains(combined, "quota") || strings.Contains(combined, "rate limit") ||
		strings.Contains(combined, "resource_exhausted") || strings.Contains(combined, "too many requests") ||
		strings.Contains(combined, "limit exceeded") || strings.Contains(combined, "429"):
		return ErrKindQuotaExhausted
	case strings.Contains(combined, "billing") || strings.Contains(combined, "ai credits") ||
		strings.Contains(combined, "payment required") || strings.Contains(combined, "402"):
		return ErrKindFinancialBlocked
	case strings.Contains(combined, "unauthenticated") || strings.Contains(combined, "login required") ||
		strings.Contains(combined, "not authenticated") || strings.Contains(combined, "invalid credentials") ||
		strings.Contains(combined, "unauthorized") || strings.Contains(combined, "api key"):
		return ErrKindAuthRequired
	case strings.Contains(combined, "unknown flag") || strings.Contains(combined, "flag provided but not defined") ||
		strings.Contains(combined, "invalid flag") || strings.Contains(combined, "invalid argument") ||
		strings.Contains(combined, "bad flag") || strings.Contains(combined, "conflicts with") ||
		strings.Contains(combined, "invalid model selection"):
		return ErrKindInvalidArgument
	case strings.Contains(combined, "model not found") || strings.Contains(combined, "unknown model") ||
		strings.Contains(combined, "model unavailable") || strings.Contains(combined, "unsupported model") ||
		strings.Contains(combined, "invalid model"):
		return ErrKindModelUnavailable
	case strings.Contains(combined, "sandbox") && (strings.Contains(combined, "init") ||
		strings.Contains(combined, "failed") || strings.Contains(combined, "namespace") ||
		strings.Contains(combined, "bwrap") || strings.Contains(combined, "seccomp") ||
		strings.Contains(combined, "permission denied")):
		return ErrKindSandboxInitFailed
	default:
		return ErrKindExecutionFailed
	}
}

// ExtractStructuredErrorDiagnostics extrai de forma determinística e sanitizada apenas campos
// diagnósticos seguros do JSON de erro do provedor e a prévia do stderr, sem expor prompts,
// respostas completas, conteúdo do projeto ou credenciais.
func ExtractStructuredErrorDiagnostics(stdout, stderr string) (providerMsg string, errorFields map[string]string, stderrPreview string, stderrTruncated bool) {
	stderrPreview, stderrTruncated = SanitizeDiagnosticText(stderr, DefaultDiagnosticPreviewMax)

	var raw map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout)), &raw); err == nil && len(raw) > 0 {
		fields := make(map[string]string)
		allowKeys := []string{
			"status", "error", "message", "reason", "detail", "details",
			"code", "type", "error_code", "error_type", "subtype", "stop_reason",
		}
		for _, k := range allowKeys {
			v, ok := raw[k]
			if !ok || v == nil {
				continue
			}
			switch tv := v.(type) {
			case string:
				if s, _ := SanitizeDiagnosticText(tv, 512); s != "" {
					fields[k] = s
				}
			case float64:
				fields[k] = fmt.Sprintf("%g", tv)
			case bool:
				fields[k] = fmt.Sprintf("%t", tv)
			case map[string]any:
				for _, nk := range []string{"message", "code", "status", "type", "reason", "detail"} {
					if nv, nok := tv[nk]; nok && nv != nil {
						var ns string
						switch ntv := nv.(type) {
						case string:
							ns, _ = SanitizeDiagnosticText(ntv, 512)
						case float64:
							ns = fmt.Sprintf("%g", ntv)
						}
						if ns != "" {
							fields[k+"."+nk] = ns
						}
					}
				}
			}
		}
		if len(fields) > 0 {
			errorFields = fields
		}
		for _, primary := range []string{"error.message", "error", "message", "reason", "detail", "details", "error.reason"} {
			if msg := strings.TrimSpace(fields[primary]); msg != "" {
				providerMsg = msg
				break
			}
		}
	}

	if providerMsg == "" && stderrPreview != "" {
		for _, line := range strings.Split(stderrPreview, "\n") {
			if t := strings.TrimSpace(line); t != "" {
				providerMsg, _ = SanitizeDiagnosticText(t, 512)
				break
			}
		}
	}
	return providerMsg, errorFields, stderrPreview, stderrTruncated
}

func classifyProcessErr(ctx context.Context, runErr error, combined string) ErrorKind {
	if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrKindTimeout
	}
	if errors.Is(runErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return ErrKindCanceled
	}
	if k := detectBillingOrQuotaSignal(combined); k != ErrKindUnknown {
		return k
	}
	return ErrKindExecutionFailed
}

func detectBillingOrQuotaSignal(text string) ErrorKind {
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "quota") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "resource_exhausted"):
		return ErrKindQuotaExhausted
	case strings.Contains(lower, "billing") || strings.Contains(lower, "ai credits") || strings.Contains(lower, "payment required"):
		return ErrKindFinancialBlocked
	case strings.Contains(lower, "api key") || strings.Contains(lower, "unauthenticated") || strings.Contains(lower, "login required"):
		return ErrKindAuthRequired
	default:
		return ErrKindUnknown
	}
}

func isDeprecatedOrRemovedModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(lower, "gemini-3.8-") || strings.HasPrefix(lower, "gemini-4-argon-")
}

func isPlausibleModelID(id string) bool {
	if len(id) < 3 {
		return false
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' || r == '_' {
			continue
		}
		return false
	}
	return strings.ContainsRune(id, '-')
}

func sanitizeMessage(msg string) string {
	s, _ := SanitizeDiagnosticText(msg, 512)
	return s
}

func snapshotDirectory(root string) (map[string]string, error) {
	snap := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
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
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		snap[rel] = "file:" + hex.EncodeToString(h.Sum(nil))
		return nil
	})
	return snap, err
}

func mapsEqual(a, b map[string]string) bool {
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
