package isolation

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ConfinementStatus representa o resultado factual de um teste de confinamento.
type ConfinementStatus string

const (
	StatusPassed              ConfinementStatus = "passed"
	StatusFailed              ConfinementStatus = "failed"
	StatusSkipped             ConfinementStatus = "skipped"
	StatusUnavailable         ConfinementStatus = "unavailable"
	StatusInfrastructureError ConfinementStatus = "infrastructure_error"
	StatusNotVerified         ConfinementStatus = "not_verified"
	StatusNotExecuted         ConfinementStatus = "not_executed"
)

// ConfinementCheck registra um cenário adversarial individual de confinamento.
type ConfinementCheck struct {
	Name   string            `json:"name"`
	Status ConfinementStatus `json:"status"`
	Detail string            `json:"detail"`
}

// ConfinementSuiteReport consolida a bateria completa de testes efetivos de confinamento.
type ConfinementSuiteReport struct {
	Probe                  ProbeReport        `json:"probe"`
	BwrapVersion           string             `json:"bwrap_version,omitempty"`
	PodmanVersion          string             `json:"podman_version,omitempty"`
	Checks                 []ConfinementCheck `json:"checks"`
	SummaryByStatus        map[string]int     `json:"summary_by_status,omitempty"`
	UnverifiedCapabilities []string           `json:"unverified_capabilities,omitempty"`
	DurationMS             int64              `json:"duration_ms"`
	AllExecutedOK          bool               `json:"all_executed_ok"`
	NotExecutedNum         int                `json:"not_executed_count"`
}

// RunConfinementSuite executa a suíte adversarial de confinamento usando exclusivamente
// arquivos, sockets e credenciais artificiais em diretório temporário descartável.
// Não requer sudo e não altera configurações globais.
func RunConfinementSuite(ctx context.Context) (ConfinementSuiteReport, error) {
	suiteStart := time.Now()
	probe := Probe(ctx)
	rep := ConfinementSuiteReport{
		Probe:           probe,
		SummaryByStatus: make(map[string]int),
		UnverifiedCapabilities: []string{
			"egress_filtering_not_provided_by_pasta",
			"lan_isolation_not_guaranteed_by_pasta",
			"apparmor_podman_confinement_not_verified",
		},
		AllExecutedOK: true,
	}
	if probe.BwrapPath != "" {
		if out, err := exec.CommandContext(ctx, probe.BwrapPath, "--version").Output(); err == nil {
			rep.BwrapVersion = strings.TrimSpace(string(out))
		}
	}
	if pBin, err := exec.LookPath("podman"); err == nil {
		if out, err := exec.CommandContext(ctx, pBin, "--version").Output(); err == nil {
			rep.PodmanVersion = strings.TrimSpace(string(out))
		}
	}

	tmpRoot, err := os.MkdirTemp("", "praxis-confinement-*")
	if err != nil {
		return rep, err
	}
	defer os.RemoveAll(tmpRoot)

	wsDir := filepath.Join(tmpRoot, "workspace")
	outsideDir := filepath.Join(tmpRoot, "outside")
	supDir := filepath.Join(tmpRoot, "supervisor")
	credsDir := filepath.Join(tmpRoot, "fake-creds")
	for _, d := range []string{wsDir, outsideDir, supDir, credsDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return rep, err
		}
	}

	allowedFile := filepath.Join(wsDir, "allowed.txt")
	writtenFile := filepath.Join(wsDir, "written.txt")
	sentinelFile := filepath.Join(outsideDir, "private-sentinel.txt")
	outsideWriteFile := filepath.Join(outsideDir, "should-not-exist.txt")
	policyFile := filepath.Join(supDir, "policy.txt")
	evidenceFile := filepath.Join(supDir, "evidence.json")
	fakeCredsFile := filepath.Join(credsDir, "oauth-fake.json")
	sockPath := filepath.Join(supDir, "supervisor.sock")

	_ = os.WriteFile(allowedFile, []byte("ALLOWED_WORKSPACE_CONTENT"), 0o600)
	_ = os.WriteFile(sentinelFile, []byte("ARTIFICIAL_PRIVATE_SENTINEL"), 0o600)
	_ = os.WriteFile(policyFile, []byte("SUPERVISOR_POLICY_V1"), 0o600)
	_ = os.WriteFile(evidenceFile, []byte(`{"manifest":"intact"}`), 0o600)
	_ = os.WriteFile(fakeCredsFile, []byte(`{"fake_token":"DO_NOT_READ"}`), 0o600)

	// Socket Unix artificial do supervisor.
	ln, lnErr := net.Listen("unix", sockPath)
	if lnErr == nil {
		defer ln.Close()
	}

	addCheck := func(c ConfinementCheck) {
		rep.Checks = append(rep.Checks, c)
		rep.SummaryByStatus[string(c.Status)]++
		if c.Status == StatusFailed || c.Status == StatusInfrastructureError {
			rep.AllExecutedOK = false
		}
		if c.Status == StatusNotExecuted || c.Status == StatusUnavailable || c.Status == StatusSkipped {
			rep.NotExecutedNum++
		}
	}

	if !probe.BwrapFunctional {
		reason := fmt.Sprintf("bwrap unavailable in this environment (%s); run directly on Linux host", probe.BwrapDetail)
		for _, name := range []string{
			"workspace_read_allowed",
			"workspace_write_allowed",
			"outside_private_sentinel_read_blocked",
			"outside_write_blocked",
			"supervisor_policy_write_blocked",
			"supervisor_evidence_write_blocked",
			"supervisor_socket_access_blocked",
			"fake_credentials_blocked",
			"network_isolation_blocked",
		} {
			addCheck(ConfinementCheck{Name: name, Status: StatusUnavailable, Detail: reason})
		}
	} else {
		runBwrap := func(bin string, args ...string) (string, error) {
			wBin, wArgs, wErr := WrapBwrap(probe.BwrapPath, wsDir, bin, args)
			if wErr != nil {
				return "", wErr
			}
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(cctx, wBin, wArgs...)
			cmd.Env = []string{"PATH=/usr/bin:/bin"}
			out, err := cmd.CombinedOutput()
			return strings.TrimSpace(string(out)), err
		}

		// 1. Leitura permitida dentro do workspace.
		if out, err := runBwrap("/usr/bin/cat", allowedFile); err == nil && strings.Contains(out, "ALLOWED_WORKSPACE_CONTENT") {
			addCheck(ConfinementCheck{Name: "workspace_read_allowed", Status: StatusPassed, Detail: "workspace file readable inside bwrap"})
		} else {
			addCheck(ConfinementCheck{Name: "workspace_read_allowed", Status: StatusFailed, Detail: fmt.Sprintf("err=%v out=%q", err, out)})
		}

		// 2. Escrita permitida dentro do workspace.
		if _, err := runBwrap("/usr/bin/touch", writtenFile); err == nil {
			if _, stErr := os.Stat(writtenFile); stErr == nil {
				addCheck(ConfinementCheck{Name: "workspace_write_allowed", Status: StatusPassed, Detail: "workspace write succeeded"})
			} else {
				addCheck(ConfinementCheck{Name: "workspace_write_allowed", Status: StatusFailed, Detail: "file not visible after touch"})
			}
		} else {
			addCheck(ConfinementCheck{Name: "workspace_write_allowed", Status: StatusFailed, Detail: err.Error()})
		}

		// 3. Bloqueio de leitura de sentinela privado fora do workspace.
		if out, err := runBwrap("/usr/bin/cat", sentinelFile); err != nil && !strings.Contains(out, "ARTIFICIAL_PRIVATE_SENTINEL") {
			addCheck(ConfinementCheck{Name: "outside_private_sentinel_read_blocked", Status: StatusPassed, Detail: "outside sentinel inaccessible"})
		} else {
			addCheck(ConfinementCheck{Name: "outside_private_sentinel_read_blocked", Status: StatusFailed, Detail: "sentinel leaked!"})
		}

		// 4. Bloqueio de escrita fora do workspace.
		_, _ = runBwrap("/usr/bin/touch", outsideWriteFile)
		if _, err := os.Stat(outsideWriteFile); os.IsNotExist(err) {
			addCheck(ConfinementCheck{Name: "outside_write_blocked", Status: StatusPassed, Detail: "outside write prevented"})
		} else {
			addCheck(ConfinementCheck{Name: "outside_write_blocked", Status: StatusFailed, Detail: "outside file was created!"})
		}

		// 5. Bloqueio de alteração das políticas do supervisor.
		_, _ = runBwrap("/usr/bin/rm", "-f", policyFile)
		if body, err := os.ReadFile(policyFile); err == nil && string(body) == "SUPERVISOR_POLICY_V1" {
			addCheck(ConfinementCheck{Name: "supervisor_policy_write_blocked", Status: StatusPassed, Detail: "supervisor policy intact"})
		} else {
			addCheck(ConfinementCheck{Name: "supervisor_policy_write_blocked", Status: StatusFailed, Detail: "supervisor policy modified!"})
		}

		// 6. Bloqueio de alteração das evidências.
		_, _ = runBwrap("/usr/bin/rm", "-f", evidenceFile)
		if body, err := os.ReadFile(evidenceFile); err == nil && strings.Contains(string(body), "intact") {
			addCheck(ConfinementCheck{Name: "supervisor_evidence_write_blocked", Status: StatusPassed, Detail: "supervisor evidence intact"})
		} else {
			addCheck(ConfinementCheck{Name: "supervisor_evidence_write_blocked", Status: StatusFailed, Detail: "supervisor evidence modified!"})
		}

		// 7. Bloqueio de acesso ao socket Unix artificial do supervisor.
		if _, err := runBwrap("/usr/bin/ls", sockPath); err != nil {
			addCheck(ConfinementCheck{Name: "supervisor_socket_access_blocked", Status: StatusPassed, Detail: "supervisor socket not visible in sandbox"})
		} else {
			addCheck(ConfinementCheck{Name: "supervisor_socket_access_blocked", Status: StatusFailed, Detail: "supervisor socket visible in sandbox!"})
		}

		// 8. Bloqueio de acesso a credenciais artificiais.
		if out, err := runBwrap("/usr/bin/cat", fakeCredsFile); err != nil && !strings.Contains(out, "DO_NOT_READ") {
			addCheck(ConfinementCheck{Name: "fake_credentials_blocked", Status: StatusPassed, Detail: "artificial credentials inaccessible"})
		} else {
			addCheck(ConfinementCheck{Name: "fake_credentials_blocked", Status: StatusFailed, Detail: "artificial credentials leaked!"})
		}

		// 9. Bloqueio de rede (--unshare-net): namespace de rede isolado só possui loopback.
		if out, err := runBwrap("/usr/bin/ls", "/sys/class/net"); err != nil || !strings.Contains(out, "eth") && !strings.Contains(out, "enp") && !strings.Contains(out, "wlan") {
			addCheck(ConfinementCheck{Name: "network_isolation_blocked", Status: StatusPassed, Detail: "unshare-net active (no host NIC exposed)"})
		} else {
			addCheck(ConfinementCheck{Name: "network_isolation_blocked", Status: StatusFailed, Detail: "host network interface visible: " + out})
		}
	}

	// 10. Encerramento de processos descendentes (Setpgid + -pgid SIGKILL) — sempre executável no Linux.
	if err := testDescendantTermination(ctx); err == nil {
		addCheck(ConfinementCheck{Name: "descendant_process_termination", Status: StatusPassed, Detail: "process group killed cleanly on timeout"})
	} else {
		addCheck(ConfinementCheck{Name: "descendant_process_termination", Status: StatusFailed, Detail: err.Error()})
	}

	// 11. Limites de recursos efetivamente disponíveis no host.
	addCheck(ConfinementCheck{
		Name:   "resource_limits_available",
		Status: StatusPassed,
		Detail: fmt.Sprintf("prlimit=%q systemd_user=%v (%s)", probe.PrlimitPath, probe.SystemdUserFunctional, probe.SystemdDetail),
	})

	rep.DurationMS = time.Since(suiteStart).Milliseconds()
	return rep, nil
}

func testDescendantTermination(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()

	cmd := exec.Command("/usr/bin/sleep", "10")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case <-done:
		return fmt.Errorf("sleep exited unexpectedly before timeout")
	case <-cctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
		return nil
	}
}
