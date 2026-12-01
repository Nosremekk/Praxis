// Package tools implementa o executor determinístico de ferramentas convencionais
// e o catálogo mínimo de ferramentas registradas (Deterministic First).
package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/provider"
)

const DefaultMaxOutputBytes = 64 * 1024 // 64 KiB

var (
	ErrExecutableNotAllowed = errors.New("executable not allowed")
	ErrInvalidCommand       = errors.New("invalid command request")
	ErrOutputLimitExceeded  = errors.New("output limit exceeded")
	ErrCommandTimeout       = errors.New("command timed out")
	ErrCommandCanceled      = errors.New("command canceled")
)

// CommandRequest descreve uma execução controlada de binário externo sem shell intermediário.
type CommandRequest struct {
	ToolID         string
	Executable     string
	Args           []string
	WorkDir        string
	Timeout        time.Duration
	MaxOutputBytes int
	EnvAllowlist   []string
}

// CommandResult registra a saída separada, código de saída e duração real da execução.
type CommandResult struct {
	ToolID          string
	Executable      string
	Args            []string
	ExitCode        int
	Stdout          string
	Stderr          string
	StdoutTruncated bool
	StderrTruncated bool
	Duration        time.Duration
}

// CommandExecutor executa somente binários explicitamente permitidos usando os/exec.
//
// Ressalva de segurança: allowlist de executáveis reduz superfície de erro, mas NÃO
// substitui isolamento real de sistema operacional/sandbox (planejado para a Fase 1.3).
type CommandExecutor struct {
	allowedExecutables map[string]struct{}
	hostEnv            func() []string
}

// NewCommandExecutor cria um executor restrito à lista de nomes-base de executáveis permitidos.
func NewCommandExecutor(allowed []string) *CommandExecutor {
	set := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		n := strings.TrimSpace(name)
		if n == "" || strings.ContainsAny(n, `/\`) || isShellName(n) {
			continue
		}
		set[n] = struct{}{}
	}
	return &CommandExecutor{
		allowedExecutables: set,
		hostEnv:            os.Environ,
	}
}

// Run executa o comando determinístico respeitando context, timeout, limite de saída e env sanitizado.
func (e *CommandExecutor) Run(ctx context.Context, req CommandRequest) (CommandResult, error) {
	start := time.Now()
	res := CommandResult{
		ToolID:     req.ToolID,
		Executable: req.Executable,
		Args:       append([]string(nil), req.Args...),
		ExitCode:   -1,
	}

	if err := ctx.Err(); err != nil {
		return res, mapCtxErr(err)
	}
	if req.Timeout <= 0 {
		return res, fmt.Errorf("%w: timeout must be > 0", ErrInvalidCommand)
	}
	if strings.TrimSpace(req.WorkDir) == "" {
		return res, fmt.Errorf("%w: work_dir is required", ErrInvalidCommand)
	}
	info, err := os.Stat(req.WorkDir)
	if err != nil || !info.IsDir() {
		return res, fmt.Errorf("%w: work_dir %q is not an accessible directory", ErrInvalidCommand, req.WorkDir)
	}

	execName := strings.TrimSpace(req.Executable)
	if execName == "" || strings.ContainsAny(execName, `/\`) || isShellName(execName) {
		return res, fmt.Errorf("%w: %q", ErrExecutableNotAllowed, req.Executable)
	}
	if _, ok := e.allowedExecutables[execName]; !ok {
		return res, fmt.Errorf("%w: %q is not in executor allowlist", ErrExecutableNotAllowed, execName)
	}

	if err := provider.ValidateArgs(req.ToolID, req.Args); err != nil {
		return res, err
	}

	maxBytes := req.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOutputBytes
	}

	allowlist := req.EnvAllowlist
	if len(allowlist) == 0 {
		allowlist = append(append([]string(nil), provider.DefaultEnvAllowlist...), "GOCACHE", "GOMODCACHE", "GOPATH", "GOTOOLCHAIN")
	}
	safeEnv, _ := provider.BuildSafeEnv(e.hostEnv(), allowlist)

	execCtx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()

	cmd := exec.CommandContext(execCtx, execName, req.Args...)
	cmd.Dir = filepath.Clean(req.WorkDir)
	cmd.Env = safeEnv

	stdoutBuf := &limitedBuffer{max: maxBytes}
	stderrBuf := &limitedBuffer{max: maxBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	runErr := cmd.Run()
	res.Duration = time.Since(start)
	res.Stdout = stdoutBuf.String()
	res.Stderr = stderrBuf.String()
	res.StdoutTruncated = stdoutBuf.truncated
	res.StderrTruncated = stderrBuf.truncated

	if runErr == nil {
		res.ExitCode = 0
	} else {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		}
	}

	if execCtx.Err() != nil {
		return res, mapCtxErr(execCtx.Err())
	}
	if res.StdoutTruncated || res.StderrTruncated {
		return res, fmt.Errorf("%w: limit of %d bytes exceeded", ErrOutputLimitExceeded, maxBytes)
	}
	if runErr != nil {
		return res, fmt.Errorf("command %q failed (exit %d): %w", execName, res.ExitCode, runErr)
	}
	return res, nil
}

func isShellName(name string) bool {
	switch strings.ToLower(filepath.Base(name)) {
	case "sh", "bash", "zsh", "dash", "fish", "ksh", "csh", "cmd", "powershell", "pwsh":
		return true
	default:
		return false
	}
}

func mapCtxErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %v", ErrCommandTimeout, err)
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%w: %v", ErrCommandCanceled, err)
	}
	return err
}

// limitedBuffer acumula no máximo max bytes e descarta o excedente marcando truncated=true.
type limitedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	total := len(p)
	remaining := l.max - l.buf.Len()
	if remaining <= 0 {
		l.truncated = true
		return total, nil
	}
	if len(p) > remaining {
		_, _ = l.buf.Write(p[:remaining])
		l.truncated = true
		return total, nil
	}
	_, _ = l.buf.Write(p)
	return total, nil
}

func (l *limitedBuffer) String() string {
	return l.buf.String()
}
