package selfcycle

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"praxis/internal/isolation"
	"praxis/internal/validator"
)

func initDisposableGameMakerRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test Owner")
	run("config", "user.email", "owner@example.local")

	files := map[string]string{
		"Inaomi..yyp":                         `{"resourceType":"GMProject","name":"Inaomi"}` + "\n",
		"README.md":                           "# INAOMI Fixture\n",
		"objects/obj_player/Create_0.gml":     "hp = 100;\nspd = 4;\n",
		"objects/obj_player/obj_player.yy":    `{"resourceType":"GMObject","name":"obj_player"}` + "\n",
		"scripts/scr_combate/scr_combate.gml": "function dano(v) {\n    return v;\n}\n",
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	run("add", ".")
	run("commit", "-m", "baseline gamemaker fixture")
	return dir
}

func TestDocumentationProfile_CycleRecoveryPromotionAndProfileSwapRejection(t *testing.T) {
	ctx := context.Background()
	repo := initDisposableGameMakerRepo(t)
	supRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve supervisor root: %v", err)
	}
	tmp := t.TempDir()

	docContent := strings.Join([]string{
		"# Arquitetura Técnica — INAOMI",
		"",
		"## Visão Geral",
		"Projeto definido em `Inaomi..yyp` com jogador em `objects/obj_player/Create_0.gml#L1-L2` e combate em `scripts/scr_combate/scr_combate.gml:1-3`.",
		"",
		"## Limitações",
		"Análise estática sem execução do jogo.",
		"",
	}, "\n")

	// 1. Executa ciclo completo com perfil documentation criando novo arquivo docs/architecture.md.
	res, err := RunCycle(ctx, CycleRequest{
		SupervisorRoot:     supRoot,
		TargetRepoDir:      repo,
		ProjectID:          "inaomi-fixture",
		WorktreeBaseDir:    filepath.Join(tmp, "worktrees"),
		EvidenceDir:        filepath.Join(tmp, "evidence"),
		DBPath:             filepath.Join(tmp, "praxis.db"),
		TaskID:             "inaomi-doc-001",
		TaskTitle:          "Documentação de arquitetura do INAOMI",
		TaskObjective:      "Criar docs/architecture.md com referências verificáveis",
		AllowedScope:       []string{"docs/architecture.md"},
		ValidatorProfile:   validator.ProfileDocumentation,
		DocPolicy:          validator.DocValidationPolicy{RequireTitle: true, RequiredSections: []string{"Visão Geral", "Limitações"}},
		ProviderID:         "simulated-doc-implementer",
		RequiredIsolation:  isolation.LevelSandbox,
		CleanupWorktreeEnd: false,
		Implementer: func(_ context.Context, wt string) error {
			dst := filepath.Join(wt, "docs", "architecture.md")
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			return os.WriteFile(dst, []byte(docContent), 0o644)
		},
	})
	if err != nil {
		t.Fatalf("RunCycle(documentation) failed: %v", err)
	}
	if res.Report.Comparison.Verdict != validator.VerdictApprovedTechnical {
		t.Fatalf("expected approved_technical, got %s (reasons=%v)", res.Report.Comparison.Verdict, res.Report.Comparison.Reasons)
	}
	if res.Bundle.Manifest.Profile != validator.ProfileDocumentation {
		t.Fatalf("expected manifest profile documentation, got %q", res.Bundle.Manifest.Profile)
	}

	// 2. Promoção supervisionada no repositório descartável (incluindo novo arquivo não rastreado!).
	plan, err := InspectPromotionCandidate(ctx, PromotionRequest{
		TargetRepoDir:         repo,
		SourceEvidenceDir:     res.Bundle.RunDir,
		SourceWorktreeDir:     res.Workspace.WorktreePath,
		ExpectedManifestHash:  res.Bundle.Manifest.ManifestHash,
		ExpectedCandidateHash: res.Bundle.Manifest.CandidateHash,
		AllowedScope:          []string{"docs/architecture.md"},
		Approver:              "vini",
		ApprovalLedgerPath:    filepath.Join(tmp, "ledger.jsonl"),
	})
	if err != nil || !plan.Eligible {
		t.Fatalf("InspectPromotionCandidate failed: err=%v eligible=%v reasons=%v", err, plan.Eligible, plan.BlockingReasons)
	}
	if plan.Profile != validator.ProfileDocumentation {
		t.Fatalf("expected promotion plan profile documentation, got %q", plan.Profile)
	}

	promoRes, err := PromoteApprovedCandidate(ctx, PromotionRequest{
		TargetRepoDir:         repo,
		SourceEvidenceDir:     res.Bundle.RunDir,
		SourceWorktreeDir:     res.Workspace.WorktreePath,
		ExpectedManifestHash:  res.Bundle.Manifest.ManifestHash,
		ExpectedCandidateHash: res.Bundle.Manifest.CandidateHash,
		ExpectedDiffSHA256:    plan.DiffSHA256,
		AllowedScope:          []string{"docs/architecture.md"},
		Approver:              "vini",
		ApprovalLedgerPath:    filepath.Join(tmp, "ledger.jsonl"),
		CommitTitle:           "docs(inaomi): add architecture documentation",
		AuthorizePromotion:    true,
	})
	if err != nil || promoRes.ResultCommit == "" {
		t.Fatalf("PromoteApprovedCandidate failed: err=%v commit=%q", err, promoRes.ResultCommit)
	}
	if _, err := os.Stat(filepath.Join(repo, "docs", "architecture.md")); err != nil {
		t.Fatalf("expected docs/architecture.md promoted into disposable repo: %v", err)
	}

	// 3. Cenário de recuperação determinística: prepara um segundo repositório descartável
	// com evidência marcada como validation_failure (sem findings de auditoria) para testar
	// recuperação determinística + rejeição de troca de perfil na recuperação.
	repo2 := initDisposableGameMakerRepo(t)
	res2, err := RunCycle(ctx, CycleRequest{
		SupervisorRoot:     supRoot,
		TargetRepoDir:      repo2,
		ProjectID:          "inaomi-fixture",
		WorktreeBaseDir:    filepath.Join(tmp, "worktrees2"),
		EvidenceDir:        filepath.Join(tmp, "evidence2"),
		DBPath:             filepath.Join(tmp, "praxis2.db"),
		TaskID:             "inaomi-doc-002",
		TaskTitle:          "Documentação para recuperação",
		TaskObjective:      "Criar docs/architecture.md",
		AllowedScope:       []string{"docs/architecture.md"},
		ValidatorProfile:   validator.ProfileDocumentation,
		ProviderID:         "simulated-doc-implementer",
		RequiredIsolation:  isolation.LevelSandbox,
		CleanupWorktreeEnd: false,
		Implementer: func(_ context.Context, wt string) error {
			dst := filepath.Join(wt, "docs", "architecture.md")
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			return os.WriteFile(dst, []byte(docContent), 0o644)
		},
	})
	if err != nil {
		t.Fatalf("RunCycle 2 failed: %v", err)
	}

	// Cria um bundle sintético preservando o mesmo candidato, porém com verdict=rejected por falha
	// de validação/infraestrutura (0 findings de auditoria), simulando candidato elegível à recuperação.
	synthReport := res2.Report
	synthReport.Comparison.Verdict = validator.VerdictRejected
	synthReport.Comparison.Reasons = []string{"transient validation infrastructure failure"}
	synthReport.CandidateRun.TestStatus = validator.CheckInterrupted
	synthBundle, err := validator.SaveEvidenceBundle(filepath.Join(tmp, "evidence2-failed"), synthReport, res2.Baseline, validator.DefaultMaxEvidenceLogBytes)
	if err != nil {
		t.Fatalf("SaveEvidenceBundle synthetic failed: %v", err)
	}

	// 3a. Tentativa de trocar perfil durante recuperação (documentation -> go) DEVE ser bloqueada!
	_, swapErr := InspectRecoveryCandidate(ctx, RecoveryRequest{
		TargetRepoDir:        repo2,
		SourceEvidenceDir:    synthBundle.RunDir,
		SourceWorktreeDir:    res2.Workspace.WorktreePath,
		ExpectedManifestHash: synthBundle.Manifest.ManifestHash,
		AllowedScope:         []string{"docs/architecture.md"},
		ValidatorProfile:     validator.ProfileGo,
	})
	if swapErr == nil || !strings.Contains(swapErr.Error(), "perfil de validação incompatível") {
		t.Fatalf("expected profile swap rejection during recovery, got: %v", swapErr)
	}

	// 3b. Recuperação determinística com o perfil original (documentation) DEVE passar e gerar approved_technical!
	recPlan, err := InspectRecoveryCandidate(ctx, RecoveryRequest{
		TargetRepoDir:        repo2,
		SourceEvidenceDir:    synthBundle.RunDir,
		SourceWorktreeDir:    res2.Workspace.WorktreePath,
		ExpectedManifestHash: synthBundle.Manifest.ManifestHash,
		AllowedScope:         []string{"docs/architecture.md"},
		ValidatorProfile:     validator.ProfileDocumentation,
	})
	if err != nil || !recPlan.Eligible {
		t.Fatalf("InspectRecoveryCandidate(documentation) failed: err=%v eligible=%v reasons=%v", err, recPlan.Eligible, recPlan.BlockingReasons)
	}

	recRes, err := RunDeterministicRecovery(ctx, RecoveryRequest{
		SupervisorRoot:       supRoot,
		TargetRepoDir:        repo2,
		SourceEvidenceDir:    synthBundle.RunDir,
		SourceWorktreeDir:    res2.Workspace.WorktreePath,
		ExpectedManifestHash: synthBundle.Manifest.ManifestHash,
		ExpectedDiffSHA256:   recPlan.Provenance.RecoveredDiffSHA256,
		AllowedScope:         []string{"docs/architecture.md"},
		ValidatorProfile:     validator.ProfileDocumentation,
		WorktreeBaseDir:      filepath.Join(tmp, "worktrees-rec"),
		EvidenceDir:          filepath.Join(tmp, "evidence-rec"),
		DBPath:               filepath.Join(tmp, "praxis-rec.db"),
		OwnerAuthorized:      true,
		RequiredIsolation:    isolation.LevelSandbox,
	})
	if err != nil {
		t.Fatalf("RunDeterministicRecovery(documentation) failed: %v", err)
	}
	if recRes.Cycle.Report.Comparison.Verdict != validator.VerdictApprovedTechnical {
		raw, _ := json.MarshalIndent(recRes.Cycle.Report.Comparison, "", "  ")
		t.Fatalf("expected approved_technical after deterministic recovery, got:\n%s", string(raw))
	}
	if !recRes.Plan.Provenance.HistoricalEvidenceIntact {
		t.Fatalf("expected historical evidence to remain intact")
	}
	if recRes.Cycle.Baseline.DocPolicy == nil {
		t.Fatalf("expected recovered baseline to preserve DocPolicy")
	}

	// 4. Verifica que exportWorkspaceWithoutGit exclui arquivos ignorados/não rastreados em repositórios Git.
	_ = os.WriteFile(filepath.Join(repo2, ".gitignore"), []byte("projeto_contexto_gml.txt\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo2, "projeto_contexto_gml.txt"), []byte("privado\n"), 0o644)
	exportDst := filepath.Join(tmp, "exported-git-only")
	if err := exportWorkspaceWithoutGit(repo2, exportDst); err != nil {
		t.Fatalf("exportWorkspaceWithoutGit failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(exportDst, "projeto_contexto_gml.txt")); !os.IsNotExist(err) {
		t.Fatalf("ignored/untracked file projeto_contexto_gml.txt must NOT be exported")
	}
	if _, err := os.Stat(filepath.Join(exportDst, "Inaomi..yyp")); err != nil {
		t.Fatalf("tracked file Inaomi..yyp must be exported: %v", err)
	}

	// 5. Verifica que validateCyclePathBoundaries detecta sobreposição através de symlink.
	symlinkRepo := filepath.Join(tmp, "repo-link")
	if err := os.Symlink(repo2, symlinkRepo); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := validateCyclePathBoundaries(supRoot, symlinkRepo, filepath.Join(repo2, "wt"), filepath.Join(tmp, "ev")); err == nil {
		t.Fatalf("expected boundary violation when worktree_base overlaps canonical target repo via symlink")
	}
}
