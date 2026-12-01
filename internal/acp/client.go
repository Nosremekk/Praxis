package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"syscall"

	"praxis/internal/provider"
)

var (
	ErrUnsupportedProtocolVersion = errors.New("unsupported negotiated ACP protocol version")
)

// ClientInfo identifica o cliente ACP durante o handshake initialize.
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// InitializeParams representa o payload validado experimentalmente do método initialize.
type InitializeParams struct {
	ProtocolVersion int        `json:"protocolVersion"`
	ClientInfo      ClientInfo `json:"clientInfo"`
}

// AgentInfo representa a identificação retornada pelo servidor ACP em initialize.
type AgentInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// AuthMethod representa um método de autenticação anunciado pelo servidor ACP.
type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// InitializeResult modela apenas os campos confirmados experimentalmente do handshake ACP.
// AgentCapabilities permanece em json.RawMessage para não inventar schemas não validados.
type InitializeResult struct {
	ProtocolVersion   int             `json:"protocolVersion"`
	AgentInfo         AgentInfo       `json:"agentInfo"`
	AuthMethods       []AuthMethod    `json:"authMethods,omitempty"`
	AgentCapabilities json.RawMessage `json:"agentCapabilities,omitempty"`
}

// Client encapsula Transport e ciclo de vida opcional de subprocesso ACP local.
type Client struct {
	transport *Transport
	cmd       *exec.Cmd
}

// NewClient cria um cliente sobre um Transport já existente (ideal para testes com pipes).
func NewClient(t *Transport) *Client {
	return &Client{transport: t}
}

// SpawnProcess inicia um servidor ACP local com argumentos validados, ambiente sanitizado
// e grupo de processos isolado (Setpgid), sem executar nenhuma inferência.
func SpawnProcess(ctx context.Context, binPath string, args []string, hostEnv []string, workDir string, opts Options) (*Client, error) {
	if err := provider.ValidateArgs("acp", args); err != nil {
		return nil, err
	}
	safeEnv, _ := provider.BuildSafeEnv(hostEnv, nil)

	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.Dir = workDir
	cmd.Env = safeEnv
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("acp stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("acp stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start acp process: %w", err)
	}

	tr := NewTransport(stdin, stdout, stderr, opts)
	return &Client{transport: tr, cmd: cmd}, nil
}

// Initialize executa exclusivamente o handshake validado (sem sessão ou inferência)
// e verifica se a versão negociada pelo servidor é compatível (1..requested).
func (c *Client) Initialize(ctx context.Context, requestedVersion int, info ClientInfo) (InitializeResult, error) {
	if requestedVersion <= 0 {
		requestedVersion = 1
	}
	raw, err := c.transport.Call(ctx, "initialize", InitializeParams{
		ProtocolVersion: requestedVersion,
		ClientInfo:      info,
	})
	if err != nil {
		return InitializeResult{}, err
	}

	var res InitializeResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return InitializeResult{}, fmt.Errorf("decode initialize result: %w", err)
	}
	if res.ProtocolVersion <= 0 || res.ProtocolVersion > requestedVersion {
		return InitializeResult{}, fmt.Errorf("%w: requested=%d negotiated=%d", ErrUnsupportedProtocolVersion, requestedVersion, res.ProtocolVersion)
	}
	return res, nil
}

// Stderr retorna os logs sanitizáveis capturados separadamente em stderr.
func (c *Client) Stderr() string {
	return c.transport.Stderr()
}

// Close encerra o transporte e garante encerramento do grupo de processos do subprocesso.
func (c *Client) Close() error {
	err := c.transport.Close()
	if c.cmd != nil && c.cmd.Process != nil {
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGTERM)
		_ = c.cmd.Wait()
	}
	return err
}
