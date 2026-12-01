package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSelfContribute_FailClosedDryRunAndConfinementBlock(t *testing.T) {
	t.Parallel()

	// 1. Sem flags de autorização -> ExitUsage fail-closed
	var out1, err1 bytes.Buffer
	if code := Run([]string{"self-contribute"}, &out1, &err1, func(string) string { return "" }); code != ExitUsage {
		t.Fatalf("expected ExitUsage without auth flags, got %d (stderr=%s)", code, err1.String())
	}

	fakePodman := writeFakeExperimentBinary(t, `
if [ "$1" = "info" ]; then
  echo '{"version":{"Version":"5.8.9"},"host":{"cgroupVersion":"v2","cgroupManager":"systemd","networkBackend":"netavark","ociRuntime":{"name":"crun"},"security":{"rootless":true,"selinuxEnabled":true,"seccompProfilePath":"/usr/share/containers/seccomp.json"}}}'
  exit 0
fi
echo "SHOULD_NOT_RUN_CONTAINER" >&2
exit 99
`)

	// 2. Dry-run exibe todos os campos obrigatórios (sem segredos) e bloqueios reais
	var out2, err2 bytes.Buffer
	if code := Run([]string{"self-contribute", "-dry-run", "-podman-binary", fakePodman}, &out2, &err2, func(string) string { return "" }); code != ExitOK {
		t.Fatalf("expected ExitOK for dry-run, got %d (stderr=%s)", code, err2.String())
	}
	var dryRep SelfContributeReport
	if err := json.Unmarshal(out2.Bytes(), &dryRep); err != nil {
		t.Fatalf("unmarshal dry-run report: %v", err)
	}
	if dryRep.Mode != "dry_run" || dryRep.Backend != "podman_rootless" || dryRep.NetworkPolicy != "pasta" {
		t.Fatalf("unexpected dry-run backend/network: %+v", dryRep)
	}
	if dryRep.Image != selfContributeDefaultImage || dryRep.ImageDigest != selfContributeDefaultImageDigest || len(dryRep.Mounts) == 0 {
		t.Fatalf("expected final image/digest/mounts in dry-run: %+v", dryRep)
	}
	if len(dryRep.ResidualRisksRequiringHumanDecision) < 6 {
		t.Fatalf("expected explicit residual risks in dry-run, got %d", len(dryRep.ResidualRisksRequiringHumanDecision))
	}
	if dryRep.ResourceLimits.MemoryMB <= 0 || dryRep.ResourceLimits.PIDsMax <= 0 || dryRep.ResourceLimits.CPUs <= 0 {
		t.Fatalf("expected explicit resource limits in dry-run: %+v", dryRep.ResourceLimits)
	}
	if dryRep.ConfinementCheck.ExternalConfinementGuaranteed || len(dryRep.BlockingReasons) == 0 {
		t.Fatalf("expected confinement blocked with explicit blocking_reasons in dry-run: %+v", dryRep)
	}

	// 3. Mesmo com flags de autorização, bloqueia fail-closed sem chamar podman run
	var out3, err3 bytes.Buffer
	if code := Run([]string{
		"self-contribute",
		"-podman-binary", fakePodman,
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
	}, &out3, &err3, func(string) string { return "" }); code != ExitError {
		t.Fatalf("expected ExitError when confinement is not verified, got %d", code)
	}
	var blkRep SelfContributeReport
	if err := json.Unmarshal(out3.Bytes(), &blkRep); err != nil {
		t.Fatalf("unmarshal blocked report: %v", err)
	}
	if !strings.Contains(blkRep.Error, "agent external confinement blocked fail-closed") {
		t.Fatalf("expected confinement block error, got %q", blkRep.Error)
	}
}
