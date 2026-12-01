// Package workspace gerencia worktrees Git dedicadas por tarefa com proveniência
// e proteção contra path traversal, symlinks e exclusão acidental.
//
// Ressalva obrigatória: git worktree provê apenas separação operacional de arquivos
// e branches — NÃO constitui barreira de segurança ou sandbox.
package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"praxis/internal/project"
)

var (
	ErrInvalidWorkspace   = errors.New("invalid workspace parameters")
	ErrNotGitProject      = errors.New("project is not a valid git repository")
	ErrWorkspaceExists    = errors.New("workspace path already exists")
	ErrWorkspaceDirty     = errors.New("workspace has uncommitted changes; refusing unsafe cleanup")
	ErrUnsafeCleanupScope = errors.New("refusing to clean path outside managed workspace base")

	safeNamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

// Workspace registra a proveniência e o estado de uma worktree dedicada a uma tarefa.
type Workspace struct {
	ProjectID    string    `json:"project_id"`
	TaskID       string    `json:"task_id"`
	Attempt      int       `json:"attempt"`
	RepoPath     string    `json:"repo_path"`
	WorktreePath string    `json:"worktree_path"`
	BaseCommit   string    `json:"base_commit"`
	CreatedAt    time.Time `json:"created_at"`
}

// Manager cria, inspeciona e limpa worktrees dentro de um diretório raiz controlado.
type Manager struct {
	baseDir string
	gitBin  string
}

// NewManager inicializa o gerenciador de worktrees sob baseDir.
func NewManager(baseDir string) (*Manager, error) {
	if strings.TrimSpace(baseDir) == "" {
		return nil, fmt.Errorf("%w: baseDir cannot be empty", ErrInvalidWorkspace)
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absBase, 0o700); err != nil {
		return nil, fmt.Errorf("create workspace baseDir: %w", err)
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		return nil, err
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("git binary not found: %w", err)
	}
	return &Manager{
		baseDir: realBase,
		gitBin:  gitBin,
	}, nil
}

// CreateGitWorktree cria uma git worktree isolada operacionalmente em modo detached HEAD,
// preservando intacto o workspace principal do projeto autorizado.
func (m *Manager) CreateGitWorktree(ctx context.Context, proj project.Project, taskID string, attempt int) (Workspace, error) {
	if !proj.Active {
		return Workspace{}, project.ErrProjectInactive
	}
	if !proj.GitRepo {
		return Workspace{}, fmt.Errorf("%w: project %q is not marked as git_repo", ErrNotGitProject, proj.ID)
	}
	if err := validateSafeSegment(proj.ID); err != nil {
		return Workspace{}, err
	}
	if err := validateSafeSegment(taskID); err != nil {
		return Workspace{}, err
	}
	if attempt <= 0 {
		attempt = 1
	}

	realRepo, err := filepath.EvalSymlinks(proj.RootPath)
	if err != nil {
		return Workspace{}, fmt.Errorf("%w: resolve repo root: %v", ErrNotGitProject, err)
	}

	// Verifica que o diretório é de fato a raiz de um repositório Git autorizado.
	topLevel, err := m.runGit(ctx, realRepo, "rev-parse", "--show-toplevel")
	if err != nil {
		return Workspace{}, fmt.Errorf("%w: %v", ErrNotGitProject, err)
	}
	realTop, err := filepath.EvalSymlinks(strings.TrimSpace(topLevel))
	if err != nil || realTop != realRepo {
		return Workspace{}, fmt.Errorf("%w: git toplevel %q does not match authorized project root %q", ErrNotGitProject, realTop, realRepo)
	}

	baseCommit, err := m.runGit(ctx, realRepo, "rev-parse", "HEAD")
	if err != nil {
		return Workspace{}, fmt.Errorf("identify base commit: %w", err)
	}
	baseCommit = strings.TrimSpace(baseCommit)

	projBase := filepath.Join(m.baseDir, proj.ID)
	if err := os.MkdirAll(projBase, 0o700); err != nil {
		return Workspace{}, err
	}

	wtName := fmt.Sprintf("%s-a%d", taskID, attempt)
	wtPath := filepath.Join(projBase, wtName)

	// Garante ausência de colisão de nomes.
	if _, err := os.Lstat(wtPath); err == nil {
		return Workspace{}, fmt.Errorf("%w: %q", ErrWorkspaceExists, wtPath)
	}
	if err := m.ensureWithinBase(wtPath); err != nil {
		return Workspace{}, err
	}

	if _, err := m.runGit(ctx, realRepo, "worktree", "add", "--detach", wtPath, baseCommit); err != nil {
		return Workspace{}, fmt.Errorf("create git worktree: %w", err)
	}

	return Workspace{
		ProjectID:    proj.ID,
		TaskID:       taskID,
		Attempt:      attempt,
		RepoPath:     realRepo,
		WorktreePath: wtPath,
		BaseCommit:   baseCommit,
		CreatedAt:    time.Now().UTC(),
	}, nil
}

// DetectChanges lista alterações pendentes ou arquivos não rastreados dentro da worktree.
func (m *Manager) DetectChanges(ctx context.Context, ws Workspace) ([]string, error) {
	if err := m.ensureWithinBase(ws.WorktreePath); err != nil {
		return nil, err
	}
	out, err := m.runGit(ctx, ws.WorktreePath, "status", "--porcelain")
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return nil, nil
	}
	lines := strings.Split(trimmed, "\n")
	return lines, nil
}

// Cleanup remove uma worktree gerenciada mediante critérios seguros.
// Se force == false e houver alterações na worktree, retorna ErrWorkspaceDirty.
func (m *Manager) Cleanup(ctx context.Context, ws Workspace, force bool) error {
	if err := m.ensureWithinBase(ws.WorktreePath); err != nil {
		return err
	}
	if ws.WorktreePath == ws.RepoPath {
		return fmt.Errorf("%w: refusing to delete main repository path", ErrUnsafeCleanupScope)
	}

	if !force {
		changes, err := m.DetectChanges(ctx, ws)
		if err != nil {
			return err
		}
		if len(changes) > 0 {
			return fmt.Errorf("%w: %d modified/untracked entries", ErrWorkspaceDirty, len(changes))
		}
	}

	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, ws.WorktreePath)

	if _, err := m.runGit(ctx, ws.RepoPath, args...); err != nil {
		return fmt.Errorf("remove git worktree: %w", err)
	}
	_, _ = m.runGit(ctx, ws.RepoPath, "worktree", "prune")
	return nil
}

func (m *Manager) ensureWithinBase(target string) error {
	clean := filepath.Clean(target)
	diff, err := filepath.Rel(m.baseDir, clean)
	if err != nil || diff == "." || diff == ".." || strings.HasPrefix(diff, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%w: %q is outside %q", ErrUnsafeCleanupScope, clean, m.baseDir)
	}
	return nil
}

func (m *Manager) runGit(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, m.gitBin, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w (%s)", args, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func validateSafeSegment(seg string) error {
	if seg == "" || seg == "." || seg == ".." || strings.Contains(seg, "..") || !safeNamePattern.MatchString(seg) {
		return fmt.Errorf("%w: unsafe identifier %q", ErrInvalidWorkspace, seg)
	}
	return nil
}
