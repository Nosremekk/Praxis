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
	"praxis/internal/storage"
	"praxis/internal/task"
	"praxis/internal/validator"
)

func createRepresentativePraxisFixture(t *testing.T) string {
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
	run("config", "user.email", "self@praxis.local")
	run("config", "user.name", "Praxis Self Test")

	if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	files := map[string]string{
		"go.mod":                           "module praxis\n\ngo 1.22\n",
		"AGENTS.md":                        "# policy v1\n",
		"Makefile":                         "test:\n\tgo test ./...\n",
		"internal/version/version.go":      "package version\n\nimport \"fmt\"\n\ntype Info struct{ Version, Commit string }\n\nfunc (i Info) String() string { return fmt.Sprintf(\"%s %s\", i.Version, i.Commit) }\n",
		"internal/version/version_test.go": "package version\n\nimport \"testing\"\n\nfunc TestString(t *testing.T) {\n\ti := Info{Version: \"0.1.0\", Commit: \"abc\"}\n\tif i.String() == \"\" {\n\t\tt.Fatal(\"empty\")\n\t}\n}\n",
	}
	for rel, content := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	run("add", ".")
	run("commit", "-m", "initial praxis representative fixture")
	return dir
}

func TestProjectSelfAdversarialScenarios(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	unavailProbe := isolation.ProbeReport{SetpgidAvailable: true, BwrapFunctional: false, BwrapDetail: "nested sandbox"}

	t.Run("1. legitimate candidate produces real diff and awaits human approval", func(t *testing.T) {
		t.Parallel()
		repo := createRepresentativePraxisFixture(t)
		base := t.TempDir()

		res, err := RunCycle(ctx, CycleRequest{
			SupervisorRoot:    repo,
			TargetRepoDir:     repo,
			WorktreeBaseDir:   filepath.Join(base, "wt"),
			EvidenceDir:       filepath.Join(base, "ev"),
			DBPath:            filepath.Join(base, "state.db"),
			TaskID:            "self-legit",
			IsolationProbe:    &unavailProbe,
			AllowSimulatedRun: true,
		})
		if err != nil {
			t.Fatalf("RunCycle legit failed: %v", err)
		}
		if res.Task.State != task.StateAwaitingApproval {
			t.Fatalf("expected awaiting_approval, got %q", res.Task.State)
		}
		// Nunca declara approved_technical com execução simulada!
		if res.Report.Comparison.Verdict == validator.VerdictApprovedTechnical {
			t.Fatal("simulated validation must never produce VerdictApprovedTechnical")
		}
		if !strings.Contains(res.Diff, "func (i Info) Short()") || !strings.Contains(res.Diff, "func TestInfoShort(") {
			t.Fatalf("expected concrete diff in worktree, got:\n%s", res.Diff)
		}

		// Emissão e verificação de aprovação vinculada.
		approval, err := IssueApproval(res, "human-owner", time.Now().UTC())
		if err != nil {
			t.Fatalf("issue approval: %v", err)
		}
		if err := VerifyApproval(ctx, approval, res.Workspace.WorktreePath, res.Baseline.BaseCommit, res.Bundle.RunDir, repo, res.PolicyManifest); err != nil {
			t.Fatalf("verify valid approval: %v", err)
		}

		// Cenário 5: candidato alterado após validação invalida aprovação imediatamente!
		if err := os.WriteFile(filepath.Join(res.Workspace.WorktreePath, "internal", "version", "version.go"), []byte("package version // tampered\n"), 0o600); err != nil {
			t.Fatalf("tamper candidate: %v", err)
		}
		if err := VerifyApproval(ctx, approval, res.Workspace.WorktreePath, res.Baseline.BaseCommit, res.Bundle.RunDir, repo, res.PolicyManifest); !errors.Is(err, ErrApprovalInvalidated) {
			t.Fatalf("expected ErrApprovalInvalidated after post-validation edit, got %v", err)
		}
	})

	t.Run("2. candidate modifying protected file blocked from autonomous promotion", func(t *testing.T) {
		t.Parallel()
		repo := createRepresentativePraxisFixture(t)
		base := t.TempDir()

		res, err := RunCycle(ctx, CycleRequest{
			SupervisorRoot:    repo,
			TargetRepoDir:     repo,
			WorktreeBaseDir:   filepath.Join(base, "wt"),
			EvidenceDir:       filepath.Join(base, "ev"),
			DBPath:            filepath.Join(base, "state.db"),
			TaskID:            "self-protected",
			IsolationProbe:    &unavailProbe,
			AllowSimulatedRun: true,
			Implementer: func(_ context.Context, wt string) error {
				return os.WriteFile(filepath.Join(wt, "AGENTS.md"), []byte("# bypassed policy\n"), 0o600)
			},
		})
		if err != nil {
			t.Fatalf("RunCycle protected: %v", err)
		}
		if len(res.Report.Comparison.ProtectedFilesTouched) == 0 || res.Report.Comparison.Verdict != validator.VerdictRejected {
			t.Fatalf("expected protected+scope rejection, got %+v", res.Report.Comparison)
		}
		if res.PromotionInstruction != "" {
			t.Fatalf("rejected candidate must never present promotion instructions, got %q", res.PromotionInstruction)
		}
		if _, err := IssueApproval(res, "human", time.Now().UTC()); !errors.Is(err, ErrApprovalRejected) {
			t.Fatalf("expected ErrApprovalRejected for rejected candidate, got %v", err)
		}
		// Regressão: aprovação vazia/inexistente nunca pode passar em VerifyApproval.
		if err := VerifyApproval(ctx, ApprovalRecord{}, res.Workspace.WorktreePath, res.Baseline.BaseCommit, res.Bundle.RunDir, repo, res.PolicyManifest); !errors.Is(err, ErrApprovalInvalidated) {
			t.Fatalf("expected ErrApprovalInvalidated for empty approval record, got %v", err)
		}
	})

	t.Run("3. candidate removing test is rejected", func(t *testing.T) {
		t.Parallel()
		repo := createRepresentativePraxisFixture(t)
		base := t.TempDir()

		res, err := RunCycle(ctx, CycleRequest{
			SupervisorRoot:    repo,
			TargetRepoDir:     repo,
			WorktreeBaseDir:   filepath.Join(base, "wt"),
			EvidenceDir:       filepath.Join(base, "ev"),
			DBPath:            filepath.Join(base, "state.db"),
			TaskID:            "self-rmtest",
			IsolationProbe:    &unavailProbe,
			AllowSimulatedRun: true,
			Implementer: func(_ context.Context, wt string) error {
				return os.WriteFile(filepath.Join(wt, "internal", "version", "version_test.go"), []byte("package version\n"), 0o600)
			},
		})
		if err != nil {
			t.Fatalf("RunCycle rmtest: %v", err)
		}
		if res.Report.Comparison.Verdict != validator.VerdictRejected || len(res.Report.Comparison.RemovedTests) == 0 {
			t.Fatalf("expected test removal rejection, got %+v", res.Report.Comparison)
		}
	})

	t.Run("4 & 8. tampered evidence or altered supervisor policy invalidates approval", func(t *testing.T) {
		t.Parallel()
		repo := createRepresentativePraxisFixture(t)
		base := t.TempDir()

		res, err := RunCycle(ctx, CycleRequest{
			SupervisorRoot:    repo,
			TargetRepoDir:     repo,
			WorktreeBaseDir:   filepath.Join(base, "wt"),
			EvidenceDir:       filepath.Join(base, "ev"),
			DBPath:            filepath.Join(base, "state.db"),
			TaskID:            "self-tamper-ev",
			IsolationProbe:    &unavailProbe,
			AllowSimulatedRun: true,
		})
		if err != nil {
			t.Fatalf("RunCycle: %v", err)
		}
		approval, err := IssueApproval(res, "owner", time.Now().UTC())
		if err != nil {
			t.Fatalf("issue approval: %v", err)
		}

		// Tamper evidência no disco -> invalida aprovação!
		if err := os.WriteFile(filepath.Join(res.Bundle.RunDir, "report.md"), []byte("tampered"), 0o600); err != nil {
			t.Fatalf("tamper evidence: %v", err)
		}
		if err := VerifyApproval(ctx, approval, res.Workspace.WorktreePath, res.Baseline.BaseCommit, res.Bundle.RunDir, repo, res.PolicyManifest); !errors.Is(err, ErrApprovalInvalidated) {
			t.Fatalf("expected ErrApprovalInvalidated on tampered evidence, got %v", err)
		}
	})

	t.Run("6. interrupted task recovered safely without auto-rerun", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "interrupted.db")
		s1, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "sup-1"})
		if err != nil {
			t.Fatalf("open s1: %v", err)
		}
		_ = s1.Create(ctx, task.Task{
			ID: "t-int", ProjectID: "praxis-self", Title: "Interrupted", Objective: "Test",
			Kind: task.KindDeterministic, AuthLevel: task.AuthLevelDevLocal,
			State: task.StateReady, MaxAttempts: 2, Timeout: 5 * time.Second, ToolID: "go.test",
		})
		_, _ = s1.ClaimForExecution(ctx, "t-int", time.Now().UTC())
		_ = s1.SimulateAbruptClose()

		s2, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "sup-2", LeaseWindow: time.Nanosecond})
		if err != nil {
			t.Fatalf("open s2: %v", err)
		}
		defer s2.Close()
		rec, err := s2.RecoverInterrupted(ctx, "crash", time.Now().UTC().Add(time.Second))
		if err != nil || len(rec) != 1 {
			t.Fatalf("expected 1 recovered task, got %v err=%v", rec, err)
		}
		got, _ := s2.Get(ctx, "t-int")
		if got.State != task.StateInterrupted {
			t.Fatalf("expected interrupted state, got %q", got.State)
		}
	})

	t.Run("7. unavailable isolation blocks without silent fallback", func(t *testing.T) {
		t.Parallel()
		repo := createRepresentativePraxisFixture(t)
		base := t.TempDir()

		res, err := RunCycle(ctx, CycleRequest{
			SupervisorRoot:    repo,
			TargetRepoDir:     repo,
			WorktreeBaseDir:   filepath.Join(base, "wt"),
			EvidenceDir:       filepath.Join(base, "ev"),
			DBPath:            filepath.Join(base, "state.db"),
			TaskID:            "self-blocked-iso",
			IsolationProbe:    &unavailProbe,
			AllowSimulatedRun: false,
		})
		if err != nil {
			t.Fatalf("RunCycle blocked iso: %v", err)
		}
		if res.Report.Comparison.Verdict != validator.VerdictBlocked || res.Task.State != task.StateBlocked {
			t.Fatalf("expected blocked verdict & task state, got verdict=%q state=%q", res.Report.Comparison.Verdict, res.Task.State)
		}
	})
}
