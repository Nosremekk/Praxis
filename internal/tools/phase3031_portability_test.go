package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/isolation"
)

func TestPhase3031_TrustedToolchainSymlinksWorkspaceSubstitutionAndGOMAXPROCS(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "workspace")
	binDir := filepath.Join(base, "opt-praxis-bin")
	tcRoot := filepath.Join(base, "opt-praxis-toolchains", "go1.26.11")
	tcBin := filepath.Join(tcRoot, "bin")
	untrustedDir := filepath.Join(base, "untrusted")
	for _, d := range []string{workDir, binDir, tcBin, untrustedDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	// 2 & 3. Toolchain instalado fora de /usr + symlink confiável apontando para toolchain confiável.
	fakeGoTarget := filepath.Join(tcBin, "go")
	if err := os.WriteFile(fakeGoTarget, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatalf("write fake go: %v", err)
	}
	trustedLink := filepath.Join(binDir, "go")
	if err := os.Symlink(fakeGoTarget, trustedLink); err != nil {
		t.Fatalf("symlink trusted go: %v", err)
	}

	resolved, canon, err := resolveTrustedExecutableWithPolicy("go", workDir, nil, []string{binDir}, []string{tcRoot})
	if err != nil {
		t.Fatalf("expected trusted symlink outside /usr to succeed, got err=%v", err)
	}
	if resolved != trustedLink || canon != fakeGoTarget {
		t.Fatalf("unexpected resolved=%q canon=%q", resolved, canon)
	}

	// 4. Link simbólico em binDir apontando para executável NÃO confiável -> rejeitado fail-closed!
	evilTarget := filepath.Join(untrustedDir, "gofmt")
	_ = os.WriteFile(evilTarget, []byte("#!/bin/sh\necho evil\n"), 0o755)
	_ = os.Symlink(evilTarget, filepath.Join(binDir, "gofmt"))
	if _, _, err := resolveTrustedExecutableWithPolicy("gofmt", workDir, nil, []string{binDir}, []string{tcRoot}); !errors.Is(err, ErrUntrustedExecutable) {
		t.Fatalf("expected ErrUntrustedExecutable for symlink to untrusted target, got %v", err)
	}

	// 5. Tentativa de substituição de go/gofmt pelo workspace -> rejeitada fail-closed!
	wsGo := filepath.Join(workDir, "go")
	_ = os.WriteFile(wsGo, []byte("#!/bin/sh\necho pwned\n"), 0o755)
	_ = os.Remove(trustedLink)
	_ = os.Symlink(wsGo, trustedLink)
	if _, _, err := resolveTrustedExecutableWithPolicy("go", workDir, nil, []string{binDir}, []string{tcRoot}); !errors.Is(err, ErrUntrustedExecutable) {
		t.Fatalf("expected ErrUntrustedExecutable when symlink points into workspace, got %v", err)
	}
	if resolved2, _, err2 := resolveTrustedExecutableWithPolicy("go", workDir, nil, []string{workDir}, []string{workDir}); err2 == nil && resolved2 == wsGo {
		t.Fatalf("workspace binary %q must NEVER be selected even if workDir is passed in search dirs", wsGo)
	}
	wsFake := filepath.Join(workDir, "praxis-untrusted-tool")
	_ = os.WriteFile(wsFake, []byte("#!/bin/sh\necho pwned\n"), 0o755)
	if _, _, err := resolveTrustedExecutableWithPolicy("praxis-untrusted-tool", workDir, nil, []string{workDir}, []string{workDir}); !errors.Is(err, ErrUntrustedExecutable) {
		t.Fatalf("expected ErrUntrustedExecutable when only candidate is inside workspace, got %v", err)
	}

	// 6 & 7. Validação sem rede (--unshare-net) + GOMODCACHE montado estritamente em modo :ro no bwrap.
	modCache := filepath.Join(base, "gomod-ro")
	_ = os.MkdirAll(modCache, 0o555)
	_, bwrapArgs, err := isolation.WrapBwrap("/usr/bin/bwrap", workDir, fakeGoTarget, []string{"test", "./..."}, binDir, tcRoot, modCache)
	if err != nil {
		t.Fatalf("WrapBwrap: %v", err)
	}
	joined := strings.Join(bwrapArgs, " ")
	if !strings.Contains(joined, "--unshare-net") {
		t.Fatalf("bwrap args missing --unshare-net: %s", joined)
	}
	if !strings.Contains(joined, "--ro-bind "+modCache+" "+modCache) {
		t.Fatalf("bwrap args missing read-only GOMODCACHE mount: %s", joined)
	}
	if !strings.Contains(joined, "--ro-bind "+tcRoot+" "+tcRoot) {
		t.Fatalf("bwrap args missing minimal read-only GOROOT mount: %s", joined)
	}

	// 12. Propagação segura dos limites de paralelismo (GOMAXPROCS válido aceito; inválido rejeitado).
	if err := validateSupervisorExtraEnv([]string{"GOMAXPROCS=1"}); err != nil {
		t.Fatalf("expected GOMAXPROCS=1 accepted, got %v", err)
	}
	for _, bad := range []string{"GOMAXPROCS=0", "GOMAXPROCS=-1", "GOMAXPROCS=abc", "GOMAXPROCS="} {
		if err := validateSupervisorExtraEnv([]string{bad}); !errors.Is(err, ErrInvalidCommand) {
			t.Fatalf("expected ErrInvalidCommand for %q, got %v", bad, err)
		}
	}

	// Execução real rápida com GOMAXPROCS=1 via CommandExecutor (LevelProcessGroup).
	exec := NewCommandExecutor([]string{"go"})
	res, err := exec.Run(context.Background(), CommandRequest{
		ToolID:            "go.env.check",
		Executable:        "go",
		Args:              []string{"version"},
		WorkDir:           workDir,
		Timeout:           5 * time.Second,
		RequiredIsolation: isolation.LevelProcessGroup,
		ExtraEnv:          []string{"GOMAXPROCS=1"},
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("expected go version with GOMAXPROCS=1 to succeed, got exit=%d err=%v stderr=%s", res.ExitCode, err, res.Stderr)
	}
}
