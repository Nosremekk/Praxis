package task

import (
	"fmt"
	"time"
)

// allowedTransitions define de forma explícita e auditável o grafo da máquina de estados.
// Note especialmente:
//   - StateRunning não pode transitar para StateRunning (impede execução duplicada).
//   - StateInterrupted só pode ir para StateAwaitingApproval ou StateCanceled (impede
//     retomada automática insegura após queda/reinicialização).
//   - StateSucceeded e StateCanceled são terminais.
var allowedTransitions = map[State]map[State]struct{}{
	StatePending: {
		StateReady:            {},
		StateBlocked:          {},
		StateAwaitingApproval: {},
		StateCanceled:         {},
	},
	StateReady: {
		StateRunning:          {},
		StateBlocked:          {},
		StateAwaitingApproval: {},
		StateCanceled:         {},
	},
	StateRunning: {
		StateSucceeded:        {},
		StateFailed:           {},
		StateBlocked:          {},
		StateCanceled:         {},
		StateInterrupted:      {},
		StateAwaitingApproval: {},
	},
	StateFailed: {
		StateReady:    {},
		StateBlocked:  {},
		StateCanceled: {},
	},
	StateBlocked: {
		StateReady:            {},
		StateAwaitingApproval: {},
		StateCanceled:         {},
	},
	StateInterrupted: {
		StateAwaitingApproval: {},
		StateCanceled:         {},
	},
	StateAwaitingApproval: {
		StateReady:     {},
		StateSucceeded: {},
		StateBlocked:   {},
		StateCanceled:  {},
	},
	StateSucceeded: {},
	StateCanceled:  {},
}

// CanTransition informa se a transição de estado é permitida pela máquina de estados.
func CanTransition(from, to State) bool {
	targets, ok := allowedTransitions[from]
	if !ok {
		return false
	}
	_, allowed := targets[to]
	return allowed
}

// IsTerminal indica se a tarefa chegou a um estado final irreversível.
func IsTerminal(s State) bool {
	return s == StateSucceeded || s == StateCanceled
}

// Transition aplica uma transição validada na tarefa, protegendo limites de tentativas
// e impedindo execução duplicada ou transições ilegais.
func Transition(t *Task, to State, reason string, now time.Time) error {
	if t == nil {
		return fmt.Errorf("%w: nil task", ErrInvalidTask)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	if t.State == StateRunning && to == StateRunning {
		return fmt.Errorf("%w: task %q", ErrAlreadyRunning, t.ID)
	}

	if !CanTransition(t.State, to) {
		return fmt.Errorf("%w: %q -> %q for task %q", ErrIllegalTransition, t.State, to, t.ID)
	}

	if to == StateRunning {
		if t.Attempts >= t.MaxAttempts {
			return fmt.Errorf("%w: task %q (%d/%d)", ErrMaxAttemptsReached, t.ID, t.Attempts, t.MaxAttempts)
		}
		t.Attempts++
	}

	if t.State == StateFailed && to == StateReady && t.Attempts >= t.MaxAttempts {
		return fmt.Errorf("%w: cannot retry task %q (%d/%d)", ErrMaxAttemptsReached, t.ID, t.Attempts, t.MaxAttempts)
	}

	t.State = to
	t.UpdatedAt = now
	if to == StateBlocked || to == StateFailed || to == StateInterrupted || to == StateAwaitingApproval || to == StateCanceled {
		t.BlockReason = reason
	} else if to == StateRunning || to == StateSucceeded {
		t.BlockReason = ""
	}

	return nil
}
