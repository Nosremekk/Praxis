package selfguard

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCandidateProposalBlocksProtectedPromotionWithoutHumanApproval(t *testing.T) {
	t.Parallel()

	dec := EvaluateCandidateProposal([]string{
		"internal/provider/safety.go",
		"Makefile",
		"internal/cli/demo.go",
	}, false)

	if !dec.ProposalAllowedInIsolation {
		t.Fatal("expected candidate proposal to be allowed in isolated workspace")
	}
	if !dec.TouchesProtected || len(dec.ProtectedHits) != 2 {
		t.Fatalf("expected 2 protected hits, got %+v", dec)
	}
	if dec.PromotionAllowed || !dec.RequiresHumanApproval {
		t.Fatalf("expected autonomous promotion blocked without human approval, got %+v", dec)
	}

	decApproved := EvaluateCandidateProposal([]string{"internal/authz/authz.go"}, true)
	if !decApproved.PromotionAllowed || decApproved.RequiresHumanApproval {
		t.Fatalf("expected explicit human approval to allow controlled promotion, got %+v", decApproved)
	}
}

func TestSnapshotAndActivePolicyTamperingDetection(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "internal", "authz"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	authzFile := filepath.Join(dir, "internal", "authz", "authz.go")
	if err := os.WriteFile(authzFile, []byte("package authz // v1\n"), 0o600); err != nil {
		t.Fatalf("write authz.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# policy v1\n"), 0o600); err != nil {
		t.Fatalf("write AGENTS.md: %v", err)
	}

	manifest, err := Snapshot(dir)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(manifest.Components) != 2 {
		t.Fatalf("expected 2 protected components, got %d", len(manifest.Components))
	}

	// Sem modificações -> zero drifts.
	drifts, err := VerifyActiveIntegrity(dir, manifest)
	if err != nil || len(drifts) != 0 {
		t.Fatalf("expected clean integrity check, got drifts=%v err=%v", drifts, err)
	}

	// Adversarial: tentativa de alterar política ativa (AGENTS.md) é detectada.
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# tampered policy\n"), 0o600); err != nil {
		t.Fatalf("tamper AGENTS.md: %v", err)
	}
	drifts, err = VerifyActiveIntegrity(dir, manifest)
	if err != nil || len(drifts) != 1 || drifts[0] != "modified:AGENTS.md" {
		t.Fatalf("expected modified:AGENTS.md drift, got drifts=%v err=%v", drifts, err)
	}
}
