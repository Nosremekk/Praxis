// Package project implementa o modelo mínimo de projetos autorizados e suas fronteiras.
package project

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"praxis/internal/task"
)

var (
	ErrInvalidProject   = errors.New("invalid project")
	ErrProjectNotFound  = errors.New("project not found")
	ErrDuplicateProject = errors.New("duplicate project id")
	ErrProjectInactive  = errors.New("project is inactive")
	ErrPathUnauthorized = errors.New("path outside authorized project root")
)

// Project representa um projeto explicitamente cadastrado e autorizado no Praxis.
// A autorização de um projeto nunca concede acesso a outros projetos ou caminhos externos.
type Project struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	RootPath           string            `json:"root_path"`
	TargetBranch       string            `json:"target_branch,omitempty"`
	Active             bool              `json:"active"`
	MaxAuthLevel       task.AuthLevel    `json:"max_auth_level"`
	ValidationProfile  string            `json:"validation_profile,omitempty"`
	ValidationEnv      map[string]string `json:"validation_env,omitempty"`
	AllowedScopes      []string          `json:"allowed_scopes,omitempty"`
	ProtectedScopes    []string          `json:"protected_scopes,omitempty"`
	AllowedTools       []string          `json:"allowed_tools,omitempty"`
	DefaultProvider    string            `json:"default_provider,omitempty"`
	DefaultModel       string            `json:"default_model,omitempty"`
	PromotionPolicy    string            `json:"promotion_policy,omitempty"`
	MaxConcurrentTasks int               `json:"max_concurrent_tasks"`
	DefaultTimeout     time.Duration     `json:"default_timeout"`
	Policies           map[string]string `json:"policies,omitempty"`
	GitRepo            bool              `json:"git_repo"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          time.Time         `json:"updated_at"`
}

// Validate normaliza e valida os invariantes obrigatórios do projeto.
func (p *Project) Validate() error {
	if strings.TrimSpace(p.ID) == "" {
		return fmt.Errorf("%w: id cannot be empty", ErrInvalidProject)
	}
	if strings.TrimSpace(p.Name) == "" {
		return fmt.Errorf("%w: name cannot be empty", ErrInvalidProject)
	}
	if strings.TrimSpace(p.RootPath) == "" {
		return fmt.Errorf("%w: root_path cannot be empty", ErrInvalidProject)
	}
	if strings.ContainsRune(p.RootPath, '\x00') {
		return fmt.Errorf("%w: root_path contains null byte", ErrInvalidProject)
	}
	absPath, err := filepath.Abs(p.RootPath)
	if err != nil {
		return fmt.Errorf("%w: resolve root_path: %v", ErrInvalidProject, err)
	}
	realPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return fmt.Errorf("%w: root_path must exist and resolve cleanly: %v", ErrInvalidProject, err)
	}
	info, err := os.Stat(realPath)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("%w: root_path %q is not a directory", ErrInvalidProject, realPath)
	}
	p.RootPath = realPath

	if p.MaxAuthLevel < task.AuthLevelObserve || p.MaxAuthLevel > task.AuthLevelDeploy {
		return fmt.Errorf("%w: max_auth_level %d out of range [0..5]", ErrInvalidProject, p.MaxAuthLevel)
	}
	if p.MaxConcurrentTasks <= 0 {
		p.MaxConcurrentTasks = 1
	}
	if p.DefaultTimeout <= 0 {
		p.DefaultTimeout = 30 * time.Second
	}
	if strings.TrimSpace(p.TargetBranch) == "" {
		p.TargetBranch = "main"
	}
	if strings.TrimSpace(p.PromotionPolicy) == "" {
		p.PromotionPolicy = "human_approval_required"
	}
	return nil
}

// AllowsTool verifica se a ferramenta está explicitamente permitida para este projeto.
// Se AllowedTools estiver vazio, nenhuma ferramenta é autorizada implicitamente (fail-closed).
func (p Project) AllowsTool(toolID string) bool {
	return slices.Contains(p.AllowedTools, toolID)
}

// ResolvePath resolve um caminho relativo dentro de RootPath bloqueando traversal e symlinks externos.
func (p Project) ResolvePath(rel string) (string, error) {
	if !p.Active {
		return "", fmt.Errorf("%w: %q", ErrProjectInactive, p.ID)
	}
	if strings.ContainsRune(rel, '\x00') || filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: %q", ErrPathUnauthorized, rel)
	}
	base, err := filepath.EvalSymlinks(p.RootPath)
	if err != nil {
		return "", fmt.Errorf("%w: base resolution failed: %v", ErrPathUnauthorized, err)
	}
	candidate := filepath.Clean(filepath.Join(base, rel))
	diff, err := filepath.Rel(base, candidate)
	if err != nil || diff == ".." || strings.HasPrefix(diff, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q escapes project %q", ErrPathUnauthorized, rel, p.ID)
	}
	if realTarget, err := filepath.EvalSymlinks(candidate); err == nil {
		realDiff, rErr := filepath.Rel(base, realTarget)
		if rErr != nil || realDiff == ".." || strings.HasPrefix(realDiff, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: symlink %q points outside project %q", ErrPathUnauthorized, rel, p.ID)
		}
		return realTarget, nil
	}
	return candidate, nil
}

// Clone retorna cópia segura do projeto.
func (p Project) Clone() Project {
	cp := p
	if len(p.AllowedTools) > 0 {
		cp.AllowedTools = append([]string(nil), p.AllowedTools...)
	}
	if len(p.AllowedScopes) > 0 {
		cp.AllowedScopes = append([]string(nil), p.AllowedScopes...)
	}
	if len(p.ProtectedScopes) > 0 {
		cp.ProtectedScopes = append([]string(nil), p.ProtectedScopes...)
	}
	if len(p.ValidationEnv) > 0 {
		cp.ValidationEnv = make(map[string]string, len(p.ValidationEnv))
		for k, v := range p.ValidationEnv {
			cp.ValidationEnv[k] = v
		}
	}
	if len(p.Policies) > 0 {
		cp.Policies = make(map[string]string, len(p.Policies))
		for k, v := range p.Policies {
			cp.Policies[k] = v
		}
	}
	return cp
}

// Store define o contrato de persistência de projetos autorizados.
type Store interface {
	CreateProject(ctx context.Context, p Project) error
	GetProject(ctx context.Context, id string) (Project, error)
	UpdateProject(ctx context.Context, p Project) error
	ListProjects(ctx context.Context) ([]Project, error)
}

// MemoryStore provê armazenamento em memória para testes unitários.
type MemoryStore struct {
	mu       sync.RWMutex
	projects map[string]Project
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{projects: make(map[string]Project)}
}

func (s *MemoryStore) CreateProject(ctx context.Context, p Project) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = p.CreatedAt
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.projects[p.ID]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateProject, p.ID)
	}
	s.projects[p.ID] = p.Clone()
	return nil
}

func (s *MemoryStore) GetProject(ctx context.Context, id string) (Project, error) {
	if err := ctx.Err(); err != nil {
		return Project{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.projects[id]
	if !ok {
		return Project{}, fmt.Errorf("%w: %q", ErrProjectNotFound, id)
	}
	return p.Clone(), nil
}

func (s *MemoryStore) UpdateProject(ctx context.Context, p Project) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.projects[p.ID]; !ok {
		return fmt.Errorf("%w: %q", ErrProjectNotFound, p.ID)
	}
	p.UpdatedAt = time.Now().UTC()
	s.projects[p.ID] = p.Clone()
	return nil
}

func (s *MemoryStore) ListProjects(ctx context.Context) ([]Project, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Project, 0, len(s.projects))
	for _, p := range s.projects {
		out = append(out, p.Clone())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
