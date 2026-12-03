package selfcycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
)

const (
	MaxSyncFiles      = 5000
	MaxSyncFileBytes  = 10 * 1024 * 1024 // 10 MiB por arquivo
	MaxSyncTotalBytes = 64 * 1024 * 1024 // 64 MiB total sincronizado
)

var (
	// ErrAgentConfinementBlocked indica que o confinamento externo obrigatório
	// do agente real não está comprovado para a configuração efetiva atual.
	ErrAgentConfinementBlocked = errors.New("agent external confinement blocked fail-closed")

	// ErrWorkspaceSyncViolation indica violação de segurança durante exportação ou
	// sincronização controlada do workspace (symlink, hardlink, arquivo especial, traversal ou limite).
	ErrWorkspaceSyncViolation = errors.New("controlled workspace sync security violation")
)

// ConfinementEvidence vincula verificações prévias de segurança diretamente ao
// fingerprint determinístico da configuração efetiva (backend, runtime, imagem,
// digest, mounts, rede e limites). Exige atestação interna (attested=true) e validade
// temporal para impedir fabricação por struct literal externa.
// Ressalva: o campo privado attested evita fabricação acidental fora do pacote, mas não
// constitui, isoladamente, prova criptográfica de procedência.
type ConfinementEvidence struct {
	BackendKind       isolation.BackendKind `json:"backend_kind"`
	ConfigFingerprint string                `json:"config_fingerprint"`
	Issuer            string                `json:"issuer"`
	ImageDigestOK     bool                  `json:"image_digest_ok"`
	DedicatedHomeOK   bool                  `json:"dedicated_home_ok"`
	SecuritySuiteOK   bool                  `json:"security_suite_ok"`
	VerifiedAt        time.Time             `json:"verified_at"`
	ExpiresAt         time.Time             `json:"expires_at"`
	attested          bool
}

// IssueConfinementEvidence emite uma evidência atestada pelo supervisor vinculada
// ao fingerprint exato da configuração verificada e com expiração obrigatória.
func IssueConfinementEvidence(
	kind isolation.BackendKind,
	fingerprint string,
	issuer string,
	imageDigestOK, dedicatedHomeOK, securitySuiteOK bool,
	now time.Time,
	ttl time.Duration,
) (*ConfinementEvidence, error) {
	if strings.TrimSpace(fingerprint) == "" || strings.TrimSpace(issuer) == "" || ttl <= 0 {
		return nil, fmt.Errorf("%w: confinement evidence requires non-empty fingerprint, issuer, and positive ttl", ErrAgentConfinementBlocked)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return &ConfinementEvidence{
		BackendKind:       kind,
		ConfigFingerprint: fingerprint,
		Issuer:            issuer,
		ImageDigestOK:     imageDigestOK,
		DedicatedHomeOK:   dedicatedHomeOK,
		SecuritySuiteOK:   securitySuiteOK,
		VerifiedAt:        now,
		ExpiresAt:         now.Add(ttl),
		attested:          true,
	}, nil
}

// AgentConfinementCheck registra deterministicamente a avaliação de confinamento
// vinculada à configuração efetiva do ExecutionBackend.
type AgentConfinementCheck struct {
	BackendKind                   isolation.BackendKind             `json:"backend_kind"`
	ConfigFingerprint             string                            `json:"config_fingerprint,omitempty"`
	Capabilities                  isolation.BackendCapabilityReport `json:"capabilities"`
	EvidenceMatched               bool                              `json:"evidence_matched"`
	ExternalConfinementGuaranteed bool                              `json:"external_confinement_guaranteed"`
	BlockingReasons               []string                          `json:"blocking_reasons,omitempty"`
}

// EvaluateAgentConfinement avalia se o backend aprovado (Podman rootless) possui
// evidência atestada, não expirada e válida para o fingerprint exato da especificação atual.
// Jamais aceita fallback nativo nem struct literal não atestada.
func EvaluateAgentConfinement(
	backend isolation.ExecutionBackend,
	caps isolation.BackendCapabilityReport,
	spec isolation.ExecutionSpec,
	evidence *ConfinementEvidence,
) AgentConfinementCheck {
	check := AgentConfinementCheck{
		BackendKind:  isolation.BackendUnknown,
		Capabilities: caps,
	}

	if backend == nil {
		check.BlockingReasons = append(check.BlockingReasons, "nenhum ExecutionBackend aprovado configurado (fallback nativo proibido)")
		return check
	}
	check.BackendKind = backend.Kind()
	fp := spec.Fingerprint(backend.Kind(), caps.RuntimeVersion)
	check.ConfigFingerprint = fp

	if backend.Kind() != isolation.BackendPodmanRootless {
		check.BlockingReasons = append(check.BlockingReasons, fmt.Sprintf("backend %q não aprovado para execução de agentes reais (requer %q)", backend.Kind(), isolation.BackendPodmanRootless))
	}
	if caps.Rootless != isolation.CapabilityVerified {
		check.BlockingReasons = append(check.BlockingReasons, fmt.Sprintf("execução rootless não verificada (estado=%s)", caps.Rootless))
	}
	if strings.TrimSpace(spec.Image) == "" {
		check.BlockingReasons = append(check.BlockingReasons, "imagem OCI de execução não configurada/autorizada")
	}
	if strings.TrimSpace(spec.ImageDigest) == "" {
		check.BlockingReasons = append(check.BlockingReasons, "digest verificável da imagem OCI não configurado")
	}
	if strings.TrimSpace(spec.DedicatedHomeDir) == "" {
		check.BlockingReasons = append(check.BlockingReasons, "perfil dedicado de autenticação (HOME separado do usuário) não configurado")
	}
	for _, m := range spec.Mounts {
		if m.Target == "/opt/agy" && strings.TrimSpace(spec.BinarySHA256) == "" {
			check.BlockingReasons = append(check.BlockingReasons, "hash SHA-256 do executável externo /opt/agy não verificado")
			break
		}
	}
	if spec.Limits.MemoryMB <= 0 || spec.Limits.PIDsMax <= 0 || spec.Limits.CPUs <= 0 {
		check.BlockingReasons = append(check.BlockingReasons, "limites obrigatórios de recursos (memória, PIDs, CPU) não configurados")
	}

	if evidence == nil {
		check.BlockingReasons = append(check.BlockingReasons, "nenhuma evidência de verificação de confinamento vinculada à configuração atual")
		return check
	}
	if !evidence.attested || strings.TrimSpace(evidence.Issuer) == "" {
		check.BlockingReasons = append(check.BlockingReasons, "evidência de confinamento não atestada ou sem procedência verificável")
		return check
	}
	if evidence.ExpiresAt.IsZero() || !time.Now().UTC().Before(evidence.ExpiresAt) {
		check.BlockingReasons = append(check.BlockingReasons, "evidência de confinamento expirada")
		return check
	}
	if evidence.BackendKind != backend.Kind() || evidence.ConfigFingerprint != fp {
		check.BlockingReasons = append(check.BlockingReasons, "evidência de confinamento invalidada: configuração efetiva (imagem, runtime, mounts, rede ou limites) foi alterada")
		return check
	}
	if !evidence.ImageDigestOK {
		check.BlockingReasons = append(check.BlockingReasons, "verificação da imagem OCI e digest pendente")
	}
	if !evidence.DedicatedHomeOK {
		check.BlockingReasons = append(check.BlockingReasons, "autenticação manual do perfil dedicado pendente")
	}
	if !evidence.SecuritySuiteOK {
		check.BlockingReasons = append(check.BlockingReasons, "suíte de segurança para a configuração atual não verificada")
	}

	if len(check.BlockingReasons) == 0 {
		check.EvidenceMatched = true
		check.ExternalConfinementGuaranteed = true
	}
	return check
}

// ProviderImplementerConfig configura a ponte entre Project Self, ExecutionBackend
// (Podman rootless) e o contrato de fornecedor (sem fallback nativo).
type ProviderImplementerConfig struct {
	Backend                isolation.ExecutionBackend
	ProviderID             string
	ProviderVersion        string
	Authority              *provider.FinancialAuthority
	Financial              provider.FinancialStatus
	TaskID                 string
	Model                  string
	Effort                 string        // opcional: omitido por padrão para respeitar o esforço definido pelo ID do modelo
	Timeout                time.Duration // limite exato de implementação (--print-timeout)
	ExternalProcessTimeout time.Duration // opcional: timeout total do container (startup + impl + shutdown)
	Prompt                 string
	Image                  string
	ImageDigest            string
	BinarySHA256           string
	ExecutionMode          string // padrão: "accept-edits" (menor privilégio anunciado para edição)
	DedicatedHomeDir       string
	AgyBinaryInImage       string // caminho do binário dentro do container (ex.: /opt/agy)
	ExtraMounts            []isolation.MountSpec
	ForbiddenPaths         []string
	Network                isolation.NetworkPolicy
	Limits                 isolation.ResourceLimits
	DisableSELinux         bool
	ConfinementEvidence    *ConfinementEvidence
	EvidenceDir            string                // opcional: persiste diagnóstico sanitizado em caso de falha do provedor
	TelemetryOut           *ImplementerTelemetry // opcional: recebe métricas/limpeza do container e durações de etapa
}

// FirstRealContributionAllowedScope define os únicos arquivos autorizados para a primeira tarefa real N2.
var FirstRealContributionAllowedScope = []string{
	"internal/version/version.go",
	"internal/version/version_test.go",
}

// BuildFirstContributionPrompt monta um prompt enxuto e estritamente escopado para a tarefa N2 Info.Short().
func BuildFirstContributionPrompt() string {
	return strings.TrimSpace(`Tarefa N2 supervisionada na cópia isolada do workspace do Praxis.
Objetivo único:
1. Em internal/version/version.go, adicionar o método:
func (i Info) Short() string {
    return fmt.Sprintf("%s@%s", i.Version, i.Commit)
}
2. Em internal/version/version_test.go, adicionar um teste unitário TestInfoShort verificando Info.Short().

Restrições obrigatórias:
- Modifique EXCLUSIVAMENTE internal/version/version.go e internal/version/version_test.go.
- Preserve todos os testes existentes.
- Não modifique supervisor, políticas, validador, go.mod/go.sum ou quaisquer outros arquivos.
- Não execute git commit, git push ou alterações de configuração.
- Ao concluir, resuma objetivamente os arquivos alterados.`)
}

// BuildAgentExecutionSpec constrói a especificação determinística do container
// para o implementador real, sem argumentos arbitrários fornecidos por agentes.
func BuildAgentExecutionSpec(cfg ProviderImplementerConfig, exportDir string) isolation.ExecutionSpec {
	prompt := cfg.Prompt
	if strings.TrimSpace(prompt) == "" {
		prompt = BuildFirstContributionPrompt()
	}
	agyBin := strings.TrimSpace(cfg.AgyBinaryInImage)
	if agyBin == "" {
		agyBin = "/opt/agy"
	}
	netPol := cfg.Network
	if netPol == "" {
		netPol = isolation.NetworkIsolatedPasta
	}
	execMode := strings.TrimSpace(cfg.ExecutionMode)
	if execMode == "" {
		execMode = "accept-edits"
	}
	cliProv := provider.NewAntigravityCLIProvider(provider.AntigravityCLIConfig{
		Mode:             execMode,
		Effort:           strings.TrimSpace(cfg.Effort),
		EnableSandbox:    true,
		DisableG1Credits: true,
		DisableSlashCmds: false, // evita anulação de --mode por incompatibilidade conhecida com --disable-slash-commands
	})
	agyArgs := cliProv.BuildArgs(strings.TrimSpace(cfg.Model), cfg.Timeout, `{"useG1Credits":false}`, nil, prompt)
	specTimeout := cfg.Timeout
	if cfg.ExternalProcessTimeout > specTimeout {
		specTimeout = cfg.ExternalProcessTimeout
	}

	return isolation.ExecutionSpec{
		TaskID:           cfg.TaskID,
		Image:            cfg.Image,
		ImageDigest:      cfg.ImageDigest,
		BinarySHA256:     cfg.BinarySHA256,
		WorkDir:          exportDir,
		ContainerWorkDir: isolation.DefaultContainerWorkDir,
		DedicatedHomeDir: cfg.DedicatedHomeDir,
		Mounts:           append([]isolation.MountSpec(nil), cfg.ExtraMounts...),
		Network:          netPol,
		Limits:           cfg.Limits,
		Timeout:          specTimeout,
		Command:          append([]string{agyBin}, agyArgs...),
		ForbiddenPaths:   append([]string(nil), cfg.ForbiddenPaths...),
		DisableSELinux:   cfg.DisableSELinux,
	}
}

// NewProviderImplementer cria um ImplementerFunc para o Project Self que executa o
// fornecedor exclusivamente através do ExecutionBackend aprovado (Podman rootless),
// usando exportação controlada do workspace sem expor metadados .git ao container.
func NewProviderImplementer(cfg ProviderImplementerConfig, outMeta **provider.CLIExecutionMetadata) ImplementerFunc {
	return func(ctx context.Context, worktreeDir string) error {
		provID := strings.TrimSpace(cfg.ProviderID)
		if provID == "" {
			provID = "antigravity-cli"
		}

		// 1. Proíbe fallback silencioso para execução nativa.
		if cfg.Backend == nil {
			return fmt.Errorf("%w: execution backend is nil (native fallback forbidden)", ErrAgentConfinementBlocked)
		}

		// 2. Gate financeiro fail-closed obrigatório (HMAC do supervisor).
		if cfg.Authority == nil {
			return &provider.ProviderError{
				Kind:       provider.ErrKindFinancialBlocked,
				ProviderID: provID,
				Message:    "provider implementer blocked fail-closed: financial authority is nil",
			}
		}
		if err := cfg.Authority.Verify(provID, provider.TransportCLI, cfg.Financial, time.Now().UTC()); err != nil {
			return err
		}

		// 3. Exportação controlada do workspace SEM .git (protege metadados Git do repo principal).
		exportDir, err := os.MkdirTemp("", "praxis-agent-export-*")
		if err != nil {
			return fmt.Errorf("create controlled workspace export: %w", err)
		}
		defer os.RemoveAll(exportDir)

		if err := exportWorkspaceWithoutGit(worktreeDir, exportDir); err != nil {
			return fmt.Errorf("export workspace without .git: %w", err)
		}

		// 4. Descoberta de capacidades + avaliação de confinamento diretamente sobre o spec efetivo.
		caps, capErr := cfg.Backend.Capabilities(ctx)
		if capErr != nil {
			return fmt.Errorf("%w: backend capabilities unavailable: %v", ErrAgentConfinementBlocked, capErr)
		}
		spec := BuildAgentExecutionSpec(cfg, exportDir)
		check := EvaluateAgentConfinement(cfg.Backend, caps, spec, cfg.ConfinementEvidence)
		if !check.ExternalConfinementGuaranteed {
			return fmt.Errorf("%w: %s", ErrAgentConfinementBlocked, strings.Join(check.BlockingReasons, "; "))
		}

		// 5. Preparação e execução exclusiva no backend isolado (zero retries, zero fallback nativo).
		if err := cfg.Backend.Prepare(ctx, spec); err != nil {
			return fmt.Errorf("backend prepare: %w", err)
		}
		implStart := time.Now()
		outcome, runErr := cfg.Backend.Run(ctx, spec)
		implDur := time.Since(implStart)

		if cfg.TelemetryOut != nil {
			mCopy := outcome.Metrics
			cleaned := outcome.CleanedUp
			cfg.TelemetryOut.ContainerMetrics = &mCopy
			cfg.TelemetryOut.ContainerCleanedUp = &cleaned
			cfg.TelemetryOut.ImplementationDur = implDur
		}

		execMode := strings.TrimSpace(cfg.ExecutionMode)
		if execMode == "" {
			execMode = "accept-edits"
		}
		provVer := strings.TrimSpace(cfg.ProviderVersion)
		if provVer == "" {
			provVer = "unknown"
		}

		if runErr != nil {
			wsState := checkWorktreeCleanState(worktreeDir)
			meta := buildMetaFromOutcome(provID, provVer, execMode, cfg.Model, outcome, runErr, wsState)
			if strings.TrimSpace(cfg.EvidenceDir) != "" {
				if diagPath, wErr := saveProviderFailureDiagnostic(cfg.EvidenceDir, cfg.TaskID, meta); wErr == nil {
					meta.DiagnosticEvidencePath = diagPath
				}
			}
			if outMeta != nil {
				*outMeta = &meta
			}
			if meta.ProviderErrorMessage != "" {
				return fmt.Errorf("backend run failed (exit=%d kind=%s cleaned=%t): %s", outcome.ExitCode, meta.ErrorKind, outcome.CleanedUp, meta.ProviderErrorMessage)
			}
			return fmt.Errorf("backend run failed (exit=%d kind=%s cleaned=%t): %w", outcome.ExitCode, meta.ErrorKind, outcome.CleanedUp, runErr)
		}

		// 6. Sincroniza alterações (incluindo exclusões) da cópia exportada de volta para
		// a worktree candidata com validação estrita contra symlinks, hardlinks, especiais e limites.
		syncStart := time.Now()
		if err := syncExportBackToWorktree(exportDir, worktreeDir); err != nil {
			if outMeta != nil {
				meta := buildMetaFromOutcome(provID, provVer, execMode, cfg.Model, outcome, err, "unknown")
				meta.FailureStage = "workspace_sync"
				if strings.TrimSpace(cfg.EvidenceDir) != "" {
					if diagPath, wErr := saveProviderFailureDiagnostic(cfg.EvidenceDir, cfg.TaskID, meta); wErr == nil {
						meta.DiagnosticEvidencePath = diagPath
					}
				}
				*outMeta = &meta
			}
			return fmt.Errorf("sync exported workspace back to candidate worktree: %w", err)
		}
		if cfg.TelemetryOut != nil {
			cfg.TelemetryOut.SyncDur = time.Since(syncStart)
		}
		if outMeta != nil {
			wsState := checkWorktreeCleanState(worktreeDir)
			meta := buildMetaFromOutcome(provID, provVer, execMode, cfg.Model, outcome, nil, wsState)
			if strings.TrimSpace(cfg.EvidenceDir) != "" {
				if respPath, wErr := saveSanitizedProviderResponse(cfg.EvidenceDir, cfg.TaskID, outcome.Stdout, outcome.Stderr, meta); wErr == nil {
					meta.DiagnosticEvidencePath = respPath
				}
			}
			*outMeta = &meta
		}
		return nil
	}
}

func buildMetaFromOutcome(providerID, providerVersion, requestedMode, requestedModel string, outcome isolation.ExecutionOutcome, runErr error, workspaceState string) provider.CLIExecutionMetadata {
	if workspaceState == "" {
		workspaceState = "unknown"
	}
	effectiveMode := "unknown"
	lowerErr := strings.ToLower(outcome.Stderr)
	if strings.Contains(lowerErr, "has no effect") && strings.Contains(lowerErr, "--mode") {
		effectiveMode = "ignored"
	}
	meta := provider.CLIExecutionMetadata{
		ProviderID:               providerID,
		ProviderVersion:          providerVersion,
		Transport:                string(provider.TransportCLI),
		RequestedModel:           requestedModel,
		ObservedModel:            "unknown",
		ProviderStatus:           "unknown",
		UsageObserved:            "unavailable",
		TokenUsageState:          "not_observed",
		WorkspaceState:           workspaceState,
		WorkspaceClean:           workspaceState == "clean",
		ToolInvocationsObserved:  "unknown",
		NoEditToolsExecutedState: "unknown",
		Mode: provider.ModeEnforcementStatus{
			Requested: requestedMode,
			Effective: effectiveMode,
		},
		ExitCode:      outcome.ExitCode,
		TotalDuration: outcome.Metrics.WallDuration.String(),
		Simulated:     false,
		Settings: provider.SettingsEnforcementStatus{
			Requested:           `{"useG1Credits":false}`,
			PreparedLocally:     true,
			AppliedLocally:      true,
			ConfirmedExternally: "unknown",
		},
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(outcome.Stdout)), &raw); err == nil {
		meta.JSONStructured = true
		if st, ok := raw["status"].(string); ok {
			meta.ProviderStatus = st
		}
		if dur, ok := raw["duration_seconds"].(float64); ok {
			meta.ProviderDurationSeconds = dur
		}
		if turns, ok := raw["num_turns"].(float64); ok {
			meta.NumTurns = int(turns)
		}
		if uRaw, ok := raw["usage"]; ok && uRaw != nil {
			if b, err := json.Marshal(uRaw); err == nil {
				meta.UsageObserved = string(b)
				var u provider.CLITokenUsage
				if json.Unmarshal(b, &u) == nil {
					u.Available = true
					meta.Tokens = u
					if u.InputTokens == 0 && u.OutputTokens == 0 && u.ThinkingTokens == 0 && u.CacheReadTokens == 0 && u.TotalTokens == 0 {
						meta.TokenUsageState = "reported_zero"
					} else {
						meta.TokenUsageState = "reported"
					}
				}
			}
		}
	}

	if runErr != nil || outcome.ExitCode != 0 || strings.EqualFold(meta.ProviderStatus, "ERROR") {
		provMsg, errFields, stderrPrev, stderrTrunc := provider.ExtractStructuredErrorDiagnostics(outcome.Stdout, outcome.Stderr)
		meta.FailureStage = "backend_run"
		meta.ErrorKind = provider.ClassifyProviderDiagnosticError(runErr, outcome.Stdout, outcome.Stderr)
		meta.ProviderErrorMessage = provMsg
		meta.ProviderErrorFields = errFields
		meta.StderrPreview = stderrPrev
		meta.StderrTruncated = stderrTrunc
		if !meta.JSONStructured && strings.TrimSpace(outcome.Stdout) != "" {
			stdoutPrev, stdoutTrunc := provider.SanitizeDiagnosticText(outcome.Stdout, 1024)
			meta.StdoutPreview = stdoutPrev
			meta.StdoutTruncated = stdoutTrunc
		}
	}
	return meta
}

func checkWorktreeCleanState(worktreeDir string) string {
	if strings.TrimSpace(worktreeDir) == "" {
		return "unknown"
	}
	cmd := exec.Command("git", "status", "--porcelain")
	cmd.Dir = worktreeDir
	out, err := cmd.Output()
	if err != nil {
		return "unknown"
	}
	if strings.TrimSpace(string(out)) == "" {
		return "clean"
	}
	return "modified"
}

func saveProviderFailureDiagnostic(evidenceDir, taskID string, meta provider.CLIExecutionMetadata) (string, error) {
	if err := os.MkdirAll(evidenceDir, 0o700); err != nil {
		return "", err
	}
	safeTask := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(strings.TrimSpace(taskID))
	if safeTask == "" {
		safeTask = "task"
	}
	path := filepath.Join(evidenceDir, fmt.Sprintf("provider-failure-%s.json", safeTask))
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// saveSanitizedProviderResponse persiste de forma limitada e sanitizada a resposta textual
// do provedor (com redação de credenciais e teto de 64 KiB) para diagnóstico e eventual
// recuperação determinística sem nova inferência.
func saveSanitizedProviderResponse(evidenceDir, taskID, stdout, stderr string, meta provider.CLIExecutionMetadata) (string, error) {
	if err := os.MkdirAll(evidenceDir, 0o700); err != nil {
		return "", err
	}
	safeTask := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(strings.TrimSpace(taskID))
	if safeTask == "" {
		safeTask = "task"
	}
	const maxSavedResponseBytes = 64 * 1024
	var rawObj map[string]any
	respText := stdout
	if json.Unmarshal([]byte(strings.TrimSpace(stdout)), &rawObj) == nil {
		for _, k := range []string{"response", "result", "output", "text", "message"} {
			if s, ok := rawObj[k].(string); ok && strings.TrimSpace(s) != "" {
				respText = s
				break
			}
		}
	}
	sanitizedResp, respTrunc := provider.SanitizeDiagnosticText(respText, maxSavedResponseBytes)
	sanitizedErr, errTrunc := provider.SanitizeDiagnosticText(stderr, provider.DefaultDiagnosticPreviewMax)

	payload := struct {
		TaskID                   string                         `json:"task_id"`
		ProviderID               string                         `json:"provider_id"`
		ProviderVersion          string                         `json:"provider_version,omitempty"`
		ProviderStatus           string                         `json:"provider_status"`
		RequestedModel           string                         `json:"requested_model,omitempty"`
		ObservedModel            string                         `json:"observed_model"`
		ExitCode                 int                            `json:"exit_code"`
		ProviderDurationSeconds  float64                        `json:"provider_duration_seconds,omitempty"`
		WorkspaceState           string                         `json:"workspace_state"`
		Mode                     provider.ModeEnforcementStatus `json:"mode"`
		TokenUsageState          string                         `json:"token_usage_state"`
		Tokens                   provider.CLITokenUsage         `json:"tokens"`
		ToolInvocationsObserved  string                         `json:"tool_invocations_observed"`
		NoEditToolsExecutedState string                         `json:"no_edit_tools_executed_state"`
		ResponseText             string                         `json:"response_text,omitempty"`
		ResponseTruncated        bool                           `json:"response_truncated"`
		StderrPreview            string                         `json:"stderr_preview,omitempty"`
		StderrTruncated          bool                           `json:"stderr_truncated"`
	}{
		TaskID:                   taskID,
		ProviderID:               meta.ProviderID,
		ProviderVersion:          meta.ProviderVersion,
		ProviderStatus:           meta.ProviderStatus,
		RequestedModel:           meta.RequestedModel,
		ObservedModel:            meta.ObservedModel,
		ExitCode:                 meta.ExitCode,
		ProviderDurationSeconds:  meta.ProviderDurationSeconds,
		WorkspaceState:           meta.WorkspaceState,
		Mode:                     meta.Mode,
		TokenUsageState:          meta.TokenUsageState,
		Tokens:                   meta.Tokens,
		ToolInvocationsObserved:  meta.ToolInvocationsObserved,
		NoEditToolsExecutedState: meta.NoEditToolsExecutedState,
		ResponseText:             sanitizedResp,
		ResponseTruncated:        respTrunc,
		StderrPreview:            sanitizedErr,
		StderrTruncated:          errTrunc,
	}
	path := filepath.Join(evidenceDir, fmt.Sprintf("provider-response-%s.json", safeTask))
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// exportWorkspaceWithoutGit exporta a cópia descartável do workspace sem metadados .git.
// Em repositórios/worktrees Git, exporta EXCLUSIVAMENTE arquivos rastreados (`git ls-files -z`),
// impedindo vazamento de arquivos ignorados, não rastreados ou privados (ex.: projeto_contexto_gml.txt).
func exportWorkspaceWithoutGit(srcRoot, dstRoot string) error {
	var fileCount int
	var totalBytes int64

	// Se srcRoot for um repositório/worktree Git válido, usa git ls-files -z.
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = srcRoot
	if lsOut, err := cmd.Output(); err == nil {
		for _, raw := range bytes.Split(lsOut, []byte{0}) {
			if len(raw) == 0 {
				continue
			}
			rel := filepath.FromSlash(string(raw))
			if rel == ".git" || strings.HasPrefix(rel, ".git"+string(os.PathSeparator)) {
				continue
			}
			if err := validateRelativeSyncPath(rel); err != nil {
				return err
			}
			full := filepath.Join(srcRoot, rel)
			info, err := os.Lstat(full)
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				continue
			}
			fileCount++
			totalBytes += info.Size()
			if fileCount > MaxSyncFiles || info.Size() > MaxSyncFileBytes || totalBytes > MaxSyncTotalBytes {
				return fmt.Errorf("%w: export exceeds safety limits (files=%d, file_bytes=%d, total_bytes=%d)", ErrWorkspaceSyncViolation, fileCount, info.Size(), totalBytes)
			}
			if err := copyRegularFileSafe(full, filepath.Join(dstRoot, rel), info.Mode().Perm()); err != nil {
				return err
			}
		}
		return nil
	}

	return filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil || rel == "." {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err := validateRelativeSyncPath(rel); err != nil {
			return err
		}
		target := filepath.Join(dstRoot, rel)
		if d.Type()&os.ModeSymlink != 0 {
			return nil // não propaga symlinks para o container
		}
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		fileCount++
		totalBytes += info.Size()
		if fileCount > MaxSyncFiles || info.Size() > MaxSyncFileBytes || totalBytes > MaxSyncTotalBytes {
			return fmt.Errorf("%w: export exceeds safety limits (files=%d, file_bytes=%d, total_bytes=%d)", ErrWorkspaceSyncViolation, fileCount, info.Size(), totalBytes)
		}
		return copyRegularFileSafe(path, target, info.Mode().Perm())
	})
}

// syncExportBackToWorktree sincroniza de volta arquivos regulares e exclusões,
// rejeitando symlinks, hardlinks (nlink > 1), arquivos especiais, path traversal e excesso de limites.
func syncExportBackToWorktree(exportRoot, worktreeRoot string) error {
	presentFiles := make(map[string]struct{})
	var fileCount int
	var totalBytes int64

	err := filepath.WalkDir(exportRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(exportRoot, path)
		if err != nil || rel == "." {
			return err
		}
		if d.Name() == ".git" || strings.HasPrefix(rel, ".git"+string(os.PathSeparator)) {
			return fmt.Errorf("%w: agent attempted to create .git metadata (%s)", ErrWorkspaceSyncViolation, rel)
		}
		if err := validateRelativeSyncPath(rel); err != nil {
			return err
		}

		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink created in exported workspace is forbidden (%s)", ErrWorkspaceSyncViolation, rel)
		}
		if info.IsDir() {
			targetDir := filepath.Join(worktreeRoot, rel)
			if dstInfo, statErr := os.Lstat(targetDir); statErr == nil && dstInfo.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: destination directory is a symlink (%s)", ErrWorkspaceSyncViolation, rel)
			}
			return os.MkdirAll(targetDir, 0o755)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: special non-regular file is forbidden (%s, mode=%s)", ErrWorkspaceSyncViolation, rel, info.Mode())
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
			return fmt.Errorf("%w: hardlink (nlink=%d) is forbidden (%s)", ErrWorkspaceSyncViolation, st.Nlink, rel)
		}

		fileCount++
		totalBytes += info.Size()
		if fileCount > MaxSyncFiles {
			return fmt.Errorf("%w: file count %d exceeds limit %d", ErrWorkspaceSyncViolation, fileCount, MaxSyncFiles)
		}
		if info.Size() > MaxSyncFileBytes {
			return fmt.Errorf("%w: file %s (%d bytes) exceeds limit %d", ErrWorkspaceSyncViolation, rel, info.Size(), MaxSyncFileBytes)
		}
		if totalBytes > MaxSyncTotalBytes {
			return fmt.Errorf("%w: total synced size %d exceeds limit %d", ErrWorkspaceSyncViolation, totalBytes, MaxSyncTotalBytes)
		}

		target := filepath.Join(worktreeRoot, rel)
		if dstInfo, statErr := os.Lstat(target); statErr == nil && dstInfo.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: destination file is a symlink (%s)", ErrWorkspaceSyncViolation, rel)
		}
		if err := copyRegularFileSafe(path, target, info.Mode().Perm()); err != nil {
			return err
		}
		presentFiles[rel] = struct{}{}
		return nil
	})
	if err != nil {
		return err
	}

	// Propaga exclusões de arquivos regulares feitas no exportDir para a worktree
	// (protegendo .git), garantindo que o validator detecte eventual remoção de testes.
	return filepath.WalkDir(worktreeRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(worktreeRoot, path)
		if err != nil || rel == "." {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if _, exists := presentFiles[rel]; !exists {
			if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
				return rmErr
			}
		}
		return nil
	})
}

func validateRelativeSyncPath(rel string) error {
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) || filepath.IsAbs(clean) {
		return fmt.Errorf("%w: path traversal rejected (%q)", ErrWorkspaceSyncViolation, rel)
	}
	return nil
}

func copyRegularFileSafe(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}
