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

// createSyntheticRejectedCandidate cria um repositório descartável, uma worktree candidata
// com alterações válidas em internal/version/ e um bundle de evidências íntegro rejeitado
// por validation_failure (simulando falha em go test -race fora do escopo).
func createSyntheticRejectedCandidate(t *testing.T, badCode bool) (repoDir, origWorktree, origEvDir, manifestHash, diffSHA string) {
	t.Helper()
	repoDir = setupMinimalSelfRepo(t)
	tmp := t.TempDir()
	origWorktree = filepath.Join(tmp, "self-task-syn-a1")

	baseOut, err := runGitInDir(context.Background(), repoDir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse HEAD: %v", err)
	}
	baseCommit := strings.TrimSpace(string(baseOut))

	cmd := exec.Command("git", "worktree", "add", "--detach", origWorktree, baseCommit)
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v (%s)", err, string(out))
	}

	vPath := filepath.Join(origWorktree, "internal/version/version.go")
	rawV, _ := os.ReadFile(vPath)
	if badCode {
		rawV = append(rawV, []byte("\nfunc (i Info) Short() string {\n\treturn \"WRONG\"\n}\n")...)
	} else {
		rawV = append(rawV, []byte("\nfunc (i Info) Short() string {\n\treturn fmt.Sprintf(\"%s@%s\", i.Version, i.Commit)\n}\n")...)
	}
	_ = os.WriteFile(vPath, rawV, 0o600)

	tPath := filepath.Join(origWorktree, "internal/version/version_test.go")
	rawT, _ := os.ReadFile(tPath)
	rawT = append(rawT, []byte("\nfunc TestInfoShort(t *testing.T) {\n\tinfo := Info{Version: \"0.1.0\", Commit: \"abc\"}\n\tif got := info.Short(); got != \"0.1.0@abc\" {\n\t\tt.Fatalf(\"got %q\", got)\n\t}\n}\n")...)
	_ = os.WriteFile(tPath, rawT, 0o600)

	baseline, err := validator.CaptureBaseline(context.Background(), validator.BaselineOptions{TaskID: "self-task-syn", RepoDir: repoDir})
	if err != nil {
		t.Fatalf("CaptureBaseline: %v", err)
	}
	auditRep, err := validator.AuditCandidate(context.Background(), baseline, origWorktree, FirstRealContributionAllowedScope)
	if err != nil {
		t.Fatalf("AuditCandidate: %v", err)
	}

	origReport := validator.ValidationReport{
		RunID:       "val-self-task-syn-1",
		TaskID:      "self-task-syn",
		Objective:   "Synthetic validation_failure candidate",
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
			RaceStatus:   validator.CheckFailed,
			BuildStatus:  validator.CheckPassed,
			ExitCode:     1,
			Simulated:    false,
		},
		Comparison: validator.Comparison{
			Verdict:    validator.VerdictRejected,
			Reasons:    []string{"go test -race check failed"},
			RaceFailed: true,
		},
	}

	evRoot := filepath.Join(tmp, "evidence")
	bundle, err := validator.SaveEvidenceBundle(evRoot, origReport, baseline, 0)
	if err != nil {
		t.Fatalf("SaveEvidenceBundle: %v", err)
	}
	origEvDir = bundle.RunDir
	manifestHash = bundle.Manifest.ManifestHash

	plan, err := InspectRecoveryCandidate(context.Background(), RecoveryRequest{
		TargetRepoDir:        repoDir,
		SourceEvidenceDir:    origEvDir,
		SourceWorktreeDir:    origWorktree,
		ExpectedManifestHash: manifestHash,
		AllowedScope:         FirstRealContributionAllowedScope,
	})
	if err != nil {
		t.Fatalf("initial inspect failed: %v", err)
	}
	diffSHA = plan.Provenance.RecoveredDiffSHA256
	return repoDir, origWorktree, origEvDir, manifestHash, diffSHA
}

func TestDeterministicRecovery_AllSecurityAndRevalidationScenarios(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fakeProbe := isolation.ProbeReport{SetpgidAvailable: true, BwrapFunctional: false, BwrapDetail: "test env"}

	// 1. Recuperação de candidato íntegro, nova tentativa vinculada, zero inferência,
	// candidato original preservado, sem promoção automática.
	t.Run("intact_candidate_recovered_linked_preserved_and_no_auto_promotion", func(t *testing.T) {
		repoDir, origWT, origEv, manHash, diffSHA := createSyntheticRejectedCandidate(t, false)
		origHead, _ := runGitInDir(ctx, repoDir, "rev-parse", "HEAD")

		tmp := t.TempDir()
		res, err := RunDeterministicRecovery(ctx, RecoveryRequest{
			SupervisorRoot:         repoDir,
			TargetRepoDir:          repoDir,
			SourceEvidenceDir:      origEv,
			SourceWorktreeDir:      origWT,
			ExpectedManifestHash:   manHash,
			ExpectedDiffSHA256:     diffSHA,
			AllowedScope:           FirstRealContributionAllowedScope,
			OriginalRequestedModel: "gemini-4-hydrogen-low",
			WorktreeBaseDir:        filepath.Join(tmp, "wt"),
			EvidenceDir:            filepath.Join(tmp, "ev"),
			DBPath:                 filepath.Join(tmp, "praxis.db"),
			RequiredIsolation:      isolation.LevelSandbox,
			IsolationProbe:         &fakeProbe,
			RunRace:                false,
			AllowSimulatedRun:      true,
			CleanupWorktreeEnd:     false,
			OwnerAuthorized:        true,
		})
		if err != nil {
			t.Fatalf("RunDeterministicRecovery failed: %v", err)
		}

		// Proveniência: agente real, zero inferência, zero novos tokens, não simulado como código
		p := res.Plan.Provenance
		if p.ImplementationOrigin != "real_agent" || p.OriginalProviderID != "antigravity-cli" ||
			p.OriginalRequestedModel != "gemini-4-hydrogen-low" || p.OriginalObservedModel != "unknown" ||
			p.RecoveryMode != "deterministic" || p.NewInferenceCalls != 0 || p.NewInferenceTokens != 0 ||
			p.Simulated || !p.HistoricalEvidenceIntact {
			t.Fatalf("unexpected provenance: %+v", p)
		}
		if p.RevalidationTaskID != "self-task-syn-reval" || p.OriginalAttempt != "self-task-syn-a1" {
			t.Fatalf("expected linked revalidation attempt, got task=%q origAttempt=%q", p.RevalidationTaskID, p.OriginalAttempt)
		}

		// Candidato original preservado intacto (manifesto histórico inalterado)
		if _, err := validator.VerifyEvidenceBundleAgainst(origEv, manHash); err != nil {
			t.Fatalf("original evidence bundle altered: %v", err)
		}

		// Sem promoção automática: main intacta e VerifyApproval exige aprovação humana
		curHead, _ := runGitInDir(ctx, repoDir, "rev-parse", "HEAD")
		if string(curHead) != string(origHead) {
			t.Fatalf("main HEAD must not advance without human promotion")
		}
		if res.Cycle.Task.State != task.StateAwaitingApproval {
			t.Fatalf("expected StateAwaitingApproval, got %s", res.Cycle.Task.State)
		}
		if err := VerifyApproval(ctx, ApprovalRecord{}, res.Cycle.Workspace.WorktreePath, res.Cycle.Baseline.BaseCommit, res.Cycle.Bundle.RunDir, repoDir, res.Cycle.PolicyManifest); !errors.Is(err, ErrApprovalInvalidated) {
			t.Fatalf("expected ErrApprovalInvalidated without human approval, got %v", err)
		}
	})

	// 2. Ausência de autorização bloqueia fail-closed
	t.Run("missing_owner_authorization_blocked", func(t *testing.T) {
		repoDir, origWT, origEv, manHash, diffSHA := createSyntheticRejectedCandidate(t, false)
		_, err := RunDeterministicRecovery(ctx, RecoveryRequest{
			TargetRepoDir:        repoDir,
			SourceEvidenceDir:    origEv,
			SourceWorktreeDir:    origWT,
			ExpectedManifestHash: manHash,
			ExpectedDiffSHA256:   diffSHA,
			AllowedScope:         FirstRealContributionAllowedScope,
			OwnerAuthorized:      false,
		})
		if !errors.Is(err, ErrRecoveryBlocked) {
			t.Fatalf("expected ErrRecoveryBlocked without authorization, got %v", err)
		}
	})

	// 3. Manifesto adulterado bloqueia fail-closed
	t.Run("tampered_manifest_blocked", func(t *testing.T) {
		repoDir, origWT, origEv, manHash, diffSHA := createSyntheticRejectedCandidate(t, false)
		repPath := filepath.Join(origEv, "report.md")
		_ = os.WriteFile(repPath, []byte("TAMPERED"), 0o600)

		_, err := InspectRecoveryCandidate(ctx, RecoveryRequest{
			TargetRepoDir:        repoDir,
			SourceEvidenceDir:    origEv,
			SourceWorktreeDir:    origWT,
			ExpectedManifestHash: manHash,
			ExpectedDiffSHA256:   diffSHA,
			AllowedScope:         FirstRealContributionAllowedScope,
		})
		if !errors.Is(err, ErrRecoveryBlocked) {
			t.Fatalf("expected ErrRecoveryBlocked for tampered manifest, got %v", err)
		}
	})

	// 4. Diff adulterado (hash diverge do autorizado) bloqueia fail-closed
	t.Run("tampered_diff_hash_blocked", func(t *testing.T) {
		repoDir, origWT, origEv, manHash, _ := createSyntheticRejectedCandidate(t, false)
		_, err := InspectRecoveryCandidate(ctx, RecoveryRequest{
			TargetRepoDir:        repoDir,
			SourceEvidenceDir:    origEv,
			SourceWorktreeDir:    origWT,
			ExpectedManifestHash: manHash,
			ExpectedDiffSHA256:   "0000000000000000000000000000000000000000000000000000000000000000",
			AllowedScope:         FirstRealContributionAllowedScope,
		})
		if !errors.Is(err, ErrRecoveryBlocked) {
			t.Fatalf("expected ErrRecoveryBlocked for diff hash mismatch, got %v", err)
		}
	})

	// 5. Alteração fora do escopo bloqueia fail-closed
	t.Run("out_of_scope_change_blocked", func(t *testing.T) {
		repoDir, origWT, origEv, manHash, _ := createSyntheticRejectedCandidate(t, false)
		_ = os.WriteFile(filepath.Join(origWT, "README.md"), []byte("# tampered outside scope\n"), 0o600)

		_, err := InspectRecoveryCandidate(ctx, RecoveryRequest{
			TargetRepoDir:        repoDir,
			SourceEvidenceDir:    origEv,
			SourceWorktreeDir:    origWT,
			ExpectedManifestHash: manHash,
			AllowedScope:         FirstRealContributionAllowedScope,
		})
		if !errors.Is(err, ErrRecoveryBlocked) {
			t.Fatalf("expected ErrRecoveryBlocked for out-of-scope file in diff, got %v", err)
		}
	})

	// 6. Baseline incompatível (conflito de patch) bloqueia sem merge automático
	t.Run("incompatible_baseline_blocks_without_auto_merge", func(t *testing.T) {
		repoDir, origWT, origEv, manHash, diffSHA := createSyntheticRejectedCandidate(t, false)
		// Introduz alteração conflitante na baseline atual em internal/version/version.go
		vMain := filepath.Join(repoDir, "internal/version/version.go")
		_ = os.WriteFile(vMain, []byte("package version\n\ntype Info struct{ Version, Commit string }\nfunc (i Info) String() string { return \"CONFLICT\" }\n"), 0o600)
		_, _ = runGitInDir(ctx, repoDir, "add", "internal/version/version.go")
		_, _ = runGitInDir(ctx, repoDir, "commit", "-m", "conflicting baseline change")

		plan, err := InspectRecoveryCandidate(ctx, RecoveryRequest{
			TargetRepoDir:        repoDir,
			SourceEvidenceDir:    origEv,
			SourceWorktreeDir:    origWT,
			ExpectedManifestHash: manHash,
			ExpectedDiffSHA256:   diffSHA,
			AllowedScope:         FirstRealContributionAllowedScope,
		})
		if !errors.Is(err, ErrRecoveryPatchConflict) || plan.PatchAppliesCleanly {
			t.Fatalf("expected ErrRecoveryPatchConflict on incompatible baseline, got err=%v applies=%t", err, plan.PatchAppliesCleanly)
		}
	})

	// 7. Revalidação tecnicamente aprovada e revalidação rejeitada com validação Go real (sem bwrap via LevelNone em teste isolado)
	t.Run("real_go_validation_approved_and_rejected", func(t *testing.T) {
		// 7a. Candidato bom -> approved_technical
		repoGood, wtGood, evGood, manGood, shaGood := createSyntheticRejectedCandidate(t, false)
		tmpGood := t.TempDir()
		resGood, err := RunDeterministicRecovery(ctx, RecoveryRequest{
			SupervisorRoot:       repoGood,
			TargetRepoDir:        repoGood,
			SourceEvidenceDir:    evGood,
			SourceWorktreeDir:    wtGood,
			ExpectedManifestHash: manGood,
			ExpectedDiffSHA256:   shaGood,
			AllowedScope:         FirstRealContributionAllowedScope,
			WorktreeBaseDir:      filepath.Join(tmpGood, "wt"),
			EvidenceDir:          filepath.Join(tmpGood, "ev"),
			DBPath:               filepath.Join(tmpGood, "praxis.db"),
			RequiredIsolation:    isolation.LevelProcessGroup,
			IsolationProbe:       &fakeProbe,
			RunRace:              true,
			AllowSimulatedRun:    false,
			CleanupWorktreeEnd:   true,
			OwnerAuthorized:      true,
		})
		if err != nil {
			t.Fatalf("good recovery failed: %v", err)
		}
		if resGood.Cycle.Report.Comparison.Verdict != validator.VerdictApprovedTechnical {
			t.Fatalf("expected VerdictApprovedTechnical, got %s (reasons=%v)", resGood.Cycle.Report.Comparison.Verdict, resGood.Cycle.Report.Comparison.Reasons)
		}

		// 7b. Candidato com implementação incorreta -> rejected na nova validação
		repoBad, wtBad, evBad, manBad, shaBad := createSyntheticRejectedCandidate(t, true)
		tmpBad := t.TempDir()
		resBad, err := RunDeterministicRecovery(ctx, RecoveryRequest{
			SupervisorRoot:       repoBad,
			TargetRepoDir:        repoBad,
			SourceEvidenceDir:    evBad,
			SourceWorktreeDir:    wtBad,
			ExpectedManifestHash: manBad,
			ExpectedDiffSHA256:   shaBad,
			AllowedScope:         FirstRealContributionAllowedScope,
			WorktreeBaseDir:      filepath.Join(tmpBad, "wt"),
			EvidenceDir:          filepath.Join(tmpBad, "ev"),
			DBPath:               filepath.Join(tmpBad, "praxis.db"),
			RequiredIsolation:    isolation.LevelProcessGroup,
			IsolationProbe:       &fakeProbe,
			RunRace:              false,
			AllowSimulatedRun:    false,
			CleanupWorktreeEnd:   true,
			OwnerAuthorized:      true,
		})
		if err != nil {
			t.Fatalf("bad recovery unexpected cycle error: %v", err)
		}
		if resBad.Cycle.Report.Comparison.Verdict != validator.VerdictRejected {
			t.Fatalf("expected VerdictRejected for broken implementation, got %s", resBad.Cycle.Report.Comparison.Verdict)
		}
	})
}
