// Package isolation investiga e aplica mecanismos reais de isolamento de processos
// no Linux (grupos de processos, namespaces/Bubblewrap, systemd/cgroups), bloqueando
// execuções quando o confinamento exigido não estiver comprovadamente disponível.
package isolation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Level especifica o grau mínimo de isolamento exigido para uma execução.
type Level string

const (
	// LevelProcessGroup aplica Setpgid + kill de grupo de processos.
	// Atenção: NÃO isola acesso a arquivos nem rede.
	LevelProcessGroup Level = "process_group"

	// LevelSandbox exige confinamento real de filesystem e rede via Bubblewrap (bwrap).
	// Quando indisponível no host/ambiente, a execução é bloqueada sem fallback silencioso.
	LevelSandbox Level = "sandbox"
)

var (
	ErrIsolationUnavailable = errors.New("required process isolation is unavailable or unverified")
)

// ProbeReport descreve os mecanismos efetivamente verificados no host Linux atual.
type ProbeReport struct {
	SetpgidAvailable      bool   `json:"setpgid_available"`
	BwrapPath             string `json:"bwrap_path,omitempty"`
	BwrapFunctional       bool   `json:"bwrap_functional"`
	BwrapDetail           string `json:"bwrap_detail"`
	UnsharePath           string `json:"unshare_path,omitempty"`
	UnshareUserFunctional bool   `json:"unshare_user_functional"`
	UnshareDetail         string `json:"unshare_detail"`
	SystemdRunPath        string `json:"systemd_run_path,omitempty"`
	SystemdUserFunctional bool   `json:"systemd_user_functional"`
	SystemdDetail         string `json:"systemd_detail"`
	PrlimitPath           string `json:"prlimit_path,omitempty"`
}

// Probe testa de forma não destrutiva e determinística quais mecanismos de isolamento
// estão realmente operacionais no ambiente Linux atual.
func Probe(ctx context.Context) ProbeReport {
	rep := ProbeReport{
		SetpgidAvailable: true,
	}

	if p, err := exec.LookPath("prlimit"); err == nil {
		rep.PrlimitPath = p
	}

	if p, err := exec.LookPath("bwrap"); err == nil {
		rep.BwrapPath = p
		ok, detail := testBwrap(ctx, p)
		rep.BwrapFunctional = ok
		rep.BwrapDetail = detail
	} else {
		rep.BwrapDetail = "bwrap binary not found in PATH"
	}

	if p, err := exec.LookPath("unshare"); err == nil {
		rep.UnsharePath = p
		ok, detail := testQuickCommand(ctx, p, "--user", "/bin/true")
		rep.UnshareUserFunctional = ok
		rep.UnshareDetail = detail
	} else {
		rep.UnshareDetail = "unshare binary not found in PATH"
	}

	if p, err := exec.LookPath("systemd-run"); err == nil {
		rep.SystemdRunPath = p
		ok, detail := testQuickCommand(ctx, p, "--user", "--scope", "--quiet", "/bin/true")
		rep.SystemdUserFunctional = ok
		rep.SystemdDetail = detail
	} else {
		rep.SystemdDetail = "systemd-run binary not found in PATH"
	}

	return rep
}

// Require valida se o nível exigido está comprovadamente disponível, sem fallback silencioso.
func Require(rep ProbeReport, required Level) error {
	switch required {
	case "", LevelProcessGroup:
		if !rep.SetpgidAvailable {
			return fmt.Errorf("%w: process group isolation unavailable", ErrIsolationUnavailable)
		}
		return nil
	case LevelSandbox:
		if !rep.BwrapFunctional {
			return fmt.Errorf("%w: sandbox isolation (bwrap) unavailable: %s", ErrIsolationUnavailable, rep.BwrapDetail)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown isolation level %q", ErrIsolationUnavailable, required)
	}
}

// WrapBwrap constrói a linha de comando confinada com Bubblewrap (mounts ro do sistema,
// bind restrito ao workDir, rede isolada --unshare-net e encerramento com pai).
// Diretórios adicionais em roBinds são montados estritamente em modo somente leitura (--ro-bind).
func WrapBwrap(bwrapPath, workDir, executable string, args []string, roBinds ...string) (string, []string, error) {
	if strings.TrimSpace(bwrapPath) == "" {
		return "", nil, fmt.Errorf("%w: empty bwrap path", ErrIsolationUnavailable)
	}
	bwrapArgs := []string{
		"--die-with-parent",
		"--new-session",
		"--unshare-net",
		"--tmpfs", "/tmp",
		"--proc", "/proc",
		"--dev", "/dev",
	}
	for _, sysDir := range []string{"/usr", "/bin", "/lib", "/lib64", "/etc/alternatives"} {
		if _, err := os.Stat(sysDir); err == nil {
			bwrapArgs = append(bwrapArgs, "--ro-bind", sysDir, sysDir)
		}
	}
	for _, ro := range roBinds {
		clean := strings.TrimSpace(ro)
		if clean == "" {
			continue
		}
		if _, err := os.Stat(clean); err == nil {
			bwrapArgs = append(bwrapArgs, "--ro-bind", clean, clean)
		}
	}
	bwrapArgs = append(bwrapArgs,
		"--bind", workDir, workDir,
		"--chdir", workDir,
		"--",
		executable,
	)
	bwrapArgs = append(bwrapArgs, args...)
	return bwrapPath, bwrapArgs, nil
}

func testBwrap(ctx context.Context, bwrapPath string) (bool, string) {
	tmpDir, err := os.MkdirTemp("", "praxis-bwrap-probe-*")
	if err != nil {
		return false, err.Error()
	}
	defer os.RemoveAll(tmpDir)

	bin, args, err := WrapBwrap(bwrapPath, tmpDir, "/bin/true", nil)
	if err != nil {
		return false, err.Error()
	}
	return testQuickCommand(ctx, bin, args...)
}

func testQuickCommand(ctx context.Context, bin string, args ...string) (bool, string) {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cctx, bin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return false, msg
	}
	return true, "verified functional"
}
