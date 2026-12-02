// Package tools implementa o executor determinístico de ferramentas convencionais
// e o catálogo mínimo de ferramentas registradas (Deterministic First).
package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
)

const DefaultMaxOutputBytes = 64 * 1024 // 64 KiB

var (
	ErrExecutableNotAllowed = errors.New("executable not allowed")
	ErrUntrustedExecutable  = errors.New("executable not found in trusted system directories")
	ErrInvalidCommand       = errors.New("invalid command request")
	ErrOutputLimitExceeded  = errors.New("output limit exceeded")
	ErrCommandTimeout       = errors.New("command timed out")
	ErrCommandCanceled      = errors.New("command canceled")

	trustedBinDirs = []string{"/usr/bin", "/bin", "/usr/local/bin"}
)

// CommandRequest descreve uma execução controlada de binário externo sem shell intermediário.
type CommandRequest struct {
	ToolID            string
	Executable        string
	Args              []string
	WorkDir           string
	Timeout           time.Duration
	MaxOutputBytes    int
	EnvAllowlist      []string
	RequiredIsolation isolation.Level
	IsolationProbe    *isolation.ProbeReport // opcional para injeção determinística em testes
	// StdoutSink, quando definido, recebe incrementalmente o fluxo completo de stdout
	// enquanto CommandResult.Stdout mantém apenas uma prévia limitada (MaxOutputBytes).
	StdoutSink io.Writer
	// PythonVenvDir, quando informado pelo supervisor para python3, monta o virtualenv
	// em modo somente leitura (:ro) sob Bubblewrap sem expor o $HOME real.
	PythonVenvDir string
	// ExtraEnv permite ao supervisor injetar variáveis determinísticas adicionais (ex.: PYTHONDONTWRITEBYTECODE=1).
	ExtraEnv []string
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

// allowedSupervisorExtraEnv restringe estritamente quais variáveis extras o supervisor
// pode injetar via CommandRequest.ExtraEnv, impedindo sobrescrita de HOME, PATH,
// PYTHONPATH, PYTHONHOME, LD_PRELOAD, LD_LIBRARY_PATH ou credenciais.
var allowedSupervisorExtraEnv = map[string]bool{
	"PYTHONDONTWRITEBYTECODE": true,
	"PYTHONNOUSERSITE":        true,
	"LC_ALL":                  true,
	"LANG":                    true,
	"TZ":                      true,
}

func validateSupervisorExtraEnv(extra []string) error {
	for _, kv := range extra {
		k, _, ok := strings.Cut(kv, "=")
		key := strings.TrimSpace(k)
		if !ok || key == "" {
			return fmt.Errorf("%w: invalid ExtraEnv entry %q", ErrInvalidCommand, kv)
		}
		if !allowedSupervisorExtraEnv[key] {
			return fmt.Errorf("%w: ExtraEnv key %q is forbidden by supervisor allowlist", ErrInvalidCommand, key)
		}
	}
	return nil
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
	if err := validateSupervisorExtraEnv(req.ExtraEnv); err != nil {
		return res, err
	}

	var resolvedBin string
	if execName == "python3" && strings.TrimSpace(req.PythonVenvDir) != "" {
		venvPy := filepath.Join(filepath.Clean(req.PythonVenvDir), "bin", "python3")
		if st, stErr := os.Stat(venvPy); stErr != nil || st.IsDir() {
			return res, fmt.Errorf("%w: python3 not found in venv %q", ErrInvalidCommand, req.PythonVenvDir)
		}
		resolvedBin = venvPy
	} else {
		var err error
		resolvedBin, err = resolveTrustedExecutable(execName)
		if err != nil {
			return res, err
		}
	}

	// Verifica isolamento exigido antes de iniciar qualquer subprocesso (sem fallback silencioso).
	reqIso := req.RequiredIsolation
	if reqIso == "" {
		reqIso = isolation.LevelProcessGroup
	}
	var probeRep isolation.ProbeReport
	if req.IsolationProbe != nil {
		probeRep = *req.IsolationProbe
	} else if reqIso == isolation.LevelSandbox {
		probeRep = isolation.Probe(ctx)
	} else {
		probeRep = isolation.ProbeReport{SetpgidAvailable: true}
	}
	if err := isolation.Require(probeRep, reqIso); err != nil {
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

	finalBin := resolvedBin
	finalArgs := req.Args
	if reqIso == isolation.LevelSandbox {
		var roBinds []string
		if execName == "go" {
			// Monta exclusivamente GOMODCACHE em modo somente leitura (sem expor $HOME nem rede)
			// e direciona caches graváveis (GOCACHE/HOME/GOPATH) para /tmp efêmero dentro do bwrap.
			if modCache := detectGoModCache(resolvedBin); modCache != "" {
				roBinds = append(roBinds, modCache)
				safeEnv = setEnvVar(safeEnv, "GOMODCACHE", modCache)
			}
			safeEnv = setEnvVar(safeEnv, "HOME", "/tmp/praxis-home")
			safeEnv = setEnvVar(safeEnv, "GOCACHE", "/tmp/praxis-gocache")
			safeEnv = setEnvVar(safeEnv, "GOPATH", "/tmp/praxis-gopath")
			safeEnv = setEnvVar(safeEnv, "GOPROXY", "off")
		} else if execName == "python3" {
			// Isola ambiente Python dentro do bwrap: HOME em /tmp, sem .pyc, sem user site-packages,
			// e virtualenv (quando informado pelo supervisor) montado estritamente em modo :ro.
			safeEnv = setEnvVar(safeEnv, "HOME", "/tmp/praxis-home")
			safeEnv = setEnvVar(safeEnv, "PYTHONDONTWRITEBYTECODE", "1")
			safeEnv = setEnvVar(safeEnv, "PYTHONNOUSERSITE", "1")
			if venv := strings.TrimSpace(req.PythonVenvDir); venv != "" {
				cleanVenv := filepath.Clean(venv)
				roBinds = append(roBinds, cleanVenv)
				safeEnv = setEnvVar(safeEnv, "VIRTUAL_ENV", cleanVenv)
			}
		}
		for _, kv := range req.ExtraEnv {
			if k, v, ok := strings.Cut(kv, "="); ok && strings.TrimSpace(k) != "" {
				safeEnv = setEnvVar(safeEnv, strings.TrimSpace(k), v)
			}
		}
		wrappedBin, wrappedArgs, err := isolation.WrapBwrap(probeRep.BwrapPath, filepath.Clean(req.WorkDir), resolvedBin, req.Args, roBinds...)
		if err != nil {
			return res, err
		}
		finalBin = wrappedBin
		finalArgs = wrappedArgs
	}

	cmd := exec.Command(finalBin, finalArgs...)
	cmd.Dir = filepath.Clean(req.WorkDir)
	cmd.Env = safeEnv
	// Grupo de processos dedicado para encerrar também processos descendentes em timeout/cancelamento.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdoutBuf := &limitedBuffer{max: maxBytes}
	stderrBuf := &limitedBuffer{max: maxBytes}
	if req.StdoutSink != nil {
		cmd.Stdout = io.MultiWriter(req.StdoutSink, stdoutBuf)
	} else {
		cmd.Stdout = stdoutBuf
	}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		return res, fmt.Errorf("start command %q: %w", execName, err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	var runErr error
	select {
	case runErr = <-waitDone:
	case <-execCtx.Done():
		// Encerra todo o grupo de processos (-pgid) para evitar processos descendentes órfãos.
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		runErr = <-waitDone
	}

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
	// Quando há StdoutSink incremental, o truncamento da prévia de stdout é apenas visual
	// e não configura erro de limite; stderr excessivo ou falta de sink continuam falhando.
	if (req.StdoutSink == nil && res.StdoutTruncated) || res.StderrTruncated {
		return res, fmt.Errorf("%w: limit of %d bytes exceeded", ErrOutputLimitExceeded, maxBytes)
	}
	if runErr != nil {
		return res, fmt.Errorf("command %q failed (exit %d): %w", execName, res.ExitCode, runErr)
	}
	return res, nil
}

func detectGoModCache(goBin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, goBin, "env", "GOMODCACHE").Output()
	if err != nil {
		return ""
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return ""
	}
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return dir
	}
	return ""
}

func setEnvVar(env []string, key, val string) []string {
	prefix := key + "="
	for i, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			env[i] = prefix + val
			return env
		}
	}
	return append(env, prefix+val)
}

func resolveTrustedExecutable(name string) (string, error) {
	for _, dir := range trustedBinDirs {
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%w: %q", ErrUntrustedExecutable, name)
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
