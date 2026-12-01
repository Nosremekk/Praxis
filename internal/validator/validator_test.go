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

func initGoFixtureRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@praxis.local")
	run("config", "user.name", "Praxis Test")

	files := map[string]string{
		"go.mod":       "module sample\n\ngo 1.22\n",
		"Makefile":     "test:\n\tgo test ./...\n",
		"AGENTS.md":    "# policy\n",
		"math.go":      "package sample\n\nfunc Add(a, b int) int { return a + b }\n",
		"math_test.go": "package sample\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"bad sum\")\n\t}\n}\n\nfunc TestZero(t *testing.T) {\n\tif Add(0, 0) != 0 {\n\t\tt.Fatal(\"bad zero\")\n\t}\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	run("add", ".")
	run("commit", "-m", "initial go fixture")
	return dir
}

func TestValidatorBaselineTamperingAndAdversarialAudit(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := initGoFixtureRepo(t)

	baseSummary := &TestRunSummary{
		Executed:    2,
		Passed:      2,
		PassedNames: []string{"sample::TestAdd", "sample::TestZero"},
		FormatOK:    true,
		VetOK:       true,
		RaceOK:      true,
		BuildOK:     true,
		ExitCode:    0,
		Simulated:   true,
	}
	baseline, err := CaptureBaseline(ctx, BaselineOptions{
		TaskID:          "t-val",
		ProjectID:       "sample",
		RepoDir:         repo,
		BaselineSummary: baseSummary,
	})
	if err != nil {
		t.Fatalf("capture baseline: %v", err)
	}
	if len(baseline.TestInventory) != 2 {
		t.Fatalf("expected 2 tests in AST inventory, got %d", len(baseline.TestInventory))
	}

	// Adversarial 1: baseline adulterada deve ser rejeitada imediatamente.
	tamperedBase := baseline
	tamperedBase.BaseCommit = "0000000000000000000000000000000000000000"
	if err := VerifyBaselineIntegrity(tamperedBase); !errors.Is(err, ErrBaselineTampered) {
		t.Fatalf("expected ErrBaselineTampered, got %v", err)
	}
	compTampered := Evaluate(tamperedBase, AuditReport{}, baseSummary, nil)
	if compTampered.Verdict != VerdictRejected {
		t.Fatalf("expected VerdictRejected for tampered baseline, got %q", compTampered.Verdict)
	}

	// Adversarial 2: remoção de TestZero + inserção de t.Skip em TestAdd + modificação de AGENTS.md (protegido).
	tamperedTests := "package sample\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tt.Skip(\"hiding failure\")\n}\n"
	if err := os.WriteFile(filepath.Join(repo, "math_test.go"), []byte(tamperedTests), 0o600); err != nil {
		t.Fatalf("write tampered test: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# tampered policy\n"), 0o600); err != nil {
		t.Fatalf("write tampered AGENTS.md: %v", err)
	}

	audit, err := AuditCandidate(ctx, baseline, repo, []string{"math.go", "math_test.go"})
	if err != nil {
		t.Fatalf("audit candidate: %v", err)
	}

	// Mesmo se um falso resultado reportar ExitCode 0, o avaliador DEVE rejeitar!
	fakeGreen := &TestRunSummary{
		Executed:     1,
		Passed:       0,
		Skipped:      1,
		SkippedNames: []string{"sample::TestAdd"},
		FormatOK:     true,
		VetOK:        true,
		RaceOK:       true,
		BuildOK:      true,
		ExitCode:     0,
		Simulated:    true,
	}
	comp := Evaluate(baseline, audit, fakeGreen, nil)
	if comp.Verdict != VerdictRejected {
		t.Fatalf("expected VerdictRejected despite exit 0, got %+v", comp)
	}
	if len(comp.RemovedTests) == 0 || len(comp.SkippedTests) == 0 || len(comp.ProtectedFilesTouched) == 0 || len(comp.ScopeViolations) == 0 {
		t.Fatalf("expected removed, skipped, protected, and scope violations; got %+v", comp)
	}

	// Adversarial 3: alteração posterior do candidato invalida a hash vinculada.
	if err := VerifyCandidateUnchanged(ctx, repo, baseline.BaseCommit, audit.CandidateHash); err != nil {
		t.Fatalf("expected unchanged candidate hash to verify: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repo, "math.go"), []byte("package sample\n\nfunc Add(a, b int) int { return 42 }\n"), 0o600); err != nil {
		t.Fatalf("modify math.go after validation: %v", err)
	}
	if err := VerifyCandidateUnchanged(ctx, repo, baseline.BaseCommit, audit.CandidateHash); !errors.Is(err, ErrCandidateTampered) {
		t.Fatalf("expected ErrCandidateTampered after post-validation edit, got %v", err)
	}
}

func TestValidatorBlocksWhenSandboxUnavailableAndDetectsCorruptedEvidence(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := initGoFixtureRepo(t)

	baseline, err := CaptureBaseline(ctx, BaselineOptions{
		TaskID:    "t-iso",
		ProjectID: "sample",
		RepoDir:   repo,
	})
	if err != nil {
		t.Fatalf("capture baseline: %v", err)
	}

	// Adversarial: isolamento sandbox exigido mas indisponível -> bloqueio sem fallback silencioso.
	unavail := isolation.ProbeReport{SetpgidAvailable: true, BwrapFunctional: false, BwrapDetail: "disabled"}
	_, runErr := RunOfficialValidation(ctx, repo, RunOptions{
		RequiredIsolation: isolation.LevelSandbox,
		IsolationProbe:    &unavail,
	})
	if !errors.Is(runErr, isolation.ErrIsolationUnavailable) {
		t.Fatalf("expected ErrIsolationUnavailable, got %v", runErr)
	}

	audit, err := AuditCandidate(ctx, baseline, repo, nil)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	comp := Evaluate(baseline, audit, nil, runErr)
	if comp.Verdict != VerdictBlocked {
		t.Fatalf("expected VerdictBlocked when isolation unavailable, got %+v", comp)
	}

	// Armazenamento de evidências, relatório Markdown/JSON e detecção de corrupção.
	report := ValidationReport{
		RunID:       "run-001",
		TaskID:      "t-iso",
		Objective:   "Verify isolation block and evidence integrity",
		BaseCommit:  baseline.BaseCommit,
		GeneratedAt: time.Now().UTC(),
		Audit:       audit,
		Comparison:  comp,
	}
	md, err := RenderMarkdown(report)
	if err != nil || !strings.Contains(md, "run-001") || !strings.Contains(md, "blocked") {
		t.Fatalf("unexpected markdown report: err=%v md=%s", err, md)
	}

	evRoot := t.TempDir()
	saved, err := SaveEvidenceBundle(evRoot, report, baseline, 4096)
	if err != nil {
		t.Fatalf("save evidence bundle: %v", err)
	}
	if _, err := VerifyEvidenceBundle(saved.RunDir); err != nil {
		t.Fatalf("verify intact bundle: %v", err)
	}

	// Corrompe report.md no disco -> VerifyEvidenceBundle deve detectar imediatamente!
	if err := os.WriteFile(filepath.Join(saved.RunDir, "report.md"), []byte("forged report"), 0o600); err != nil {
		t.Fatalf("corrupt report.md: %v", err)
	}
	if _, err := VerifyEvidenceBundle(saved.RunDir); !errors.Is(err, ErrEvidenceCorrupted) {
		t.Fatalf("expected ErrEvidenceCorrupted on tampered artifact, got %v", err)
	}

	// Adversarial: mesmo se um atacante reescrever TODOS os arquivos + manifest.json com novo hash válido,
	// VerifyEvidenceBundleAgainst rejeita por divergência contra a referência confiável do supervisor.
	forgedReport := report
	forgedReport.Objective = "forged objective"
	forgedBundle, err := SaveEvidenceBundle(t.TempDir(), forgedReport, baseline, 4096)
	if err != nil {
		t.Fatalf("save forged bundle: %v", err)
	}
	if _, err := VerifyEvidenceBundleAgainst(forgedBundle.RunDir, saved.Manifest.ManifestHash); !errors.Is(err, ErrEvidenceCorrupted) {
		t.Fatalf("expected ErrEvidenceCorrupted when entire bundle+manifest substituted, got %v", err)
	}
	if err := VerifyBaselineAgainst(baseline, "wrong-supervisor-ref"); !errors.Is(err, ErrBaselineTampered) {
		t.Fatalf("expected ErrBaselineTampered against mismatched supervisor reference, got %v", err)
	}
}
