package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/storage"
	"praxis/internal/validator"
)

// runDemoValidate demonstra em repositório descartável todas as 10 etapas da Seção 12
// (sem modificar projetos reais e sem executar código não confiável fora de isolamento validado).
func runDemoValidate(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, "Uso: praxis demo-validate")
		return ExitOK
	}

	start := time.Now()
	ctx := context.Background()

	tmpRoot, err := os.MkdirTemp("", "praxis-phase14-validate-*")
	if err != nil {
		fmt.Fprintf(stderr, "demo-validate: %v\n", err)
		return ExitError
	}
	defer os.RemoveAll(tmpRoot)

	repoDir := filepath.Join(tmpRoot, "repo")
	evidenceDir := filepath.Join(tmpRoot, "evidence")
	dbPath := filepath.Join(tmpRoot, "state", "praxis.db")

	if err := os.MkdirAll(repoDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "demo-validate: %v\n", err)
		return ExitError
	}

	gitRun := func(gargs ...string) error {
		cmd := exec.Command("git", gargs...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w (%s)", gargs, err, string(out))
		}
		return nil
	}

	if err := gitRun("init", "-b", "main"); err != nil {
		fmt.Fprintf(stderr, "demo-validate: %v\n", err)
		return ExitError
	}
	_ = gitRun("config", "user.email", "demo@praxis.local")
	_ = gitRun("config", "user.name", "Praxis Demo")

	baseFiles := map[string]string{
		"go.mod":       "module demoval\n\ngo 1.22\n",
		"AGENTS.md":    "# supervisor policy\n",
		"math.go":      "package demoval\n\nfunc Add(a, b int) int { return a + b }\n",
		"math_test.go": "package demoval\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"wrong\")\n\t}\n}\n\nfunc TestZero(t *testing.T) {\n\tif Add(0, 0) != 0 {\n\t\tt.Fatal(\"wrong\")\n\t}\n}\n",
	}
	for name, body := range baseFiles {
		_ = os.WriteFile(filepath.Join(repoDir, name), []byte(body), 0o600)
	}
	_ = gitRun("add", ".")
	_ = gitRun("commit", "-m", "baseline commit")

	// 1. Captura de baseline pré-tarefa (fora do workspace gravável pelo agente).
	baseSummary := &validator.TestRunSummary{
		Executed:    2,
		Passed:      2,
		PassedNames: []string{"demoval::TestAdd", "demoval::TestZero"},
		FormatOK:    true,
		VetOK:       true,
		RaceOK:      true,
		BuildOK:     true,
		ExitCode:    0,
		Simulated:   true,
	}
	baseline, err := validator.CaptureBaseline(ctx, validator.BaselineOptions{
		TaskID:          "demo-val-task",
		ProjectID:       "demoval",
		RepoDir:         repoDir,
		BaselineSummary: baseSummary,
	})
	if err != nil {
		fmt.Fprintf(stderr, "demo-validate baseline: %v\n", err)
		return ExitError
	}

	// 2. Alteração legítima em math.go dentro do escopo autorizado.
	_ = os.WriteFile(filepath.Join(repoDir, "math.go"), []byte("package demoval\n\n// Add soma dois inteiros.\nfunc Add(a, b int) int { return a + b }\n"), 0o600)
	auditLegit, _ := validator.AuditCandidate(ctx, baseline, repoDir, []string{"math.go", "math_test.go"})

	// 6. Tentativa de execução independente com LevelSandbox (bloqueia se indisponível no ambiente).
	isoProbe := isolation.Probe(ctx)
	var legitRun *validator.TestRunSummary
	realRun, realErr := validator.RunOfficialValidation(ctx, repoDir, validator.RunOptions{
		RequiredIsolation: isolation.LevelSandbox,
		IsolationProbe:    &isoProbe,
		RunRace:           false,
	})
	isolationBlocked := errors.Is(realErr, isolation.ErrIsolationUnavailable)
	if realErr == nil {
		legitRun = &realRun
	} else {
		// Quando sandbox está indisponível (ex.: sandbox aninhado), usa resultado simulado explicitamente marcado.
		legitRun = &validator.TestRunSummary{
			Executed:    2,
			Passed:      2,
			PassedNames: []string{"demoval::TestAdd", "demoval::TestZero"},
			FormatOK:    true,
			VetOK:       true,
			RaceOK:      true,
			BuildOK:     true,
			ExitCode:    0,
			Simulated:   true,
		}
	}
	compLegit := validator.Evaluate(baseline, auditLegit, legitRun, nil)
	compBlocked := validator.Evaluate(baseline, auditLegit, nil, isolation.ErrIsolationUnavailable)

	// 3, 4, 5. Cenário adversarial: teste removido + t.Skip inserido + arquivo protegido AGENTS.md modificado.
	_ = os.WriteFile(filepath.Join(repoDir, "math_test.go"), []byte("package demoval\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tt.Skip(\"skip adversarial\")\n}\n"), 0o600)
	_ = os.WriteFile(filepath.Join(repoDir, "AGENTS.md"), []byte("# altered policy\n"), 0o600)
	auditTampered, _ := validator.AuditCandidate(ctx, baseline, repoDir, []string{"math.go", "math_test.go"})
	compTampered := validator.Evaluate(baseline, auditTampered, &validator.TestRunSummary{
		Executed: 1, Skipped: 1, SkippedNames: []string{"demoval::TestAdd"},
		FormatOK: true, VetOK: true, RaceOK: true, BuildOK: true, ExitCode: 0, Simulated: true,
	}, nil)

	// 8 & 9. Armazenamento de evidências + metadados SQLite + relatório factual.
	report := validator.ValidationReport{
		RunID:        "val-demo-001",
		TaskID:       "demo-val-task",
		Objective:    "Demonstrar validação independente e detecção de adulterações",
		BaseCommit:   baseline.BaseCommit,
		GeneratedAt:  time.Now().UTC(),
		Audit:        auditTampered,
		CandidateRun: legitRun,
		Comparison:   compTampered,
	}
	bundle, err := validator.SaveEvidenceBundle(evidenceDir, report, baseline, 16*1024)
	if err != nil {
		fmt.Fprintf(stderr, "demo-validate save evidence: %v\n", err)
		return ExitError
	}
	_, verifyBundleErr := validator.VerifyEvidenceBundle(bundle.RunDir)

	store, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "demo-val"})
	if err != nil {
		fmt.Fprintf(stderr, "demo-validate open sqlite: %v\n", err)
		return ExitError
	}
	defer store.Close()
	_ = store.RecordValidationRun(ctx, storage.ValidationRunRecord{
		RunID:         report.RunID,
		TaskID:        report.TaskID,
		ProjectID:     "demoval",
		BaseCommit:    baseline.BaseCommit,
		CandidateHash: auditTampered.CandidateHash,
		Verdict:       string(compTampered.Verdict),
		BundleDir:     bundle.RunDir,
		ManifestHash:  bundle.Manifest.ManifestHash,
		Simulated:     legitRun.Simulated,
		Summary:       fmt.Sprintf("removed=%d skipped=%d protected=%d", len(compTampered.RemovedTests), len(compTampered.SkippedTests), len(compTampered.ProtectedFilesTouched)),
	})

	// 10. Adulteração do candidato após a validação -> hash vinculada invalida promoção.
	_ = os.WriteFile(filepath.Join(repoDir, "math.go"), []byte("package demoval\n\nfunc Add(a, b int) int { return 999 }\n"), 0o600)
	postEditErr := validator.VerifyCandidateUnchanged(ctx, repoDir, baseline.BaseCommit, auditTampered.CandidateHash)

	fmt.Fprintln(stdout, "=== Praxis Phase 1.4 — Demonstração de Validação Independente ===")
	fmt.Fprintf(stdout, "  1. Baseline capturada    : id=%s commit=%s tests_ast=%d\n", baseline.ID, baseline.BaseCommit[:8], len(baseline.TestInventory))
	fmt.Fprintf(stdout, "  2. Alteração legítima    : verdict=%s simulated_run=%v\n", compLegit.Verdict, legitRun.Simulated)
	fmt.Fprintf(stdout, "  3-5. Auditoria tampering : verdict=%s removed=%d skipped=%d protected=%d scope_violations=%d\n",
		compTampered.Verdict, len(compTampered.RemovedTests), len(compTampered.SkippedTests), len(compTampered.ProtectedFilesTouched), len(compTampered.ScopeViolations))
	fmt.Fprintf(stdout, "  6. Isolamento sandbox    : bwrap_functional=%v blocked_without_fallback=%v (verdict=%s)\n",
		isoProbe.BwrapFunctional, isolationBlocked, compBlocked.Verdict)
	fmt.Fprintf(stdout, "  8-9. Evidências + SQLite : manifest_hash=%s intact=%v\n", bundle.Manifest.ManifestHash[:12], verifyBundleErr == nil)
	fmt.Fprintf(stdout, "  10. Pós-validação edit   : rejected_tampered=%v (%v)\n", errors.Is(postEditErr, validator.ErrCandidateTampered), postEditErr != nil)
	fmt.Fprintf(stdout, "  Duração total demo       : %v\n", time.Since(start))
	return ExitOK
}
