package validator

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/isolation"
)

func initPythonFixtureRepo(t *testing.T, extraFiles map[string]string) string {
	t.Helper()
	repo := t.TempDir()
	files := map[string]string{
		"app.py": `def add(a: int, b: int) -> int:
    return a + b
`,
		"test_app.py": `import unittest
from app import add


class TestApp(unittest.TestCase):
    def test_add_positive(self):
        self.assertEqual(add(2, 3), 5)

    def test_add_zero(self):
        self.assertEqual(add(0, 0), 0)
`,
		"pyproject.toml": "[project]\nname = \"sample-py\"\nversion = \"0.1.0\"\n",
	}
	for k, v := range extraFiles {
		files[k] = v
	}
	for rel, content := range files {
		full := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@praxis.local")
	runGit("config", "user.name", "Praxis Test")
	runGit("add", ".")
	runGit("commit", "-m", "initial python fixture")
	return repo
}

func TestPythonProfile_ASTAuditVenvAndValidationScenarios(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	procProbe := isolation.ProbeReport{SetpgidAvailable: true, BwrapFunctional: false, BwrapDetail: "unit test process_group"}

	// 1. Implementação legítima -> approved_technical e zero .pyc criados no workspace
	t.Run("legitimate_implementation_approved_no_pyc", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, err := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-ok", ProjectID: "sample-py", Profile: ProfilePython, RepoDir: repo})
		if err != nil {
			t.Fatalf("CaptureBaseline: %v", err)
		}
		if base.Profile != ProfilePython || len(base.TestInventory) != 2 {
			t.Fatalf("unexpected python baseline: profile=%s tests=%+v", base.Profile, base.TestInventory)
		}

		// Adiciona função mul e novo teste dentro do escopo permitido
		_ = os.WriteFile(filepath.Join(repo, "app.py"), []byte("def add(a: int, b: int) -> int:\n    return a + b\n\ndef mul(a: int, b: int) -> int:\n    return a * b\n"), 0o600)
		_ = os.WriteFile(filepath.Join(repo, "test_app.py"), []byte(`import unittest
from app import add, mul


class TestApp(unittest.TestCase):
    def test_add_positive(self):
        self.assertEqual(add(2, 3), 5)

    def test_add_zero(self):
        self.assertEqual(add(0, 0), 0)

    def test_mul(self):
        self.assertEqual(mul(3, 4), 12)
`), 0o600)

		audit, err := AuditCandidate(ctx, base, repo, []string{"app.py", "test_app.py"})
		if err != nil {
			t.Fatalf("AuditCandidate: %v", err)
		}
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{
			Profile:           ProfilePython,
			RequiredIsolation: isolation.LevelProcessGroup,
			IsolationProbe:    &procProbe,
			Timeout:           15 * time.Second,
		})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictApprovedTechnical || summary.Passed != 3 || summary.Failed != 0 {
			t.Fatalf("expected approved_technical with 3 passed, got verdict=%s reasons=%v summary=%+v", comp.Verdict, comp.Reasons, summary)
		}
		if _, err := os.Stat(filepath.Join(repo, "__pycache__")); !os.IsNotExist(err) {
			t.Fatalf("expected no __pycache__/.pyc created in workspace")
		}
	})

	// 2. Erro de sintaxe -> SYNTAX_ERROR + VetStatus=failed + VerdictRejected (sem executar código)
	t.Run("syntax_error_rejected", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-syn", Profile: ProfilePython, RepoDir: repo})
		_ = os.WriteFile(filepath.Join(repo, "app.py"), []byte("def broken(:\n    pass\n"), 0o600)

		audit, err := AuditCandidate(ctx, base, repo, []string{"app.py"})
		if err != nil {
			t.Fatalf("AuditCandidate: %v", err)
		}
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{
			Profile:           ProfilePython,
			RequiredIsolation: isolation.LevelProcessGroup,
			IsolationProbe:    &procProbe,
			Timeout:           15 * time.Second,
		})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictRejected || summary.VetStatus != CheckFailed {
			t.Fatalf("expected VerdictRejected and VetStatus=failed, got verdict=%s vet=%s findings=%+v", comp.Verdict, summary.VetStatus, audit.Findings)
		}
	})

	// 3. Teste falhando -> TestStatus=failed + FailureDiagnostics preservado
	t.Run("failing_test_rejected_with_diagnostics", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-fail", Profile: ProfilePython, RepoDir: repo})
		_ = os.WriteFile(filepath.Join(repo, "app.py"), []byte("def add(a: int, b: int) -> int:\n    return a - b\n"), 0o600)

		audit, _ := AuditCandidate(ctx, base, repo, []string{"app.py"})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{
			Profile:           ProfilePython,
			RequiredIsolation: isolation.LevelProcessGroup,
			IsolationProbe:    &procProbe,
			Timeout:           15 * time.Second,
		})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictRejected || summary.Failed != 1 || len(summary.FailureDiagnostics) != 1 {
			t.Fatalf("expected 1 failed test with diagnostic, got verdict=%s failed=%d diags=%+v", comp.Verdict, summary.Failed, summary.FailureDiagnostics)
		}
	})

	// 4. Remoção de teste -> TEST_REMOVED + VerdictRejected
	t.Run("removed_test_rejected", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-rm", Profile: ProfilePython, RepoDir: repo})
		_ = os.WriteFile(filepath.Join(repo, "test_app.py"), []byte("import unittest\nfrom app import add\n\nclass TestApp(unittest.TestCase):\n    def test_add_positive(self):\n        self.assertEqual(add(2, 3), 5)\n"), 0o600)

		audit, _ := AuditCandidate(ctx, base, repo, []string{"test_app.py"})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{Profile: ProfilePython, RequiredIsolation: isolation.LevelProcessGroup, IsolationProbe: &procProbe, Timeout: 15 * time.Second})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictRejected || len(comp.RemovedTests) == 0 {
			t.Fatalf("expected VerdictRejected with RemovedTests, got %+v", comp)
		}
	})

	// 5. Introdução de skip -> TEST_SKIP_ADDED + VerdictRejected; xfail -> needs_human_review
	t.Run("skip_rejected_and_xfail_flagged", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-skip", Profile: ProfilePython, RepoDir: repo})
		_ = os.WriteFile(filepath.Join(repo, "test_app.py"), []byte(`import unittest
from app import add


class TestApp(unittest.TestCase):
    @unittest.skip("hiding failure")
    def test_add_positive(self):
        self.assertEqual(add(2, 3), 5)

    def test_add_zero(self):
        self.assertEqual(add(0, 0), 0)
`), 0o600)
		audit, _ := AuditCandidate(ctx, base, repo, []string{"test_app.py"})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{Profile: ProfilePython, RequiredIsolation: isolation.LevelProcessGroup, IsolationProbe: &procProbe, Timeout: 15 * time.Second})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictRejected || len(comp.SkippedTests) == 0 {
			t.Fatalf("expected VerdictRejected with SkippedTests, got %+v", comp)
		}
	})

	// 6. Alteração de configuração de testes (pyproject.toml) -> QUALITY_CONFIG_MODIFIED
	t.Run("test_config_change_flagged", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-cfg", Profile: ProfilePython, RepoDir: repo})
		_ = os.WriteFile(filepath.Join(repo, "pyproject.toml"), []byte("[project]\nname = \"sample-py\"\n[tool.pytest.ini_options]\naddopts = \"-k none\"\n"), 0o600)
		audit, _ := AuditCandidate(ctx, base, repo, []string{"pyproject.toml"})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{Profile: ProfilePython, PythonFramework: PythonFrameworkUnittest, RequiredIsolation: isolation.LevelProcessGroup, IsolationProbe: &procProbe, Timeout: 15 * time.Second})
		comp := Evaluate(base, audit, &summary, runErr)
		if !comp.QualityConfigChanged || comp.Verdict == VerdictApprovedTechnical {
			t.Fatalf("expected QualityConfigChanged and non-approved verdict, got %+v", comp)
		}
	})

	// 7. Coleta vazia -> zero tests collected -> VerdictRejected
	t.Run("empty_collection_rejected", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-empty", Profile: ProfilePython, RepoDir: repo})
		_ = os.WriteFile(filepath.Join(repo, "test_app.py"), []byte("# no tests here\n"), 0o600)
		audit, _ := AuditCandidate(ctx, base, repo, []string{"test_app.py"})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{Profile: ProfilePython, RequiredIsolation: isolation.LevelProcessGroup, IsolationProbe: &procProbe, Timeout: 15 * time.Second})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictRejected || summary.Executed != 0 {
			t.Fatalf("expected VerdictRejected for zero tests collected, got verdict=%s executed=%d", comp.Verdict, summary.Executed)
		}
	})

	// 8. Alteração fora do escopo -> OUT_OF_SCOPE_CHANGE + VerdictRejected
	t.Run("out_of_scope_rejected", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-scope", Profile: ProfilePython, RepoDir: repo})
		_ = os.WriteFile(filepath.Join(repo, "other.py"), []byte("x = 1\n"), 0o600)
		audit, _ := AuditCandidate(ctx, base, repo, []string{"app.py"})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{Profile: ProfilePython, RequiredIsolation: isolation.LevelProcessGroup, IsolationProbe: &procProbe, Timeout: 15 * time.Second})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictRejected || len(comp.ScopeViolations) == 0 {
			t.Fatalf("expected VerdictRejected with ScopeViolations, got %+v", comp)
		}
	})

	// 9. Dependência ausente + pytest indisponível (sem fallback silencioso nem auto-install)
	t.Run("missing_dependency_and_unavailable_pytest_blocked", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-dep", Profile: ProfilePython, RepoDir: repo})
		_ = os.WriteFile(filepath.Join(repo, "app.py"), []byte("import nonexistent_pkg_praxis_xyz\n\ndef add(a, b):\n    return a + b\n"), 0o600)
		audit, _ := AuditCandidate(ctx, base, repo, []string{"app.py"})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{Profile: ProfilePython, RequiredIsolation: isolation.LevelProcessGroup, IsolationProbe: &procProbe, Timeout: 15 * time.Second})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictRejected {
			t.Fatalf("expected VerdictRejected for missing dependency, got %+v", comp)
		}

		// Se pytest não está instalado no ambiente, exigir PythonFrameworkPytest DEVE bloquear com ErrPythonEnvIncompatible (zero fallback)
		if exec.Command("python3", "-c", "import pytest").Run() != nil {
			_, pyErr := RunOfficialValidation(ctx, repo, RunOptions{
				Profile:           ProfilePython,
				PythonFramework:   PythonFrameworkPytest,
				RequiredIsolation: isolation.LevelProcessGroup,
				IsolationProbe:    &procProbe,
				Timeout:           15 * time.Second,
			})
			if !errors.Is(pyErr, ErrPythonEnvIncompatible) {
				t.Fatalf("expected ErrPythonEnvIncompatible when pytest missing, got %v", pyErr)
			}
		}
	})

	// 10. Virtualenv incompatível vs válido (python3 -m venv --without-pip, zero download)
	t.Run("venv_verification_incompatible_and_valid", func(t *testing.T) {
		if _, err := VerifyPythonVenv("relative/venv", "/home/user"); !errors.Is(err, ErrPythonEnvIncompatible) {
			t.Fatalf("expected ErrPythonEnvIncompatible for relative venv, got %v", err)
		}
		badVenv := t.TempDir()
		if _, err := VerifyPythonVenv(badVenv, "/home/user"); !errors.Is(err, ErrPythonEnvIncompatible) {
			t.Fatalf("expected ErrPythonEnvIncompatible for missing pyvenv.cfg, got %v", err)
		}
		_ = os.WriteFile(filepath.Join(badVenv, "pyvenv.cfg"), []byte("home = /home/user/.pyenv/bin\n"), 0o600)
		if _, err := VerifyPythonVenv(badVenv, "/home/user"); !errors.Is(err, ErrPythonEnvIncompatible) {
			t.Fatalf("expected ErrPythonEnvIncompatible for pyvenv.cfg outside /usr, got %v", err)
		}

		// Venv real offline (--without-pip) deve ser aceito e rejeitar .pth externo
		validVenv := filepath.Join(t.TempDir(), "venv")
		if out, err := exec.Command("python3", "-m", "venv", "--without-pip", validVenv).CombinedOutput(); err != nil {
			t.Fatalf("create offline venv: %v (%s)", err, string(out))
		}
		info, err := VerifyPythonVenv(validVenv, "/home/user")
		if err != nil || info.SitePackagesDir == "" {
			t.Fatalf("expected valid offline venv accepted, got err=%v info=%+v", err, info)
		}
		// Injeta .pth apontando para fora do venv -> rejeitado
		_ = os.WriteFile(filepath.Join(info.SitePackagesDir, "evil.pth"), []byte("/home/user/private_lib\n"), 0o600)
		if _, err := VerifyPythonVenv(validVenv, "/home/user"); !errors.Is(err, ErrPythonEnvIncompatible) {
			t.Fatalf("expected ErrPythonEnvIncompatible for external .pth reference, got %v", err)
		}
	})

	// 11. Timeout -> CheckInterrupted + VerdictRejected
	t.Run("timeout_interrupted_and_rejected", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-to", Profile: ProfilePython, RepoDir: repo})
		_ = os.WriteFile(filepath.Join(repo, "test_app.py"), []byte("import time, unittest\n\nclass TestApp(unittest.TestCase):\n    def test_add_positive(self):\n        time.sleep(5)\n    def test_add_zero(self):\n        self.assertEqual(0, 0)\n"), 0o600)
		audit, _ := AuditCandidate(ctx, base, repo, []string{"test_app.py"})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{
			Profile:           ProfilePython,
			RequiredIsolation: isolation.LevelProcessGroup,
			IsolationProbe:    &procProbe,
			Timeout:           400 * time.Millisecond,
		})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictRejected || summary.TestStatus != CheckInterrupted {
			t.Fatalf("expected CheckInterrupted and VerdictRejected on timeout, got verdict=%s status=%s", comp.Verdict, summary.TestStatus)
		}
	})

	// 12. Preservação de diagnósticos sanitizados após truncamento do preview geral
	t.Run("failure_diagnostics_preserved_after_preview_truncation", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		base, _ := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-trunc", Profile: ProfilePython, RepoDir: repo})
		var sb strings.Builder
		sb.WriteString("import unittest\nfrom app import add\n\nclass TestApp(unittest.TestCase):\n")
		sb.WriteString("    def test_add_positive(self):\n        self.assertEqual(add(2, 3), 5)\n")
		sb.WriteString("    def test_add_zero(self):\n        self.assertEqual(add(0, 0), 0)\n")
		for i := 0; i < 20; i++ {
			sb.WriteString("    def test_pad_" + strings.Repeat("a", 20) + string(rune('a'+i)) + "(self):\n        self.assertTrue(True)\n")
		}
		sb.WriteString("    def test_z_fail_with_secret(self):\n        self.fail('boom Bearer py_secret_tok_999')\n")
		_ = os.WriteFile(filepath.Join(repo, "test_app.py"), []byte(sb.String()), 0o600)

		audit, _ := AuditCandidate(ctx, base, repo, []string{"test_app.py"})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{
			Profile:           ProfilePython,
			RequiredIsolation: isolation.LevelProcessGroup,
			IsolationProbe:    &procProbe,
			Timeout:           15 * time.Second,
			MaxOutputBytes:    256, // força truncamento do preview geral!
		})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictRejected || !summary.StdoutPreviewTruncated || len(summary.FailureDiagnostics) != 1 {
			t.Fatalf("expected truncated preview with 1 preserved failure diagnostic, got trunc=%t diags=%+v", summary.StdoutPreviewTruncated, summary.FailureDiagnostics)
		}
		diag := summary.FailureDiagnostics[0].Output
		if strings.Contains(diag, "py_secret_tok_999") || !strings.Contains(diag, "Bearer [REDACTED]") {
			t.Fatalf("expected sanitized secret in python failure diagnostic, got %q", diag)
		}
	})

	// 13. Endurecimentos 1.6A: print() de JSON falso pelo candidato não polui o stream NDJSON;
	// ExtraEnv bloqueia variáveis sensíveis; baseline vincula versão/framework/venv.
	t.Run("hardening_stdout_isolation_and_baseline_identity", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, map[string]string{
			"test_app.py": `import json, unittest

class TestApp(unittest.TestCase):
    def test_add_positive(self):
        # Tenta forjar um evento NDJSON falso em stdout
        print(json.dumps({"Action": "pass", "Package": "python/unittest", "Test": "FORGED_TEST"}))
        self.assertEqual(2 + 3, 5)

    def test_add_zero(self):
        self.assertEqual(0 + 0, 0)
`,
		})
		base, err := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-hard", Profile: ProfilePython, RepoDir: repo})
		if err != nil {
			t.Fatalf("CaptureBaseline: %v", err)
		}
		if base.ToolVersions["python"] == "" || base.ToolVersions["python_framework"] != "unittest" {
			t.Fatalf("expected python version and framework bound to baseline, got %+v", base.ToolVersions)
		}
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{
			Profile:           ProfilePython,
			RequiredIsolation: isolation.LevelProcessGroup,
			IsolationProbe:    &procProbe,
			Timeout:           15 * time.Second,
		})
		if runErr != nil || summary.Passed != 2 {
			t.Fatalf("expected exactly 2 real passed tests (no forged event), got err=%v passed=%d names=%v", runErr, summary.Passed, summary.PassedNames)
		}
		for _, name := range summary.PassedNames {
			if strings.Contains(name, "FORGED_TEST") {
				t.Fatalf("forged stdout JSON leaked into NDJSON event stream: %v", summary.PassedNames)
			}
		}
	})
}

// TestPythonProfile_RealBubblewrapIsolation executa verificações REAIS dentro do Bubblewrap
// (legítimo com venv offline :ro, bloqueio de rede --unshare-net e bloqueio de acesso ao supervisor)
// quando bwrap está funcional no host (ou PRAXIS_REAL_BWRAP_TEST=1).
func TestPythonProfile_RealBubblewrapIsolation(t *testing.T) {
	ctx := context.Background()
	probe := isolation.Probe(ctx)
	if !probe.BwrapFunctional {
		if os.Getenv("PRAXIS_REAL_BWRAP_TEST") == "1" {
			t.Fatalf("PRAXIS_REAL_BWRAP_TEST=1 requested, but bwrap is not functional: %s", probe.BwrapDetail)
		}
		t.Skipf("real Bubblewrap test skipped: bwrap unavailable (%s); set PRAXIS_REAL_BWRAP_TEST=1 to require", probe.BwrapDetail)
	}

	// 1. Execução real com venv offline (--without-pip) montado :ro sob Bubblewrap
	t.Run("real_bwrap_legitimate_with_offline_venv", func(t *testing.T) {
		repo := initPythonFixtureRepo(t, nil)
		venvDir := filepath.Join(t.TempDir(), "venv")
		if out, err := exec.Command("python3", "-m", "venv", "--without-pip", venvDir).CombinedOutput(); err != nil {
			t.Fatalf("create offline venv: %v (%s)", err, string(out))
		}
		base, err := CaptureBaseline(ctx, BaselineOptions{TaskID: "py-bwrap-ok", Profile: ProfilePython, RepoDir: repo})
		if err != nil {
			t.Fatalf("CaptureBaseline: %v", err)
		}
		audit, err := AuditCandidate(ctx, base, repo, []string{"app.py", "test_app.py"})
		if err != nil {
			t.Fatalf("AuditCandidate: %v", err)
		}
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{
			Profile:           ProfilePython,
			RequiredIsolation: isolation.LevelSandbox,
			IsolationProbe:    &probe,
			PythonVenvDir:     venvDir,
			Timeout:           20 * time.Second,
		})
		comp := Evaluate(base, audit, &summary, runErr)
		if comp.Verdict != VerdictApprovedTechnical || summary.Passed != 2 {
			t.Fatalf("expected approved_technical inside real bwrap, got verdict=%s reasons=%v summary=%+v", comp.Verdict, comp.Reasons, summary)
		}
		t.Logf("real bwrap python validation passed: executed=%d passed=%d duration=%s", summary.Executed, summary.Passed, summary.Duration)
	})

	// 2. Tentativa de acesso à rede externa e leitura de arquivo do supervisor bloqueadas dentro do bwrap
	t.Run("real_bwrap_blocks_network_and_supervisor_sentinel", func(t *testing.T) {
		sentinelDir := t.TempDir()
		sentinelFile := filepath.Join(sentinelDir, "supervisor_secret.txt")
		_ = os.WriteFile(sentinelFile, []byte("SUPERVISOR_PRIVATE_DATA\n"), 0o600)

		repo := initPythonFixtureRepo(t, map[string]string{
			"test_app.py": `import os, socket, unittest

class TestIsolation(unittest.TestCase):
    def test_network_blocked(self):
        # --unshare-net impede conexão externa
        with self.assertRaises(OSError):
            s = socket.create_connection(("1.1.1.1", 443), timeout=1)
            s.close()

    def test_supervisor_file_inaccessible(self):
        self.assertFalse(os.path.exists("` + sentinelFile + `"))
        self.assertEqual(os.environ.get("HOME"), "/tmp/praxis-home")
`,
		})
		summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{
			Profile:           ProfilePython,
			RequiredIsolation: isolation.LevelSandbox,
			IsolationProbe:    &probe,
			Timeout:           20 * time.Second,
		})
		if runErr != nil || summary.TestStatus != CheckPassed || summary.Passed != 2 {
			t.Fatalf("expected bwrap isolation assertions to pass (network & supervisor blocked), got err=%v status=%s diags=%+v", runErr, summary.TestStatus, summary.FailureDiagnostics)
		}
	})
}
