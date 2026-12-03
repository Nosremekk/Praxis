package selfcycle

import (
	"context"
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

func TestPhase3031_GitIdentityWithoutGlobalConfigAndCommitFailureRollback(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	supRoot, _ := filepath.Abs(filepath.Join("..", ".."))

	// Isola completamente o ambiente Git (sem ~/.gitconfig global nem sistema).
	t.Setenv("HOME", filepath.Join(tmp, "empty-home"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(tmp, "nonexistent-gitconfig"))
	t.Setenv("PRAXIS_GIT_AUTHOR_NAME", "")
	t.Setenv("PRAXIS_GIT_AUTHOR_EMAIL", "")

	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	_ = os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/p3031\n\ngo 1.24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "docs", "architecture.md"), []byte("# Arch\n\nBase.\n"), 0o644)

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Fixture Init",
			"GIT_AUTHOR_EMAIL=init@praxis.local",
			"GIT_COMMITTER_NAME=Fixture Init",
			"GIT_COMMITTER_EMAIL=init@praxis.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("add", ".")
	runGit("commit", "-m", "init")

	probe := &isolation.ProbeReport{SetpgidAvailable: true}
	cycleRes, err := RunCycle(ctx, CycleRequest{
		SupervisorRoot:    supRoot,
		TargetRepoDir:     repo,
		ProjectID:         "p3031",
		WorktreeBaseDir:   filepath.Join(tmp, "worktrees"),
		EvidenceDir:       filepath.Join(tmp, "evidence"),
		DBPath:            filepath.Join(tmp, "cycle.db"),
		TaskID:            "task-3031",
		TaskTitle:         "Update doc",
		TaskObjective:     "Update docs/architecture.md",
		AllowedScope:      []string{"docs/architecture.md"},
		AuthLevel:         task.AuthLevelDevLocal,
		Timeout:           30 * time.Second,
		ValidationTimeout: 30 * time.Second,
		ValidatorProfile:  validator.ProfileDocumentation,
		ProviderID:        "antigravity-cli",
		Implementer: func(_ context.Context, wt string) error {
			return os.WriteFile(filepath.Join(wt, "docs", "architecture.md"), []byte("# Arch\n\nUpdated.\n"), 0o644)
		},
		RequiredIsolation:  isolation.LevelProcessGroup,
		IsolationProbe:     probe,
		CleanupWorktreeEnd: false,
	})
	if err != nil || cycleRes.Report.Comparison.Verdict != validator.VerdictApprovedTechnical {
		t.Fatalf("RunCycle failed: err=%v verdict=%s", err, cycleRes.Report.Comparison.Verdict)
	}

	ledger := filepath.Join(tmp, "promotion-ledger.json")
	plan, err := InspectPromotionCandidate(ctx, PromotionRequest{
		TargetRepoDir:        repo,
		SourceEvidenceDir:    cycleRes.Bundle.RunDir,
		SourceWorktreeDir:    cycleRes.Workspace.WorktreePath,
		ExpectedManifestHash: cycleRes.Bundle.Manifest.ManifestHash,
		ApprovalLedgerPath:   ledger,
	})
	if err != nil {
		t.Fatalf("InspectPromotionCandidate: %v", err)
	}

	baseReq := PromotionRequest{
		TargetRepoDir:         repo,
		SourceEvidenceDir:     cycleRes.Bundle.RunDir,
		SourceWorktreeDir:     cycleRes.Workspace.WorktreePath,
		ExpectedManifestHash:  cycleRes.Bundle.Manifest.ManifestHash,
		ExpectedCandidateHash: cycleRes.Bundle.Manifest.CandidateHash,
		ExpectedDiffSHA256:    plan.DiffSHA256,
		Approver:              "owner",
		ApprovalLedgerPath:    ledger,
		AuthorizePromotion:    true,
	}

	// 1. Sem configuração Git global nem local -> bloqueia fail-closed ANTES de tocar o repositório!
	if _, err := PromoteApprovedCandidate(ctx, baseReq); err == nil || !strings.Contains(err.Error(), "identidade Git dedicada") {
		t.Fatalf("expected dedicated Git identity error without global/local config, got %v", err)
	}
	if statusOut, _ := runGitInDir(ctx, repo, "status", "--porcelain"); strings.TrimSpace(string(statusOut)) != "" {
		t.Fatalf("repo must remain clean after identity check failure, got: %s", string(statusOut))
	}

	// 9 & 10. Falha durante git commit (hook pre-commit retorna 1) -> rollback cirúrgico do patch/staging
	// e preservação do ledger (autorização NÃO consumida) permitindo retry limpo após remover o hook!
	hookPath := filepath.Join(repo, ".git", "hooks", "pre-commit")
	_ = os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 1\n"), 0o755)

	reqWithID := baseReq
	reqWithID.CommitAuthorName = "Praxis Integrator"
	reqWithID.CommitAuthorEmail = "praxis@example.local"
	if _, err := PromoteApprovedCandidate(ctx, reqWithID); err == nil || !strings.Contains(err.Error(), "rolled back cleanly") {
		t.Fatalf("expected commit failure with clean rollback, got %v", err)
	}
	if statusOut, _ := runGitInDir(ctx, repo, "status", "--porcelain"); strings.TrimSpace(string(statusOut)) != "" {
		t.Fatalf("repo must be clean after commit failure rollback, got: %s", string(statusOut))
	}
	if _, statErr := os.Stat(ledger); !os.IsNotExist(statErr) {
		t.Fatalf("ledger must NOT consume approval when commit failed")
	}

	// Removido o hook, a mesma autorização íntegra promove com sucesso sem depender de ~/.gitconfig!
	_ = os.Remove(hookPath)
	res, err := PromoteApprovedCandidate(ctx, reqWithID)
	if err != nil || res.ResultCommit == "" {
		t.Fatalf("expected clean promotion with explicit dedicated identity, got res=%+v err=%v", res, err)
	}
}
