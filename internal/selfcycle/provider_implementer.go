package selfcycle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
)

var (
	// ErrAgentConfinementBlocked indica que o confinamento externo obrigatório
	// do agente real não pode ser garantido sem expor HOME, credenciais ou o repositório principal.
	ErrAgentConfinementBlocked = errors.New("agent external confinement blocked fail-closed")
)

// AgentConfinementCheck registra deterministicamente a avaliação de compatibilidade
// entre o confinamento externo (bwrap) e os requisitos do cliente oficial do fornecedor.
type AgentConfinementCheck struct {
	Transport                     provider.TransportKind `json:"transport"`
	BwrapAvailable                bool                   `json:"bwrap_available"`
	ProviderRequiresNetwork       bool                   `json:"provider_requires_network"`
	ProviderRequiresHostAuthState bool                   `json:"provider_requires_host_auth_state"`
	ExternalConfinementGuaranteed bool                   `json:"external_confinement_guaranteed"`
	BlockingReasons               []string               `json:"blocking_reasons,omitempty"`
}

// CheckAgentConfinement avalia se é possível confinar externamente o agente sem expor
// o HOME completo, credenciais privadas, configurações sensíveis ou o repositório principal.
func CheckAgentConfinement(probe isolation.ProbeReport, transport provider.TransportKind) AgentConfinementCheck {
	check := AgentConfinementCheck{
		Transport:      transport,
		BwrapAvailable: probe.BwrapFunctional,
	}

	if transport == provider.TransportSimulated {
		check.ExternalConfinementGuaranteed = true
		return check
	}

	check.ProviderRequiresNetwork = true
	check.ProviderRequiresHostAuthState = true

	if !probe.BwrapFunctional {
		check.BlockingReasons = append(check.BlockingReasons,
			fmt.Sprintf("bwrap externo indisponível no ambiente atual (%s)", probe.BwrapDetail))
	}
	check.BlockingReasons = append(check.BlockingReasons,
		"o perfil bwrap atual do Praxis aplica --unshare-net (sem conectividade HTTPS exigida pelo agy)",
		"o cliente oficial agy 1.5.21 exige leitura/escrita em ~/.gemini/antigravity-cli (installation_id, logs e sessão OAuth), impedindo isolamento completo de credenciais de sessão sem mecanismo dedicado",
		"executar agy fora do bwrap exporia o HOME do usuário e o repositório principal fora da worktree, dependendo apenas do --sandbox interno do fornecedor",
	)
	check.ExternalConfinementGuaranteed = false
	return check
}

// ProviderImplementerConfig configura a ponte entre Project Self e a interface agnóstica provider.Provider.
type ProviderImplementerConfig struct {
	Provider            provider.Provider
	Authority           *provider.FinancialAuthority
	Financial           provider.FinancialStatus
	TaskID              string
	Model               string
	Timeout             time.Duration
	Prompt              string
	IsolationProbe      isolation.ProbeReport
	ConfinementOverride *AgentConfinementCheck // exclusivamente para testes determinísticos com provedor fake
}

// FirstRealContributionAllowedScope define os únicos arquivos autorizados para a primeira tarefa real N2.
var FirstRealContributionAllowedScope = []string{
	"internal/version/version.go",
	"internal/version/version_test.go",
}

// BuildFirstContributionPrompt monta um prompt enxuto e estritamente escopado para a tarefa N2 Info.Short().
func BuildFirstContributionPrompt() string {
	return strings.TrimSpace(`Tarefa N2 supervisionada na worktree isolada do Praxis.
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

// NewProviderImplementer cria um ImplementerFunc para o ciclo Project Self que invoca
// o fornecedor através da interface agnóstica provider.Provider com travas fail-closed
// de confinamento e segurança financeira.
func NewProviderImplementer(cfg ProviderImplementerConfig, outMeta **provider.CLIExecutionMetadata) ImplementerFunc {
	return func(ctx context.Context, worktreeDir string) error {
		if cfg.Provider == nil {
			return fmt.Errorf("provider implementer: provider is nil")
		}
		info := cfg.Provider.Info()

		// 1. Gate de confinamento externo obrigatório (fail-closed).
		check := CheckAgentConfinement(cfg.IsolationProbe, info.Transport)
		if cfg.ConfinementOverride != nil {
			check = *cfg.ConfinementOverride
		}
		if !check.ExternalConfinementGuaranteed {
			return fmt.Errorf("%w: %s", ErrAgentConfinementBlocked, strings.Join(check.BlockingReasons, "; "))
		}

		// 2. Gate financeiro fail-closed obrigatório (HMAC do supervisor).
		if cfg.Authority == nil {
			return &provider.ProviderError{
				Kind:       provider.ErrKindFinancialBlocked,
				ProviderID: info.ID,
				Message:    "provider implementer blocked fail-closed: financial authority is nil",
			}
		}
		if err := cfg.Authority.Verify(info.ID, info.Transport, cfg.Financial, time.Now().UTC()); err != nil {
			return err
		}

		// 3. Execução única supervisionada na worktree isolada (zero retries, zero fallback pago).
		prompt := strings.TrimSpace(cfg.Prompt)
		if prompt == "" {
			prompt = BuildFirstContributionPrompt()
		}
		res, execErr := cfg.Provider.Execute(ctx, provider.ExecutionRequest{
			TaskID:       cfg.TaskID,
			Prompt:       prompt,
			Model:        cfg.Model,
			WorkspaceDir: worktreeDir,
			Timeout:      cfg.Timeout,
			Financial:    cfg.Financial,
		}, nil)

		if outMeta != nil && res.Note != "" {
			var meta provider.CLIExecutionMetadata
			if json.Unmarshal([]byte(res.Note), &meta) == nil {
				*outMeta = &meta
			}
		}

		if execErr != nil {
			return execErr
		}
		return nil
	}
}
