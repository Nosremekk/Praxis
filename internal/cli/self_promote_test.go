package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestSelfPromote_FailClosedWithoutApprovalAndDryRun(t *testing.T) {
	t.Parallel()

	// 1. Sem flags obrigatórias -> ExitUsage
	var out1, err1 bytes.Buffer
	if code := Run([]string{"self-promote"}, &out1, &err1, func(string) string { return "" }); code != ExitUsage {
		t.Fatalf("expected ExitUsage without source/manifest args, got %d (stderr=%s)", code, err1.String())
	}

	// 2. Sem -dry-run e sem -authorize-promotion / -approved-by -> ExitUsage fail-closed
	var out2, err2 bytes.Buffer
	if code := Run([]string{
		"self-promote",
		"-source-evidence", t.TempDir(),
		"-source-worktree", t.TempDir(),
		"-manifest-hash", "deadbeef",
	}, &out2, &err2, func(string) string { return "" }); code != ExitUsage {
		t.Fatalf("expected ExitUsage without promotion authorization, got %d (stderr=%s)", code, err2.String())
	}
	if !strings.Contains(err2.String(), "bloqueado fail-closed") {
		t.Fatalf("expected fail-closed notice in stderr, got: %s", err2.String())
	}

	// 3. Dry-run sobre bundle inválido retorna JSON estruturado e ExitError
	var out3, err3 bytes.Buffer
	if code := Run([]string{
		"self-promote",
		"-dry-run",
		"-source-evidence", t.TempDir(),
		"-source-worktree", t.TempDir(),
		"-manifest-hash", "deadbeef",
	}, &out3, &err3, func(string) string { return "" }); code != ExitError {
		t.Fatalf("expected ExitError for invalid evidence bundle in dry-run, got %d", code)
	}
	var rep SelfPromoteReport
	if err := json.Unmarshal(out3.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal dry-run report: %v", err)
	}
	if rep.Mode != "dry_run" || rep.Plan.Eligible || rep.Authorized {
		t.Fatalf("unexpected dry-run report: %+v", rep)
	}
}
