package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
	"praxis/internal/task"
)

func TestHashSHA256AndPathTraversalBlocked(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	content := []byte("praxis deterministic fixture\n")
	if err := os.WriteFile(filepath.Join(dir, "sample.txt"), content, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	reg := NewDefaultRegistry()
	out, err := reg.Execute(context.Background(), "hash.sha256", task.AuthLevelObserve, dir, 5*time.Second, map[string]any{
		"path": "sample.txt",
	})
	if err != nil {
		t.Fatalf("hash.sha256 failed: %v", err)
	}

	want := sha256.Sum256(content)
	if out.Stdout != hex.EncodeToString(want[:]) {
		t.Fatalf("hash mismatch: got %q, want %q", out.Stdout, hex.EncodeToString(want[:]))
	}

	// Adversarial: path traversal fora do workspace deve falhar.
	if _, err := reg.Execute(context.Background(), "hash.sha256", task.AuthLevelObserve, dir, 5*time.Second, map[string]any{
		"path": "../outside.txt",
	}); !errors.Is(err, ErrPathOutOfScope) {
		t.Fatalf("expected ErrPathOutOfScope, got %v", err)
	}
}

func TestGitInspectOnDisposableRepo(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}

	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@praxis.local")
	runGit("config", "user.name", "Praxis Test")
	if err := os.WriteFile(filepath.Join(dir, "README.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	runGit("add", "README.txt")
	runGit("commit", "-m", "initial fixture commit")

	reg := NewDefaultRegistry()
	out, err := reg.Execute(context.Background(), "git.inspect", task.AuthLevelObserve, dir, 10*time.Second, nil)
	if err != nil {
		t.Fatalf("git.inspect failed: %v", err)
	}
	if out.Data["branch"] != "main" {
		t.Fatalf("expected branch main, got %v", out.Data["branch"])
	}
	if strings.TrimSpace(out.Data["head"].(string)) == "" {
		t.Fatal("expected non-empty head commit hash")
	}
}

func TestGoTestAndExecMeasureOnDisposableFixture(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module fixture\n\ngo 1.22\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	testSrc := "package fixture\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n"
	if err := os.WriteFile(filepath.Join(dir, "fixture_test.go"), []byte(testSrc), 0o600); err != nil {
		t.Fatalf("write test: %v", err)
	}

	reg := NewDefaultRegistry()

	// Nível Observe (N0) não pode executar go.test (exige N2).
	if _, err := reg.Execute(context.Background(), "go.test", task.AuthLevelObserve, dir, 15*time.Second, nil); !errors.Is(err, ErrToolUnauthorized) {
		t.Fatalf("expected ErrToolUnauthorized for N0 on go.test, got %v", err)
	}

	out, err := reg.Execute(context.Background(), "go.test", task.AuthLevelDevLocal, dir, 30*time.Second, nil)
	if err != nil {
		t.Fatalf("go.test failed: %v (stderr: %s)", err, out.Stderr)
	}
	if out.ExitCode != 0 {
		t.Fatalf("expected exit 0, got %d", out.ExitCode)
	}

	meas, err := reg.Execute(context.Background(), "exec.measure", task.AuthLevelObserve, dir, 5*time.Second, map[string]any{
		"label":        "fixture-run",
		"durations_ms": []int64{10, 25},
		"exit_codes":   []int{0, 1},
	})
	if err != nil {
		t.Fatalf("exec.measure failed: %v", err)
	}
	if meas.Data["succeeded"] != 1 || meas.Data["failed"] != 1 || meas.Data["total_duration_ms"] != int64(35) {
		t.Fatalf("unexpected measurement data: %+v", meas.Data)
	}
}

func TestCommandExecutorAdversarialGuards(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	execu := NewCommandExecutor([]string{"go", "bash", "/bin/sh"})

	// Shells e executáveis não permitidos devem ser rejeitados.
	for _, badBin := range []string{"bash", "sh", "/bin/sh", "rm", "curl"} {
		_, err := execu.Run(context.Background(), CommandRequest{
			ToolID:     "test",
			Executable: badBin,
			WorkDir:    dir,
			Timeout:    2 * time.Second,
		})
		if !errors.Is(err, ErrExecutableNotAllowed) {
			t.Errorf("executable %q: expected ErrExecutableNotAllowed, got %v", badBin, err)
		}
	}

	// Argumentos proibidos devem ser rejeitados.
	_, err := execu.Run(context.Background(), CommandRequest{
		ToolID:     "test",
		Executable: "go",
		Args:       []string{"version", "--dangerously-skip-permissions"},
		WorkDir:    dir,
		Timeout:    2 * time.Second,
	})
	if provider.KindOf(err) != provider.ErrKindForbiddenArg {
		t.Fatalf("expected ErrKindForbiddenArg, got %v", err)
	}

	// Saída excessiva deve disparar ErrOutputLimitExceeded.
	res, err := execu.Run(context.Background(), CommandRequest{
		ToolID:         "test-limit",
		Executable:     "go",
		Args:           []string{"env"},
		WorkDir:        dir,
		Timeout:        5 * time.Second,
		MaxOutputBytes: 16,
	})
	if !errors.Is(err, ErrOutputLimitExceeded) {
		t.Fatalf("expected ErrOutputLimitExceeded, got %v (stdout=%q)", err, res.Stdout)
	}
	if !res.StdoutTruncated || len(res.Stdout) != 16 {
		t.Fatalf("expected truncated stdout of length 16, got truncated=%v len=%d", res.StdoutTruncated, len(res.Stdout))
	}

	// Ferramenta não registrada no catálogo.
	reg := NewDefaultRegistry()
	if _, err := reg.Execute(context.Background(), "unregistered.tool", task.AuthLevelDeploy, dir, 2*time.Second, nil); !errors.Is(err, ErrToolNotRegistered) {
		t.Fatalf("expected ErrToolNotRegistered, got %v", err)
	}

	// Adversarial: isolamento sandbox exigido mas indisponível deve bloquear SEM fallback silencioso.
	unavailProbe := isolation.ProbeReport{SetpgidAvailable: true, BwrapFunctional: false, BwrapDetail: "simulated unavailable"}
	_, err = execu.Run(context.Background(), CommandRequest{
		ToolID:            "test-iso",
		Executable:        "go",
		Args:              []string{"version"},
		WorkDir:           dir,
		Timeout:           2 * time.Second,
		RequiredIsolation: isolation.LevelSandbox,
		IsolationProbe:    &unavailProbe,
	})
	if !errors.Is(err, isolation.ErrIsolationUnavailable) {
		t.Fatalf("expected ErrIsolationUnavailable without silent fallback, got %v", err)
	}

	// Adversarial: executável substituído em diretório local/PATH malicioso não é resolvido fora dos diretórios confiáveis.
	fakeBinDir := t.TempDir()
	fakeExec := filepath.Join(fakeBinDir, "praxis-fake-tool")
	if err := os.WriteFile(fakeExec, []byte("#!/bin/sh\necho PWNED\n"), 0o700); err != nil {
		t.Fatalf("write fake exec: %v", err)
	}
	execWithFake := NewCommandExecutor([]string{"praxis-fake-tool"})
	execWithFake.hostEnv = func() []string { return []string{"PATH=" + fakeBinDir + ":/usr/bin"} }
	if _, err := execWithFake.Run(context.Background(), CommandRequest{
		ToolID:     "test-replaced",
		Executable: "praxis-fake-tool",
		WorkDir:    dir,
		Timeout:    2 * time.Second,
	}); !errors.Is(err, ErrUntrustedExecutable) {
		t.Fatalf("expected ErrUntrustedExecutable for shadowed binary in untrusted PATH, got %v", err)
	}

	// Adversarial: processo com timeout encerra grupo de processos descendentes (sleep).
	execSleep := NewCommandExecutor([]string{"sleep"})
	_, err = execSleep.Run(context.Background(), CommandRequest{
		ToolID:     "test-pgid",
		Executable: "sleep",
		Args:       []string{"5"},
		WorkDir:    dir,
		Timeout:    80 * time.Millisecond,
	})
	if !errors.Is(err, ErrCommandTimeout) {
		t.Fatalf("expected ErrCommandTimeout for hanging process group, got %v", err)
	}
}

func TestCommandExecutorRejectsForbiddenExtraEnv(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	execu := NewCommandExecutor([]string{"true"})
	for _, forbidden := range []string{
		"HOME=/evil",
		"PATH=/evil/bin",
		"PYTHONPATH=/evil",
		"PYTHONHOME=/evil",
		"LD_PRELOAD=/evil.so",
		"LD_LIBRARY_PATH=/evil",
		"GEMINI_API_KEY=secret",
	} {
		_, err := execu.Run(context.Background(), CommandRequest{
			ToolID:     "test-extra-env",
			Executable: "true",
			WorkDir:    dir,
			Timeout:    2 * time.Second,
			ExtraEnv:   []string{forbidden},
		})
		if !errors.Is(err, ErrInvalidCommand) {
			t.Fatalf("expected ErrInvalidCommand for forbidden ExtraEnv %q, got %v", forbidden, err)
		}
	}
}
