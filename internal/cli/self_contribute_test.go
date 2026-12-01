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

	bin := writeFakeExperimentBinary(t, `
if [ "$1" = "--version" ]; then
  echo "1.5.21"
  exit 0
fi
echo "SHOULD_NOT_EXECUTE_INFERENCE" >&2
exit 99
`)

	// 2. Dry-run exibe plano, escopo restrito e diagnóstico de confinamento sem inferência
	var out2, err2 bytes.Buffer
	if code := Run([]string{"self-contribute", "-dry-run", "-binary", bin}, &out2, &err2, func(string) string { return "" }); code != ExitOK {
		t.Fatalf("expected ExitOK for dry-run, got %d (stderr=%s)", code, err2.String())
	}
	var dryRep SelfContributeReport
	if err := json.Unmarshal(out2.Bytes(), &dryRep); err != nil {
		t.Fatalf("unmarshal dry-run report: %v", err)
	}
	if dryRep.Mode != "dry_run" || dryRep.AuthLevel != "N2" || dryRep.HumanApproval != "not_issued" {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	if len(dryRep.AllowedScope) != 2 || dryRep.AllowedScope[0] != "internal/version/version.go" {
		t.Fatalf("unexpected allowed scope: %v", dryRep.AllowedScope)
	}
	if dryRep.ConfinementCheck.ExternalConfinementGuaranteed {
		t.Fatalf("expected ExternalConfinementGuaranteed=false for agy CLI transport")
	}

	// 3. Mesmo com flags de autorização, bloqueia fail-closed por confinamento externo não garantido (sem chamar binário)
	var out3, err3 bytes.Buffer
	if code := Run([]string{
		"self-contribute",
		"-binary", bin,
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
	}, &out3, &err3, func(string) string { return "" }); code != ExitError {
		t.Fatalf("expected ExitError when external agent confinement is blocked, got %d", code)
	}
	var blkRep SelfContributeReport
	if err := json.Unmarshal(out3.Bytes(), &blkRep); err != nil {
		t.Fatalf("unmarshal blocked report: %v", err)
	}
	if !strings.Contains(blkRep.Error, "agent external confinement blocked fail-closed") {
		t.Fatalf("expected confinement block error, got %q", blkRep.Error)
	}
}
