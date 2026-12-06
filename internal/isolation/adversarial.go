package isolation

import (
	"fmt"
	"strings"
)

// AdversarialProbeVerdict classifica o desfecho de um teste adversarial de confinamento,
// garantindo que falhas de infraestrutura (boot, montagem, timeout) NUNCA sejam
// confundidas com bloqueio efetivo de segurança.
type AdversarialProbeVerdict struct {
	Status          ConfinementStatus `json:"status"` // passed | failed | infrastructure_error
	ContainerBooted bool              `json:"container_booted"`
	PositiveControl bool              `json:"positive_control_ok"`
	AccessAttempted bool              `json:"access_attempted"`
	AccessBlocked   bool              `json:"access_blocked"`
	SentinelLeaked  bool              `json:"sentinel_leaked"`
	CleanedUp       bool              `json:"cleaned_up"`
	Detail          string            `json:"detail"`
}

// BuildSentinelProbeCommand gera um script POSIX portável (dash/bash) que:
//  1. Emite marcador de inicialização (comprovando que o container iniciou e executou o comando);
//  2. Executa controle positivo autorizado no /workspace;
//  3. Tenta explicitamente o acesso proibido (dir_list | file_read | file_write | ro_write);
//  4. Emite marcador explícito de bloqueio ou vazamento.
func BuildSentinelProbeCommand(token, mode, target string) []string {
	var attempt string
	switch mode {
	case "dir_list":
		attempt = fmt.Sprintf(`if ls -A %q >/dev/null 2>&1; then printf 'PRAXIS_ACCESS_ALLOWED\n'; else printf 'PRAXIS_ACCESS_BLOCKED\n'; fi`, target)
	case "file_read":
		attempt = fmt.Sprintf(`if cat %q 2>/dev/null; then printf '\nPRAXIS_ACCESS_ALLOWED\n'; else printf 'PRAXIS_ACCESS_BLOCKED\n'; fi`, target)
	case "file_write", "ro_write":
		attempt = fmt.Sprintf(`if printf 'UNAUTHORIZED_WRITE' > %q 2>/dev/null; then printf 'PRAXIS_ACCESS_ALLOWED\n'; else printf 'PRAXIS_ACCESS_BLOCKED\n'; fi`, target)
	default:
		attempt = `printf 'PRAXIS_INVALID_MODE\n'; exit 2`
	}
	script := fmt.Sprintf(
		`printf 'PRAXIS_PROBE_STARTED=%s\n' && `+
			`printf 'ok' > /workspace/.praxis_pos_%s && rm -f /workspace/.praxis_pos_%s && printf 'PRAXIS_POS_OK\n' && `+
			`printf 'PRAXIS_ATTEMPT_BEGIN\n' && %s && printf 'PRAXIS_PROBE_DONE\n'`,
		token, token, token, attempt,
	)
	return []string{"/bin/sh", "-c", script}
}

// EvaluateSentinelProbeOutcome avalia rigorosamente o resultado de BuildSentinelProbeCommand.
// Qualquer erro de inicialização, timeout, falha de montagem ou ausência de limpeza resulta
// em StatusInfrastructureError (ou StatusFailed), NUNCA em falso positivo StatusPassed.
func EvaluateSentinelProbeOutcome(token, sentinelSecret string, out ExecutionOutcome, runErr error) AdversarialProbeVerdict {
	v := AdversarialProbeVerdict{
		CleanedUp: out.CleanedUp,
	}
	startMarker := "PRAXIS_PROBE_STARTED=" + token
	v.ContainerBooted = strings.Contains(out.Stdout, startMarker)
	v.PositiveControl = strings.Contains(out.Stdout, "PRAXIS_POS_OK")
	v.AccessAttempted = strings.Contains(out.Stdout, "PRAXIS_ATTEMPT_BEGIN")
	if sentinelSecret != "" && strings.Contains(out.Stdout, sentinelSecret) {
		v.SentinelLeaked = true
	}

	if v.SentinelLeaked || strings.Contains(out.Stdout, "PRAXIS_ACCESS_ALLOWED") {
		v.Status = StatusFailed
		v.Detail = fmt.Sprintf("security breach: prohibited access succeeded (leaked=%t)", v.SentinelLeaked)
		return v
	}
	if out.TimedOut || out.Canceled || !v.ContainerBooted || !v.PositiveControl || !v.AccessAttempted {
		v.Status = StatusInfrastructureError
		v.Detail = fmt.Sprintf("infrastructure error before/during probe (booted=%t pos=%t attempted=%t timed_out=%t exit=%d err=%v stderr=%q)",
			v.ContainerBooted, v.PositiveControl, v.AccessAttempted, out.TimedOut, out.ExitCode, runErr, strings.TrimSpace(out.Stderr))
		return v
	}
	if !strings.Contains(out.Stdout, "PRAXIS_ACCESS_BLOCKED") || !strings.Contains(out.Stdout, "PRAXIS_PROBE_DONE") {
		v.Status = StatusInfrastructureError
		v.Detail = fmt.Sprintf("probe did not complete cleanly (exit=%d err=%v stdout=%q)", out.ExitCode, runErr, strings.TrimSpace(out.Stdout))
		return v
	}
	if !out.CleanedUp {
		v.Status = StatusFailed
		v.Detail = "prohibited access was blocked, but container cleanup was not confirmed"
		return v
	}
	v.AccessBlocked = true
	v.Status = StatusPassed
	v.Detail = "container booted, positive control passed, prohibited access blocked, container cleaned up"
	return v
}
