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

	"praxis/internal/validator"
)

func createSyntheticApprovedCandidate(t *testing.T, verdict validator.Verdict) (repoDir, wtDir, evDir, manifestHash, candidateHash, diffSHA string) {
	t.Helper()
	repoDir = setupMinimalSelfRepo(t)
	tmp := t.TempDir()
	wtDir = filepath.Join(tmp, "self-task-appr-a1")

	baseOut, err := runGitInDir(context.Background(), repoDir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	baseCommit := strings.TrimSpace(string(baseOut))

	cmd := exec.Command("git", "worktree", "add", "--detach", wtDir, baseCommit)
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v (%s)", err, string(out))
	}

	vPath := filepath.Join(wtDir, "internal/version/version.go")
	rawV, _ := os.ReadFile(vPath)
	rawV = append(rawV, []byte("\nfunc (i Info) Short() string {\n\treturn fmt.Sprintf(\"%s@%s\", i.Version, i.Commit)\n}\n")...)
	_ = os.WriteFile(vPath, rawV, 0o600)

	tPath := filepath.Join(wtDir, "internal/version/version_test.go")
	rawT, _ := os.ReadFile(tPath)
	rawT = append(rawT, []byte("\nfunc TestInfoShort(t *testing.T) {\n\tinfo := Info{Version: \"0.1.0\", Commit: \"abc\"}\n\tif got := info.Short(); got != \"0.1.0@abc\" {\n\t\tt.Fatalf(\"got %q\", got)\n\t}\n}\n")...)
	_ = os.WriteFile(tPath, rawT, 0o600)

	baseline, err := validator.CaptureBaseline(context.Background(), validator.BaselineOptions{TaskID: "self-task-appr", RepoDir: repoDir})
	if err != nil {
		t.Fatalf("CaptureBaseline: %v", err)
	}
	auditRep, err := validator.AuditCandidate(context.Background(), baseline, wtDir, FirstRealContributionAllowedScope)
	if err != nil {
		t.Fatalf("AuditCandidate: %v", err)
	}

	valRep := validator.ValidationReport{
		RunID:       "val-self-task-appr-1",
		TaskID:      "self-task-appr",
		Objective:   "Synthetic approved candidate for promotion tests",
		ProviderID:  "antigravity-cli",
		BaseCommit:  baseCommit,
		GeneratedAt: time.Now().UTC(),
		Audit:       auditRep,
		CandidateRun: &validator.TestRunSummary{
			Executed:     2,
			Passed:       2,
			FormatStatus: validator.CheckPassed,
			VetStatus:    validator.CheckPassed,
			TestStatus:   validator.CheckPassed,
			RaceStatus:   validator.CheckPassed,
			BuildStatus:  validator.CheckPassed,
			FormatOK:     true,
			VetOK:        true,
			RaceOK:       true,
			BuildOK:      true,
			ExitCode:     0,
			Simulated:    false,
		},
		Comparison: validator.Comparison{
			Verdict: verdict,
			Reasons: []string{"independent validation passed with zero objective violations"},
		},
	}

	bundle, err := validator.SaveEvidenceBundle(filepath.Join(tmp, "evidence"), valRep, baseline, 0)
	if err != nil {
		t.Fatalf("SaveEvidenceBundle: %v", err)
	}
	evDir = bundle.RunDir
	manifestHash = bundle.Manifest.ManifestHash
	candidateHash = bundle.Manifest.CandidateHash

	plan, err := InspectPromotionCandidate(context.Background(), PromotionRequest{
		TargetRepoDir:        repoDir,
		SourceEvidenceDir:    evDir,
		SourceWorktreeDir:    wtDir,
		ExpectedManifestHash: manifestHash,
		AllowedScope:         FirstRealContributionAllowedScope,
	})
	if verdict == validator.VerdictApprovedTechnical && err != nil {
		t.Fatalf("initial InspectPromotionCandidate failed: %v", err)
	}
	diffSHA = plan.DiffSHA256
	return repoDir, wtDir, evDir, manifestHash, candidateHash, diffSHA
}

func TestSupervisedPromotion_AllSecurityScenarios(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1. Aprovação legítima, preservação de proveniência e bloqueio de reutilização
	t.Run("legitimate_approval_preserves_provenance_and_blocks_reuse", func(t *testing.T) {
		repoDir, wtDir, evDir, manHash, candHash, diffSHA := createSyntheticApprovedCandidate(t, validator.VerdictApprovedTechnical)
		ledger := filepath.Join(t.TempDir(), "promotion-ledger.json")

		res, err := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: candHash,
			ExpectedDiffSHA256:    diffSHA,
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "owner-vini",
			ApprovalLedgerPath:    ledger,
			CommitTitle:           "feat(version): add Info.Short and TestInfoShort",
			AuthorizePromotion:    true,
		})
		if err != nil {
			t.Fatalf("PromoteApprovedCandidate failed: %v", err)
		}
		if res.ResultCommit == "" || res.Approval.ApprovalHash == "" || res.Approval.ApprovedBy != "owner-vini" {
			t.Fatalf("unexpected promotion result: %+v", res)
		}

		// Verifica trailers de proveniência no commit resultante
		logBytes, err := runGitInDir(ctx, repoDir, "log", "-1", "--pretty=%B")
		if err != nil {
			t.Fatalf("git log -1: %v", err)
		}
		commitMsg := string(logBytes)
		for _, want := range []string{
			"Praxis-Task: self-task-appr",
			"Praxis-Manifest-Hash: " + manHash,
			"Praxis-Candidate-Hash: " + candHash,
			"Praxis-Diff-SHA256: " + diffSHA,
			"Praxis-Approved-By: owner-vini",
			"Praxis-Approval-Hash: " + res.Approval.ApprovalHash,
			"Praxis-Origin: real_agent/antigravity-cli",
		} {
			if !strings.Contains(commitMsg, want) {
				t.Fatalf("commit message missing provenance %q:\n%s", want, commitMsg)
			}
		}

		// Tentativa de reutilização da mesma aprovação é bloqueada (ledger + baseline)
		_, reuseErr := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: candHash,
			ExpectedDiffSHA256:    diffSHA,
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "owner-vini",
			ApprovalLedgerPath:    ledger,
			AuthorizePromotion:    true,
		})
		if !errors.Is(reuseErr, ErrPromotionBlocked) || !strings.Contains(reuseErr.Error(), "já foi consumido") {
			t.Fatalf("expected ErrPromotionBlocked with reuse detection, got %v", reuseErr)
		}
	})

	// 2. Ausência de aprovação bloqueia fail-closed
	t.Run("missing_approval_blocked", func(t *testing.T) {
		repoDir, wtDir, evDir, manHash, candHash, diffSHA := createSyntheticApprovedCandidate(t, validator.VerdictApprovedTechnical)
		_, err := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: candHash,
			ExpectedDiffSHA256:    diffSHA,
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "",
			AuthorizePromotion:    false,
		})
		if !errors.Is(err, ErrPromotionBlocked) {
			t.Fatalf("expected ErrPromotionBlocked without approval, got %v", err)
		}
	})

	// 3. Aprovação vinculada a outro candidato (candidate_hash ou diff_sha256 divergente)
	t.Run("mismatched_candidate_or_diff_blocked", func(t *testing.T) {
		repoDir, wtDir, evDir, manHash, _, diffSHA := createSyntheticApprovedCandidate(t, validator.VerdictApprovedTechnical)
		_, err := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: "other-candidate-hash",
			ExpectedDiffSHA256:    diffSHA,
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "owner-vini",
			AuthorizePromotion:    true,
		})
		if !errors.Is(err, ErrPromotionBlocked) {
			t.Fatalf("expected ErrPromotionBlocked for mismatched candidate_hash, got %v", err)
		}
	})

	// 4. Adulteração de evidências bloqueia fail-closed
	t.Run("tampered_evidence_blocked", func(t *testing.T) {
		repoDir, wtDir, evDir, manHash, candHash, diffSHA := createSyntheticApprovedCandidate(t, validator.VerdictApprovedTechnical)
		_ = os.WriteFile(filepath.Join(evDir, "report.md"), []byte("TAMPERED"), 0o600)
		_, err := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: candHash,
			ExpectedDiffSHA256:    diffSHA,
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "owner-vini",
			AuthorizePromotion:    true,
		})
		if !errors.Is(err, ErrPromotionBlocked) {
			t.Fatalf("expected ErrPromotionBlocked for tampered evidence, got %v", err)
		}
	})

	// 5. Alteração do candidato após validação/aprovação bloqueia fail-closed
	t.Run("candidate_modified_after_validation_blocked", func(t *testing.T) {
		repoDir, wtDir, evDir, manHash, candHash, diffSHA := createSyntheticApprovedCandidate(t, validator.VerdictApprovedTechnical)
		vPath := filepath.Join(wtDir, "internal/version/version.go")
		raw, _ := os.ReadFile(vPath)
		_ = os.WriteFile(vPath, append(raw, []byte("// post-validation tamper\n")...), 0o600)

		_, err := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: candHash,
			ExpectedDiffSHA256:    diffSHA,
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "owner-vini",
			AuthorizePromotion:    true,
		})
		if !errors.Is(err, ErrPromotionBlocked) {
			t.Fatalf("expected ErrPromotionBlocked for post-validation candidate change, got %v", err)
		}
	})

	// 6. Baseline incompatível bloqueia fail-closed
	t.Run("incompatible_baseline_blocked", func(t *testing.T) {
		repoDir, wtDir, evDir, manHash, candHash, diffSHA := createSyntheticApprovedCandidate(t, validator.VerdictApprovedTechnical)
		_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# moved main ahead\n"), 0o600)
		_, _ = runGitInDir(ctx, repoDir, "add", "README.md")
		_, _ = runGitInDir(ctx, repoDir, "commit", "-m", "advance main")

		_, err := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: candHash,
			ExpectedDiffSHA256:    diffSHA,
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "owner-vini",
			AuthorizePromotion:    true,
		})
		if !errors.Is(err, ErrPromotionBlocked) || !strings.Contains(err.Error(), "baseline incompatível") {
			t.Fatalf("expected ErrPromotionBlocked for incompatible baseline, got %v", err)
		}
	})

	// 7. Tentativa de promoção fora do escopo e working tree sujo bloqueiam fail-closed
	t.Run("out_of_scope_and_dirty_main_blocked", func(t *testing.T) {
		repoDir, wtDir, evDir, manHash, candHash, diffSHA := createSyntheticApprovedCandidate(t, validator.VerdictApprovedTechnical)
		_, errScope := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: candHash,
			ExpectedDiffSHA256:    diffSHA,
			AllowedScope:          []string{"internal/version/version.go"}, // omite version_test.go
			Approver:              "owner-vini",
			AuthorizePromotion:    true,
		})
		if !errors.Is(errScope, ErrPromotionBlocked) || !strings.Contains(errScope.Error(), "fora do escopo") {
			t.Fatalf("expected ErrPromotionBlocked for out-of-scope file, got %v", errScope)
		}

		// Working tree principal sujo
		_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("dirty\n"), 0o600)
		_, errDirty := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: candHash,
			ExpectedDiffSHA256:    diffSHA,
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "owner-vini",
			AuthorizePromotion:    true,
		})
		if !errors.Is(errDirty, ErrPromotionBlocked) || !strings.Contains(errDirty.Error(), "não está limpo") {
			t.Fatalf("expected ErrPromotionBlocked for dirty main repo, got %v", errDirty)
		}
	})

	// 8. Candidato não aprovado tecnicamente bloqueia fail-closed
	t.Run("non_approved_candidate_blocked", func(t *testing.T) {
		repoDir, wtDir, evDir, manHash, candHash, _ := createSyntheticApprovedCandidate(t, validator.VerdictRejected)
		_, err := PromoteApprovedCandidate(ctx, PromotionRequest{
			TargetRepoDir:         repoDir,
			SourceEvidenceDir:     evDir,
			SourceWorktreeDir:     wtDir,
			ExpectedManifestHash:  manHash,
			ExpectedCandidateHash: candHash,
			ExpectedDiffSHA256:    "any",
			AllowedScope:          FirstRealContributionAllowedScope,
			Approver:              "owner-vini",
			AuthorizePromotion:    true,
		})
		if !errors.Is(err, ErrPromotionBlocked) {
			t.Fatalf("expected ErrPromotionBlocked for rejected verdict, got %v", err)
		}
	})
}
