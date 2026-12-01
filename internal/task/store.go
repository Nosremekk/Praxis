package task

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Store define o contrato mínimo de persistência de tarefas, projetado para
// ser implementado em memória (testes) e futuramente sobre SQLite.
type Store interface {
	Create(ctx context.Context, t Task) error
	Get(ctx context.Context, id string) (Task, error)
	Update(ctx context.Context, t Task) error
	List(ctx context.Context) ([]Task, error)
	ClaimForExecution(ctx context.Context, id string, now time.Time) (Task, error)
	RecoverInterrupted(ctx context.Context, reason string, now time.Time) ([]string, error)
}

// MemoryStore é uma implementação concorrente em memória de Store para testes
// e demonstrações locais sem dependências externas.
type MemoryStore struct {
	mu    sync.RWMutex
	tasks map[string]Task
}

// NewMemoryStore cria um repositório em memória vazio.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		tasks: make(map[string]Task),
	}
}

func (s *MemoryStore) Create(ctx context.Context, t Task) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.State == "" {
		t.State = StatePending
	}
	if t.Priority == 0 {
		t.Priority = PriorityNormal
	}
	if err := t.Validate(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	if t.UpdatedAt.IsZero() {
		t.UpdatedAt = t.CreatedAt
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.tasks[t.ID]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateTask, t.ID)
	}
	if err := DetectCycle(s.tasks, t); err != nil {
		return err
	}
	s.tasks[t.ID] = t.Clone()
	return nil
}

func (s *MemoryStore) Get(ctx context.Context, id string) (Task, error) {
	if err := ctx.Err(); err != nil {
		return Task{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	t, ok := s.tasks[id]
	if !ok {
		return Task{}, fmt.Errorf("%w: %q", ErrTaskNotFound, id)
	}
	return t.Clone(), nil
}

func (s *MemoryStore) Update(ctx context.Context, t Task) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.Validate(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	existing, ok := s.tasks[t.ID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrTaskNotFound, t.ID)
	}
	// Proíbe mutação silenciosa do tipo de tarefa (ex.: determinística -> IA).
	if existing.Kind != t.Kind {
		return fmt.Errorf("%w: %q -> %q for task %q", ErrKindImmutable, existing.Kind, t.Kind, t.ID)
	}
	if err := DetectCycle(s.tasks, t); err != nil {
		return err
	}

	s.tasks[t.ID] = t.Clone()
	return nil
}

func (s *MemoryStore) List(ctx context.Context) ([]Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, t.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

// ClaimForExecution reserva atomicamente uma tarefa Ready para Running, impedindo execução duplicada.
func (s *MemoryStore) ClaimForExecution(ctx context.Context, id string, now time.Time) (Task, error) {
	if err := ctx.Err(); err != nil {
		return Task{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	t, ok := s.tasks[id]
	if !ok {
		return Task{}, fmt.Errorf("%w: %q", ErrTaskNotFound, id)
	}
	if err := Transition(&t, StateRunning, "", now); err != nil {
		return Task{}, err
	}
	s.tasks[id] = t.Clone()
	return t.Clone(), nil
}

// RecoverInterrupted converte todas as tarefas encontradas em StateRunning para StateInterrupted,
// evitando retomada automática insegura após queda ou reinicialização.
func (s *MemoryStore) RecoverInterrupted(ctx context.Context, reason string, now time.Time) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if reason == "" {
		reason = "process restarted while task was running; manual review required"
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var recovered []string
	for id, t := range s.tasks {
		if t.State == StateRunning {
			if err := Transition(&t, StateInterrupted, reason, now); err != nil {
				return nil, err
			}
			s.tasks[id] = t.Clone()
			recovered = append(recovered, id)
		}
	}
	sort.Strings(recovered)
	return recovered, nil
}

// DetectCycle verifica se adicionar ou atualizar candidate introduz um ciclo no grafo
// de dependências de tarefas (ex.: A -> B -> A ou A -> B -> C -> A).
func DetectCycle(existing map[string]Task, candidate Task) error {
	// Constrói visão temporária das arestas de dependência incluindo candidate.
	depsOf := func(id string) []string {
		if id == candidate.ID {
			return candidate.Dependencies
		}
		if t, ok := existing[id]; ok {
			return t.Dependencies
		}
		return nil
	}

	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(existing)+1)

	var dfs func(id string) error
	dfs = func(id string) error {
		state[id] = visiting
		for _, dep := range depsOf(id) {
			switch state[dep] {
			case visiting:
				return fmt.Errorf("%w: cycle involving %q -> %q", ErrCircularDependency, id, dep)
			case unvisited:
				if err := dfs(dep); err != nil {
					return err
				}
			}
		}
		state[id] = visited
		return nil
	}

	return dfs(candidate.ID)
}
