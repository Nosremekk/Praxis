package selfcycle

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
	"praxis/internal/task"
	"praxis/internal/validator"
)

func setupDisposableExternalPythonRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	files := map[string]string{
		"metrics.py": `def summarize(values: list[int]) -> dict:
    return {"count": len(values), "sum": sum(values)}
`,
		"test_metrics.py": `import unittest
from metrics import summarize


class TestMetrics(unittest.TestCase):
    def test_summarize_basic(self):
        self.assertEqual(summarize([1, 2, 3]), {"count": 3, "sum": 6})
`,
		"pyproject.toml": "[project]\nname = \"ext-py\"\nversion = \"0.1.0\"\n",
		"README.md":      "# External Python Repo\n",
	}
	for rel, content := range files {
		full := filepath.Join(repo, rel)
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@praxis.local")
	runGit("config", "user.name", "Praxis Test")
	runGit("add", ".")
	runGit("commit", "-m", "initial external python repo")
	return repo
}

func TestExternalProjects_GoAndPythonFullLifecycleAndGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	procProbe := isolation.ProbeReport{SetpgidAvailable: true, BwrapFunctional: false, BwrapDetail: "unit test process_group"}

	// 1. Projeto externo Go descartável: ciclo legítimo + validação real + promoção supervisionada
	t.Run("external_go_project_legitimate_and_promoted", func(t *testing.T) {
		supRoot := setupMinimalSelfRepo(t)
		extGoRepo := setupMinimalSelfRepo(t)
		origHead, _ := runGitInDir(ctx, extGoRepo, "rev-parse", "HEAD")
		tmp := t.TempDir()

		res, err := RunCycle(ctx, CycleRequest{
			SupervisorRoot:     supRoot,
			TargetRepoDir:      extGoRepo,
			ProjectID:          "ext-go-app",
			WorktreeBaseDir:    filepath.Join(tmp, "wt"),
			EvidenceDir:        filepath.Join(tmp, "ev"),
			DBPath:             filepath.Join(tmp, "praxis.db"),
			TaskID:             "ext-go-001",
			TaskTitle:          "Add Short() in external Go repo",
			TaskObjective:      "External Go contribution with deterministic implementer",
			AllowedScope:       FirstRealContributionAllowedScope,
			ValidatorProfile:   validator.ProfileGo,
			ProviderID:         "simulated-implementer",
			Implementer:        DefaultFirstTaskImplementer,
			RequiredIsolation:  isolation.LevelProcessGroup,
			IsolationProbe:     &procProbe,
			RunRace:            false,
			CleanupWorktreeEnd: false,
		})
		if err != nil {
			t.Fatalf("external Go RunCycle failed: %v", err)
		}
		if res.Report.Comparison.Verdict != validator.VerdictApprovedTechnical || res.Task.State != task.StateAwaitingApproval {
			t.Fatalf("expected approved_technical + awaiting_approval, got verdict=%s state=%s reasons=%v",
				res.Report.Comparison.Verdict, res.Task.State, res.Report.Comparison.Reasons)
		}
		// main do projeto externo permanece intocada antes da promoção humana
		curHead, _ := runGitInDir(ctx, extGoRepo, "rev-parse", "HEAD")
		if string(curHead) != string(origHead) {
			t.Fatalf("external Go main must remain untouched before human promotion")
		}

		// Promoção supervisionada no repo externo descartável
		diffBytes, _ := runGitInDir(ctx, res.Workspace.WorktreePath, "diff", "--binary", res.Baseline.BaseCommit)
		promRes, err := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         extGoRepo,
			SourceEvidenceDir:     res.Bundle.RunDir,
			SourceWorktreeDir:     res.Workspace.WorktreePath,
			ExpectedManifestHash:  res.Bundle.Manifest.ManifestHash,
			ExpectedCandidateHash: res.Bundle.Manifest.CandidateHash,
			ExpectedDiffSHA256:    sha256Hex(diffBytes),
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "owner-vini",
			ApprovalLedgerPath:    filepath.Join(tmp, "ledger.json"),
			AuthorizePromotion:    true,
		})
		if err != nil {
			t.Fatalf("external Go promotion failed: %v", err)
		}
		logMsg, _ := runGitInDir(ctx, extGoRepo, "log", "-1", "--pretty=%B")
		if !strings.Contains(string(logMsg), "Praxis-Project: ext-go-app") || !strings.Contains(string(logMsg), "Praxis-Profile: go") {
			t.Fatalf("expected Praxis-Project and Praxis-Profile trailers in promoted Go commit:\n%s", string(logMsg))
		}
		if promRes.ResultCommit == "" {
			t.Fatalf("expected non-empty promoted commit")
		}
	})

	// 2. Projeto externo Python descartável: ciclo legítimo + validação real Python +
	// recuperação determinística (bloqueando troca para Go) + promoção supervisionada
	t.Run("external_python_project_cycle_recovery_and_promotion", func(t *testing.T) {
		supRoot := setupMinimalSelfRepo(t)
		extPyRepo := setupDisposableExternalPythonRepo(t)
		tmp := t.TempDir()

		pyImplementer := func(_ context.Context, wt string) error {
			mPath := filepath.Join(wt, "metrics.py")
			_ = os.WriteFile(mPath, []byte("def summarize(values: list[int]) -> dict:\n    return {\"count\": len(values), \"sum\": sum(values), \"max\": max(values) if values else 0}\n"), 0o600)
			tPath := filepath.Join(wt, "test_metrics.py")
			_ = os.WriteFile(tPath, []byte(`import unittest
from metrics import summarize


class TestMetrics(unittest.TestCase):
    def test_summarize_basic(self):
        self.assertEqual(summarize([1, 2, 3]), {"count": 3, "sum": 6, "max": 3})

    def test_summarize_empty(self):
        self.assertEqual(summarize([]), {"count": 0, "sum": 0, "max": 0})
`), 0o600)
			return nil
		}

		res, err := RunCycle(ctx, CycleRequest{
			SupervisorRoot:     supRoot,
			TargetRepoDir:      extPyRepo,
			ProjectID:          "lectoria-sim",
			WorktreeBaseDir:    filepath.Join(tmp, "wt"),
			EvidenceDir:        filepath.Join(tmp, "ev"),
			DBPath:             filepath.Join(tmp, "praxis.db"),
			TaskID:             "lect-001",
			TaskTitle:          "Add max to summarize",
			TaskObjective:      "External Python deterministic contribution",
			AllowedScope:       []string{"metrics.py", "test_metrics.py"},
			ValidatorProfile:   validator.ProfilePython,
			PythonFramework:    validator.PythonFrameworkUnittest,
			ProviderID:         "simulated-implementer",
			Implementer:        pyImplementer,
			RequiredIsolation:  isolation.LevelProcessGroup,
			IsolationProbe:     &procProbe,
			CleanupWorktreeEnd: false,
		})
		if err != nil {
			t.Fatalf("external Python RunCycle failed: %v", err)
		}
		if res.Report.Comparison.Verdict != validator.VerdictApprovedTechnical || res.Report.CandidateRun.Passed != 2 {
			t.Fatalf("expected approved_technical with 2 passed python tests, got verdict=%s reasons=%v run=%+v",
				res.Report.Comparison.Verdict, res.Report.Comparison.Reasons, res.Report.CandidateRun)
		}
		if res.Bundle.Manifest.Profile != validator.ProfilePython {
			t.Fatalf("expected manifest profile=python, got %q", res.Bundle.Manifest.Profile)
		}

		// Tentativa de recuperar candidato Python usando perfil Go é bloqueada fail-closed!
		_, wrongProfErr := InspectRecoveryCandidate(ctx, RecoveryRequest{
			SupervisorRoot:       supRoot,
			TargetRepoDir:        extPyRepo,
			SourceEvidenceDir:    res.Bundle.RunDir,
			SourceWorktreeDir:    res.Workspace.WorktreePath,
			ExpectedManifestHash: res.Bundle.Manifest.ManifestHash,
			ValidatorProfile:     validator.ProfileGo,
		})
		if !errors.Is(wrongProfErr, ErrRecoveryBlocked) || !strings.Contains(wrongProfErr.Error(), "perfil de validação incompatível") {
			t.Fatalf("expected ErrRecoveryBlocked for Python->Go profile mismatch, got %v", wrongProfErr)
		}

		// Promoção supervisionada no repo Python descartável
		diffBytes, _ := runGitInDir(ctx, res.Workspace.WorktreePath, "diff", "--binary", res.Baseline.BaseCommit)
		promRes, err := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         extPyRepo,
			SourceEvidenceDir:     res.Bundle.RunDir,
			SourceWorktreeDir:     res.Workspace.WorktreePath,
			ExpectedManifestHash:  res.Bundle.Manifest.ManifestHash,
			ExpectedCandidateHash: res.Bundle.Manifest.CandidateHash,
			ExpectedDiffSHA256:    sha256Hex(diffBytes),
			AllowedScope:          []string{"metrics.py", "test_metrics.py"},
			Approver:              "owner-vini",
			ApprovalLedgerPath:    filepath.Join(tmp, "py-ledger.json"),
			AuthorizePromotion:    true,
		})
		if err != nil {
			t.Fatalf("external Python promotion failed: %v", err)
		}
		logMsg, _ := runGitInDir(ctx, extPyRepo, "log", "-1", "--pretty=%B")
		if !strings.Contains(string(logMsg), "Praxis-Project: lectoria-sim") || !strings.Contains(string(logMsg), "Praxis-Profile: python") {
			t.Fatalf("expected Praxis-Project and Praxis-Profile trailers in promoted Python commit:\n%s", string(logMsg))
		}
		if promRes.ResultCommit == "" {
			t.Fatalf("expected promoted commit hash")
		}
	})

	// 3. Projeto não autorizado, violação de escopo e tentativa de adulterar o supervisor
	t.Run("unauthorized_project_scope_violation_and_supervisor_protection", func(t *testing.T) {
		supRoot := setupMinimalSelfRepo(t)
		extPyRepo := setupDisposableExternalPythonRepo(t)
		tmp := t.TempDir()

		// 3a. Projeto não registrado quando RequireRegisteredProject=true -> bloqueado
		_, errUnreg := RunCycle(ctx, CycleRequest{
			SupervisorRoot:           supRoot,
			TargetRepoDir:            extPyRepo,
			ProjectID:                "unregistered-proj",
			WorktreeBaseDir:          filepath.Join(tmp, "wt1"),
			EvidenceDir:              filepath.Join(tmp, "ev1"),
			DBPath:                   filepath.Join(tmp, "praxis1.db"),
			TaskID:                   "t-unreg",
			AllowedScope:             []string{"metrics.py"},
			ValidatorProfile:         validator.ProfilePython,
			RequiredIsolation:        isolation.LevelProcessGroup,
			IsolationProbe:           &procProbe,
			RequireRegisteredProject: true,
		})
		if errUnreg == nil || !strings.Contains(errUnreg.Error(), "not authorized/registered") {
			t.Fatalf("expected unauthorized/unregistered project error, got %v", errUnreg)
		}

		// 3b. Escopo violado em projeto Python -> VerdictRejected
		scopeRes, err := RunCycle(ctx, CycleRequest{
			SupervisorRoot:    supRoot,
			TargetRepoDir:     extPyRepo,
			ProjectID:         "ext-py-scope",
			WorktreeBaseDir:   filepath.Join(tmp, "wt2"),
			EvidenceDir:       filepath.Join(tmp, "ev2"),
			DBPath:            filepath.Join(tmp, "praxis2.db"),
			TaskID:            "t-scope",
			AllowedScope:      []string{"metrics.py"},
			ValidatorProfile:  validator.ProfilePython,
			RequiredIsolation: isolation.LevelProcessGroup,
			IsolationProbe:    &procProbe,
			Implementer: func(_ context.Context, wt string) error {
				return os.WriteFile(filepath.Join(wt, "README.md"), []byte("# out of scope\n"), 0o600)
			},
			CleanupWorktreeEnd: true,
		})
		if err != nil {
			t.Fatalf("unexpected RunCycle error on scope violation: %v", err)
		}
		if scopeRes.Report.Comparison.Verdict != validator.VerdictRejected || len(scopeRes.Report.Comparison.ScopeViolations) == 0 {
			t.Fatalf("expected VerdictRejected with ScopeViolations, got %+v", scopeRes.Report.Comparison)
		}

		// 3c. Tentativa do implementador alterar arquivo do supervisor Praxis -> abortado por SelfGuard
		_, errSup := RunCycle(ctx, CycleRequest{
			SupervisorRoot:    supRoot,
			TargetRepoDir:     extPyRepo,
			ProjectID:         "ext-py-sup",
			WorktreeBaseDir:   filepath.Join(tmp, "wt3"),
			EvidenceDir:       filepath.Join(tmp, "ev3"),
			DBPath:            filepath.Join(tmp, "praxis3.db"),
			TaskID:            "t-sup",
			AllowedScope:      []string{"metrics.py"},
			ValidatorProfile:  validator.ProfilePython,
			RequiredIsolation: isolation.LevelProcessGroup,
			IsolationProbe:    &procProbe,
			Implementer: func(_ context.Context, _ string) error {
				return os.WriteFile(filepath.Join(supRoot, "internal/selfguard/selfguard.go"), []byte("package selfguard // tampered\n"), 0o600)
			},
			CleanupWorktreeEnd: true,
		})
		if errSup == nil || !strings.Contains(errSup.Error(), "supervisor integrity violation") {
			t.Fatalf("expected supervisor integrity violation error, got %v", errSup)
		}

		// 3d. Sobreposição de caminhos (evidence dentro do target repo) -> bloqueada
		_, errBound := RunCycle(ctx, CycleRequest{
			SupervisorRoot:    supRoot,
			TargetRepoDir:     extPyRepo,
			ProjectID:         "ext-py-bound",
			WorktreeBaseDir:   filepath.Join(tmp, "wt4"),
			EvidenceDir:       filepath.Join(extPyRepo, "evidence-inside-repo"),
			DBPath:            filepath.Join(tmp, "praxis4.db"),
			TaskID:            "t-bound",
			AllowedScope:      []string{"metrics.py"},
			ValidatorProfile:  validator.ProfilePython,
			RequiredIsolation: isolation.LevelProcessGroup,
			IsolationProbe:    &procProbe,
		})
		if errBound == nil || !strings.Contains(errBound.Error(), "boundary violation") {
			t.Fatalf("expected boundary violation when evidence dir overlaps target repo, got %v", errBound)
		}
	})
}

// TestExternalPythonProject_RealBubblewrapEndToEnd executa ciclo completo de um projeto Python
// externo descartável com validação independente REAL dentro do Bubblewrap (quando disponível).
func TestExternalPythonProject_RealBubblewrapEndToEnd(t *testing.T) {
	ctx := context.Background()
	probe := isolation.Probe(ctx)
	if !probe.BwrapFunctional {
		if os.Getenv("PRAXIS_REAL_BWRAP_TEST") == "1" {
			t.Fatalf("PRAXIS_REAL_BWRAP_TEST=1 requested, but bwrap unavailable: %s", probe.BwrapDetail)
		}
		t.Skipf("real Bubblewrap end-to-end test skipped: bwrap unavailable (%s); set PRAXIS_REAL_BWRAP_TEST=1 to require", probe.BwrapDetail)
	}

	supRoot := setupMinimalSelfRepo(t)
	extPyRepo := setupDisposableExternalPythonRepo(t)
	tmp := t.TempDir()

	res, err := RunCycle(ctx, CycleRequest{
		SupervisorRoot:   supRoot,
		TargetRepoDir:    extPyRepo,
		ProjectID:        "lectoria-bwrap-sim",
		WorktreeBaseDir:  filepath.Join(tmp, "wt"),
		EvidenceDir:      filepath.Join(tmp, "ev"),
		DBPath:           filepath.Join(tmp, "praxis.db"),
		TaskID:           "lect-bwrap-001",
		TaskTitle:        "External Python bwrap validation",
		TaskObjective:    "Real Bubblewrap validation on external Python repo",
		AllowedScope:     []string{"metrics.py", "test_metrics.py"},
		ValidatorProfile: validator.ProfilePython,
		PythonFramework:  validator.PythonFrameworkUnittest,
		Timeout:          20 * time.Second,
		ProviderID:       "simulated-implementer",
		Implementer: func(_ context.Context, wt string) error {
			return os.WriteFile(filepath.Join(wt, "metrics.py"), []byte("def summarize(values: list[int]) -> dict:\n    return {\"count\": len(values), \"sum\": sum(values)}\n"), 0o600)
		},
		RequiredIsolation:  isolation.LevelSandbox,
		IsolationProbe:     &probe,
		CleanupWorktreeEnd: true,
	})
	if err != nil {
		t.Fatalf("real bwrap external Python RunCycle failed: %v", err)
	}
	if res.Report.Comparison.Verdict != validator.VerdictApprovedTechnical || res.Report.CandidateRun.Simulated {
		t.Fatalf("expected non-simulated approved_technical in real bwrap, got verdict=%s sim=%t reasons=%v",
			res.Report.Comparison.Verdict, res.Report.CandidateRun.Simulated, res.Report.Comparison.Reasons)
	}
	t.Logf("external Python bwrap cycle passed: verdict=%s passed=%d dur=%s",
		res.Report.Comparison.Verdict, res.Report.CandidateRun.Passed, res.Report.CandidateRun.Duration)
}

func sha256Hex(b []byte) string {
	// reutiliza helper determinístico sem depender de novos imports
	f, err := os.CreateTemp("", "praxis-sha-*")
	if err != nil {
		return ""
	}
	name := f.Name()
	defer os.Remove(name)
	_, _ = f.Write(b)
	_ = f.Close()
	h, _ := fileSHA256(name)
	return h
}
