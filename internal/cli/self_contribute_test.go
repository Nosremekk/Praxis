package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSelfContribute_FailClosedDryRunAndConfinementBlock(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY sob -race com writeFakeExperimentBinary.

	// 1. Sem flags de autorização -> ExitUsage fail-closed
	var out1, err1 bytes.Buffer
	if code := Run([]string{"self-contribute"}, &out1, &err1, func(string) string { return "" }); code != ExitUsage {
		t.Fatalf("expected ExitUsage without auth flags, got %d (stderr=%s)", code, err1.String())
	}

	fakeAgy := writeFakeExperimentBinary(t, `echo "1.5.22"`)
	fakePodman := writeFakeExperimentBinary(t, `
if [ "$1" = "info" ]; then
  echo '{"version":{"Version":"5.8.9"},"host":{"cgroupVersion":"v2","cgroupManager":"systemd","networkBackend":"netavark","ociRuntime":{"name":"crun"},"security":{"rootless":true,"selinuxEnabled":true,"seccompProfilePath":"/usr/share/containers/seccomp.json"}}}'
  exit 0
fi
if [ "$1" = "image" ]; then
  exit 1
fi
echo "SHOULD_NOT_RUN_CONTAINER" >&2
exit 99
`)
	dedHome := t.TempDir()

	// 2. Dry-run exibe todos os campos obrigatórios (sem segredos), mounts efetivos,
	// XDG env, settings preparados (não aplicados), propriedades desconhecidas e bloqueios reais.
	var out2, err2 bytes.Buffer
	if code := Run([]string{
		"self-contribute",
		"-dry-run",
		"-binary", fakeAgy,
		"-podman-binary", fakePodman,
		"-dedicated-home", dedHome,
	}, &out2, &err2, func(string) string { return "" }); code != ExitOK {
		t.Fatalf("expected ExitOK for dry-run, got %d (stderr=%s)", code, err2.String())
	}
	var dryRep SelfContributeReport
	if err := json.Unmarshal(out2.Bytes(), &dryRep); err != nil {
		t.Fatalf("unmarshal dry-run report: %v", err)
	}
	if dryRep.Mode != "dry_run" || dryRep.Backend != "podman_rootless" || dryRep.NetworkPolicy != "pasta" {
		t.Fatalf("unexpected dry-run backend/network: %+v", dryRep)
	}
	if dryRep.ProviderVersion != "1.5.22" || dryRep.BinarySHA256 == "" || dryRep.ConfigFingerprint == "" {
		t.Fatalf("expected version 1.5.22, BinarySHA256 and ConfigFingerprint: %+v", dryRep)
	}
	if dryRep.ExecutionMode != "accept-edits" || !dryRep.InternalSandboxRequested {
		t.Fatalf("expected execution_mode=accept-edits and internal_sandbox_requested=true: %+v", dryRep)
	}
	if len(dryRep.Mounts) != 3 || dryRep.Mounts[0].Target != "/workspace" || dryRep.Mounts[1].Target != "/agent-home" || dryRep.Mounts[2].Target != "/opt/agy" || !dryRep.Mounts[2].ReadOnly {
		t.Fatalf("expected 3 effective mounts (/workspace, /agent-home, /opt/agy:ro), got %+v", dryRep.Mounts)
	}
	if len(dryRep.XDGEnv) != 5 {
		t.Fatalf("expected 5 HOME/XDG env vars, got %v", dryRep.XDGEnv)
	}
	if !dryRep.Settings.PreparedLocally || dryRep.Settings.AppliedLocally || dryRep.Settings.ConfirmedExternally != "unknown" {
		t.Fatalf("expected dry-run settings prepared=true applied=false confirmed=unknown, got %+v", dryRep.Settings)
	}
	if len(dryRep.ProviderUnknownProperties) == 0 || len(dryRep.ResidualRisksRequiringHumanDecision) < 7 {
		t.Fatalf("expected explicit unknown properties and 7 contribution residual risks, got unknown=%d risks=%d",
			len(dryRep.ProviderUnknownProperties), len(dryRep.ResidualRisksRequiringHumanDecision))
	}
	if dryRep.ContributionAuth == nil || dryRep.ContributionAuth.AllAuthorized || dryRep.ContributionAuth.ScopeHash == "" {
		t.Fatalf("expected unauthorized contribution_auth with scope_hash in dry-run, got %+v", dryRep.ContributionAuth)
	}
	if dryRep.ConfinementCheck.ExternalConfinementGuaranteed || len(dryRep.BlockingReasons) == 0 {
		t.Fatalf("expected confinement blocked with explicit blocking_reasons in dry-run: %+v", dryRep)
	}

	// 3. Reutilizar códigos de risco da inferência PRAXIS_OK + fingerprint errado bloqueia fail-closed
	var out3, err3 bytes.Buffer
	if code := Run([]string{
		"self-contribute",
		"-binary", fakeAgy,
		"-podman-binary", fakePodman,
		"-dedicated-home", dedHome,
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
		"-authorize-fingerprint", "wrong-fingerprint",
		"-accept-contribution-risks", strings.Join(AllResidualRiskCodes, ","),
	}, &out3, &err3, func(string) string { return "" }); code != ExitError {
		t.Fatalf("expected ExitError when reusing PRAXIS_OK risks / wrong fingerprint, got %d", code)
	}
	var blkRep SelfContributeReport
	if err := json.Unmarshal(out3.Bytes(), &blkRep); err != nil {
		t.Fatalf("unmarshal blocked report: %v", err)
	}
	if blkRep.ContributionAuth.FingerprintMatched || blkRep.ContributionAuth.AllRisksAccepted {
		t.Fatalf("expected both fingerprint and contribution-specific risks rejected, got %+v", blkRep.ContributionAuth)
	}
	if blkRep.FailureClass != "authorization_failure" {
		t.Fatalf("expected failure_class=authorization_failure, got %q", blkRep.FailureClass)
	}

	// 4. Mesmo com fingerprint exato e todos os 7 riscos aceitos, falha de verificação real
	// do backend (imagem ausente no fakePodman) continua bloqueando fail-closed!
	var out4, err4 bytes.Buffer
	if code := Run([]string{
		"self-contribute",
		"-binary", fakeAgy,
		"-podman-binary", fakePodman,
		"-dedicated-home", dedHome,
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
		"-authorize-fingerprint", dryRep.ConfigFingerprint,
		"-accept-contribution-risks", strings.Join(ContributionRiskCodes, ","),
	}, &out4, &err4, func(string) string { return "" }); code != ExitError {
		t.Fatalf("expected ExitError when backend preflight fails despite accepted risks, got %d", code)
	}
	var preflightFailRep SelfContributeReport
	if err := json.Unmarshal(out4.Bytes(), &preflightFailRep); err != nil {
		t.Fatalf("unmarshal preflight fail report: %v", err)
	}
	if !strings.Contains(preflightFailRep.Error, "agent external confinement blocked fail-closed") {
		t.Fatalf("expected confinement block error when backend prepare fails, got %q", preflightFailRep.Error)
	}
	if preflightFailRep.FailureClass != "infrastructure_failure" {
		t.Fatalf("expected failure_class=infrastructure_failure on backend preflight fail, got %q", preflightFailRep.FailureClass)
	}
	if preflightFailRep.StageTimings == nil || preflightFailRep.StageTimings.Preparation == "" {
		t.Fatalf("expected stage_timings.preparation recorded on preflight fail, got %+v", preflightFailRep.StageTimings)
	}
}
