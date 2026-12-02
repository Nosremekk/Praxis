package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSelfRevalidate_FailClosedWithoutArgsOrAuthorization(t *testing.T) {
	t.Parallel()

	// 1. Sem -source-evidence / -source-worktree -> ExitUsage
	var out1, err1 bytes.Buffer
	if code := Run([]string{"self-revalidate"}, &out1, &err1, func(string) string { return "" }); code != ExitUsage {
		t.Fatalf("expected ExitUsage without source args, got %d (stderr=%s)", code, err1.String())
	}

	// 2. Sem -dry-run e sem -authorize-recovery -> ExitUsage fail-closed
	var out2, err2 bytes.Buffer
	if code := Run([]string{
		"self-revalidate",
		"-source-evidence", t.TempDir(),
		"-source-worktree", t.TempDir(),
	}, &out2, &err2, func(string) string { return "" }); code != ExitUsage {
		t.Fatalf("expected ExitUsage without authorization, got %d (stderr=%s)", code, err2.String())
	}
	if !strings.Contains(err2.String(), "bloqueado fail-closed") {
		t.Fatalf("expected fail-closed message in stderr, got: %s", err2.String())
	}

	// 3. Dry-run sobre bundle ausente/inválido reporta erro estruturado e ExitError
	var out3, err3 bytes.Buffer
	if code := Run([]string{
		"self-revalidate",
		"-dry-run",
		"-source-evidence", t.TempDir(),
		"-source-worktree", t.TempDir(),
	}, &out3, &err3, func(string) string { return "" }); code != ExitError {
		t.Fatalf("expected ExitError on invalid dry-run evidence, got %d (stderr=%s)", code, err3.String())
	}
	var rep SelfRevalidateReport
	if err := json.Unmarshal(out3.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal dry-run report: %v", err)
	}
	if rep.Mode != "dry_run" || rep.Eligible || rep.Provenance.NewInferenceCalls != 0 || rep.Provenance.RecoveryMode != "deterministic" {
		t.Fatalf("unexpected dry-run report: %+v", rep)
	}
}
