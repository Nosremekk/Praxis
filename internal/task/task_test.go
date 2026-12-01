package task

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"praxis/internal/provider"
)

func sampleDeterministicTask(id string) Task {
	return Task{
		ID:          id,
		ProjectID:   "praxis",
		Title:       "Hash fixture",
		Objective:   "Calculate SHA-256 deterministically",
		Kind:        KindDeterministic,
		Priority:    PriorityNormal,
		AuthLevel:   AuthLevelObserve,
		State:       StateReady,
		MaxAttempts: 2,
		Timeout:     5 * time.Second,
		ToolID:      "hash.sha256",
	}
}

func TestStateMachineIllegalTransitionsAndGuards(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()

	// Transições ilegais devem falhar.
	illegal := []struct {
		from State
		to   State
	}{
		{StatePending, StateRunning},
		{StatePending, StateSucceeded},
		{StateSucceeded, StateReady},
		{StateSucceeded, StateRunning},
		{StateCanceled, StateReady},
		// Retomada automática insegura após interrupção deve ser bloqueada.
		{StateInterrupted, StateReady},
		{StateInterrupted, StateRunning},
	}

	for _, tc := range illegal {
		tsk := sampleDeterministicTask("t-illegal")
		tsk.State = tc.from
		err := Transition(&tsk, tc.to, "test", now)
		if !errors.Is(err, ErrIllegalTransition) {
			t.Errorf("transition %q -> %q: expected ErrIllegalTransition, got %v", tc.from, tc.to, err)
		}
	}

	// Execução duplicada (Running -> Running) deve retornar ErrAlreadyRunning.
	running := sampleDeterministicTask("t-dup")
	running.State = StateRunning
	if err := Transition(&running, StateRunning, "", now); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("expected ErrAlreadyRunning, got %v", err)
	}

	// Limite de tentativas impede reexecução ilimitada.
	exhausted := sampleDeterministicTask("t-max")
	exhausted.State = StateFailed
	exhausted.Attempts = 2
	exhausted.MaxAttempts = 2
	if err := Transition(&exhausted, StateReady, "", now); !errors.Is(err, ErrMaxAttemptsReached) {
		t.Fatalf("expected ErrMaxAttemptsReached, got %v", err)
	}
}

func TestMemoryStorePreventsDuplicateClaimAndKindConversion(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := NewMemoryStore()
	tsk := sampleDeterministicTask("t-claim")

	if err := store.Create(ctx, tsk); err != nil {
		t.Fatalf("create failed: %v", err)
	}

	// Concorrência adversarial: apenas 1 goroutine pode reservar a tarefa.
	const workers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	claimed := 0

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.ClaimForExecution(ctx, tsk.ID, time.Now().UTC()); err == nil {
				mu.Lock()
				claimed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if claimed != 1 {
		t.Fatalf("expected exactly 1 successful claim, got %d", claimed)
	}

	// Recuperação após queda converte Running -> Interrupted.
	recovered, err := store.RecoverInterrupted(ctx, "crash test", time.Now().UTC())
	if err != nil {
		t.Fatalf("recover failed: %v", err)
	}
	if len(recovered) != 1 || recovered[0] != tsk.ID {
		t.Fatalf("expected recovered [%s], got %v", tsk.ID, recovered)
	}

	got, err := store.Get(ctx, tsk.ID)
	if err != nil {
		t.Fatalf("get failed: %v", err)
	}
	if got.State != StateInterrupted {
		t.Fatalf("expected StateInterrupted, got %q", got.State)
	}

	// Tentativa de converter tarefa determinística em tarefa de IA deve ser bloqueada.
	got.Kind = KindAgent
	got.ToolID = ""
	got.AgentRequest = &provider.ExecutionRequest{TaskID: got.ID, Prompt: "convert to AI"}
	if err := store.Update(ctx, got); !errors.Is(err, ErrKindImmutable) {
		t.Fatalf("expected ErrKindImmutable when converting deterministic -> agent, got %v", err)
	}
}

func TestMemoryStoreDetectsCircularDependencies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	store := NewMemoryStore()

	tA := sampleDeterministicTask("A")
	tB := sampleDeterministicTask("B")
	tB.Dependencies = []string{"A"}
	tC := sampleDeterministicTask("C")
	tC.Dependencies = []string{"B"}

	for _, tsk := range []Task{tA, tB, tC} {
		if err := store.Create(ctx, tsk); err != nil {
			t.Fatalf("create %s: %v", tsk.ID, err)
		}
	}

	// Fechar o ciclo A -> C (A -> C -> B -> A) deve falhar com ErrCircularDependency.
	tA.Dependencies = []string{"C"}
	if err := store.Update(ctx, tA); !errors.Is(err, ErrCircularDependency) {
		t.Fatalf("expected ErrCircularDependency, got %v", err)
	}
}
