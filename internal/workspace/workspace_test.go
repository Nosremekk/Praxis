package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"praxis/internal/project"
	"praxis/internal/task"
)

func initFixtureGitRepo(t *testing.T) string {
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
	if err := os.WriteFile(filepath.Join(dir, "main.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	run("add", "main.txt")
	run("commit", "-m", "initial")
	return dir
}

func TestWorktreeLifecycleSafetyAndGuards(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repoDir := initFixtureGitRepo(t)
	baseDir := t.TempDir()

	proj := project.Project{
		ID:           "p-git",
		Name:         "Fixture Repo",
		RootPath:     repoDir,
		Active:       true,
		MaxAuthLevel: task.AuthLevelDevLocal,
		GitRepo:      true,
	}
	if err := proj.Validate(); err != nil {
		t.Fatalf("validate project: %v", err)
	}

	mgr, err := NewManager(baseDir)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}

	// Adversarial: path traversal no taskID bloqueado.
	if _, err := mgr.CreateGitWorktree(ctx, proj, "../evil", 1); !errors.Is(err, ErrInvalidWorkspace) {
		t.Fatalf("expected ErrInvalidWorkspace for traversal taskID, got %v", err)
	}

	ws, err := mgr.CreateGitWorktree(ctx, proj, "task-1", 1)
	if err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	if ws.BaseCommit == "" {
		t.Fatal("expected non-empty BaseCommit")
	}

	// Colisão de nome na mesma tentativa bloqueada.
	if _, err := mgr.CreateGitWorktree(ctx, proj, "task-1", 1); !errors.Is(err, ErrWorkspaceExists) {
		t.Fatalf("expected ErrWorkspaceExists on collision, got %v", err)
	}

	// Modifica arquivo na worktree e verifica que o repo principal permanece limpo.
	if err := os.WriteFile(filepath.Join(ws.WorktreePath, "new.txt"), []byte("candidate\n"), 0o600); err != nil {
		t.Fatalf("write worktree file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "new.txt")); !os.IsNotExist(err) {
		t.Fatal("worktree modification leaked into main repository")
	}

	changes, err := mgr.DetectChanges(ctx, ws)
	if err != nil || len(changes) != 1 {
		t.Fatalf("expected 1 detected change, got %v err=%v", changes, err)
	}

	// Cleanup sem force recusa apagar alterações não preservadas.
	if err := mgr.Cleanup(ctx, ws, false); !errors.Is(err, ErrWorkspaceDirty) {
		t.Fatalf("expected ErrWorkspaceDirty on non-forced cleanup, got %v", err)
	}

	// Adversarial: tentativa de limpar diretório principal do usuário fora de baseDir é bloqueada.
	badWS := ws
	badWS.WorktreePath = repoDir
	if err := mgr.Cleanup(ctx, badWS, true); !errors.Is(err, ErrUnsafeCleanupScope) {
		t.Fatalf("expected ErrUnsafeCleanupScope when targeting owner repo, got %v", err)
	}

	// Cleanup explícito com force remove limpo a worktree gerenciada.
	if err := mgr.Cleanup(ctx, ws, true); err != nil {
		t.Fatalf("forced cleanup failed: %v", err)
	}
	if _, err := os.Stat(ws.WorktreePath); !os.IsNotExist(err) {
		t.Fatal("expected worktree directory to be removed after cleanup")
	}
}
