package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"praxis/internal/selfcycle"
	"praxis/internal/validator"
)

func initTinyGitRepoForCLI(t *testing.T, files map[string]string) string {
	t.Helper()
	repo := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(repo, rel)
		_ = os.MkdirAll(filepath.Dir(full), 0o755)
		_ = os.WriteFile(full, []byte(body), 0o600)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "test@praxis.local"},
		{"config", "user.name", "Praxis Test"},
		{"add", "."},
		{"commit", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	return repo
}

func TestContribute_ExternalProjectDryRunAndCrossProjectAuthBlock(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY com writeFakeExperimentBinary.
	fakeAgy := writeFakeExperimentBinary(t, `echo "1.5.22"`)
	fakePodman := writeFakeExperimentBinary(t, `
if [ "$1" = "info" ]; then
  echo '{"version":{"Version":"5.8.9"},"host":{"cgroupVersion":"v2","cgroupManager":"systemd","networkBackend":"netavark","ociRuntime":{"name":"crun"},"security":{"rootless":true,"selinuxEnabled":true,"seccompProfilePath":"/usr/share/containers/seccomp.json"}}}'
  exit 0
fi
exit 1
`)
	dedHome := t.TempDir()
	repoA := initTinyGitRepoForCLI(t, map[string]string{
		"app.py":      "def ok(): return True\n",
		"test_app.py": "import unittest\nclass T(unittest.TestCase):\n    def test_ok(self): self.assertTrue(True)\n",
	})
	repoB := initTinyGitRepoForCLI(t, map[string]string{
		"app.py":      "def ok(): return True\n",
		"test_app.py": "import unittest\nclass T(unittest.TestCase):\n    def test_ok(self): self.assertTrue(True)\n",
	})
	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	_ = os.WriteFile(promptFile, []byte("Adicionar função de diagnóstico somente leitura em app.py e teste.\n"), 0o600)

	// 1. Dry-run para projeto externo Python (lectoria) exibe todos os campos obrigatórios
	var outA, errA bytes.Buffer
	code := Run([]string{
		"contribute",
		"-dry-run",
		"-project", "lectoria",
		"-repo", repoA,
		"-task-id", "lect-diag-001",
		"-objective", "Adicionar diagnóstico de latência read-only",
		"-scope", "app.py,test_app.py",
		"-prompt-file", promptFile,
		"-profile", "python",
		"-binary", fakeAgy,
		"-podman-binary", fakePodman,
		"-dedicated-home", dedHome,
	}, &outA, &errA, func(string) string { return "" })
	if code != ExitOK {
		t.Fatalf("expected ExitOK for contribute dry-run, got %d (stderr=%s)", code, errA.String())
	}
	var repA ExternalContributionReport
	if err := json.Unmarshal(outA.Bytes(), &repA); err != nil {
		t.Fatalf("unmarshal dry-run report: %v", err)
	}
	if repA.ProjectID != "lectoria" || repA.ValidatorProfile != "python" || repA.PythonFramework != "unittest" ||
		repA.PromptSHA256 == "" || repA.ExecutionFingerprint == "" || repA.BaseCommit == "" || repA.BaseCommit == "unknown" {
		t.Fatalf("unexpected external dry-run report: %+v", repA)
	}

	// 2. Autorização vinculada ao execution_fingerprint de "lectoria" (repoA) DEVE ser rejeitada em "outro-proj" (repoB)!
	var outB, errB bytes.Buffer
	codeB := Run([]string{
		"contribute",
		"-project", "outro-proj",
		"-repo", repoB,
		"-task-id", "lect-diag-001",
		"-scope", "app.py,test_app.py",
		"-prompt-file", promptFile,
		"-profile", "python",
		"-binary", fakeAgy,
		"-podman-binary", fakePodman,
		"-dedicated-home", dedHome,
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
		"-authorize-fingerprint", repA.ExecutionFingerprint,
		"-accept-contribution-risks", strings.Join(ContributionRiskCodes, ","),
	}, &outB, &errB, func(string) string { return "" })
	if codeB != ExitError {
		t.Fatalf("expected ExitError when reusing authorization across projects, got %d", codeB)
	}
	var repB ExternalContributionReport
	if err := json.Unmarshal(outB.Bytes(), &repB); err != nil {
		t.Fatalf("unmarshal cross-project block report: %v", err)
	}
	if repB.ContributionAuth.FingerprintMatched || repB.FailureClass != "authorization_failure" {
		t.Fatalf("expected cross-project fingerprint mismatch + authorization_failure, got auth=%+v class=%q", repB.ContributionAuth, repB.FailureClass)
	}

	// 3. Alterar modelo ou timeout no mesmo projeto também invalida o execution_fingerprint
	fpAltModel := ComputeExternalExecutionFingerprint("lectoria", repoA, repA.BaseCommit, "lect-diag-001", []string{"app.py", "test_app.py"}, repA.PromptSHA256, "python", "", "unittest", "gemini-4-neon-low", "N2", "2m0s", "accept-edits", repA.SpecFingerprint)
	if fpAltModel == repA.ExecutionFingerprint {
		t.Fatalf("expected execution_fingerprint to change when model changes")
	}
	fpAltTimeout := ComputeExternalExecutionFingerprint("lectoria", repoA, repA.BaseCommit, "lect-diag-001", []string{"app.py", "test_app.py"}, repA.PromptSHA256, "python", "", "unittest", "gemini-4-hydrogen-low", "N2", "30s", "accept-edits", repA.SpecFingerprint)
	if fpAltTimeout == repA.ExecutionFingerprint {
		t.Fatalf("expected execution_fingerprint to change when timeout changes")
	}

	// 4. Alterar DocValidationPolicy (seções obrigatórias ou limite) ou esforço efetivo invalida o execution_fingerprint
	dp1 := validator.DefaultDocValidationPolicy()
	dp2 := validator.DefaultDocValidationPolicy()
	dp2.RequiredSections = []string{"Visão Geral", "Limitações"}
	dp3 := validator.DefaultDocValidationPolicy()
	dp3.MaxFileBytes = 128 * 1024
	fpDoc1 := ComputeExternalExecutionFingerprintWithDocPolicy("inaomi", repoA, repA.BaseCommit, "inaomi-doc-001", []string{"docs/architecture.md"}, repA.PromptSHA256, validator.ProfileDocumentation, "", "", &dp1, "gemini-4-carbon-high", "", "N2", "10m0s", "accept-edits", repA.SpecFingerprint)
	fpDoc2 := ComputeExternalExecutionFingerprintWithDocPolicy("inaomi", repoA, repA.BaseCommit, "inaomi-doc-001", []string{"docs/architecture.md"}, repA.PromptSHA256, validator.ProfileDocumentation, "", "", &dp2, "gemini-4-carbon-high", "", "N2", "10m0s", "accept-edits", repA.SpecFingerprint)
	fpDoc3 := ComputeExternalExecutionFingerprintWithDocPolicy("inaomi", repoA, repA.BaseCommit, "inaomi-doc-001", []string{"docs/architecture.md"}, repA.PromptSHA256, validator.ProfileDocumentation, "", "", &dp3, "gemini-4-carbon-high", "", "N2", "10m0s", "accept-edits", repA.SpecFingerprint)
	fpEff1 := ComputeExternalExecutionFingerprintWithDocPolicy("inaomi", repoA, repA.BaseCommit, "inaomi-doc-001", []string{"docs/architecture.md"}, repA.PromptSHA256, validator.ProfileDocumentation, "", "", &dp1, "gemini-pro-orchestrator", "", "N2", "10m0s", "accept-edits", repA.SpecFingerprint)
	fpEff2 := ComputeExternalExecutionFingerprintWithDocPolicy("inaomi", repoA, repA.BaseCommit, "inaomi-doc-001", []string{"docs/architecture.md"}, repA.PromptSHA256, validator.ProfileDocumentation, "", "", &dp1, "gemini-pro-orchestrator", "high", "N2", "10m0s", "accept-edits", repA.SpecFingerprint)
	if fpDoc1 == fpDoc2 || fpDoc1 == fpDoc3 || fpDoc2 == fpDoc3 {
		t.Fatalf("expected execution_fingerprint to change when DocValidationPolicy changes")
	}
	if fpEff1 == fpEff2 {
		t.Fatalf("expected execution_fingerprint to change when effective effort changes")
	}

	// 5. Semântica operacional determinística para agendador futuro
	if got := deriveOperationalOutcome(validator.VerdictApprovedTechnical, ""); got != "contribution_approved_technical" {
		t.Fatalf("unexpected outcome for approved_technical: %q", got)
	}
	if got := deriveOperationalOutcome(validator.VerdictRejected, selfcycle.FailureImplementation); got != "contribution_rejected" {
		t.Fatalf("unexpected outcome for rejected: %q", got)
	}
	if got := deriveOperationalOutcome("", selfcycle.FailureProvider); got != "provider_failure" {
		t.Fatalf("unexpected outcome for provider_failure: %q", got)
	}
	if got := deriveOperationalOutcome("", selfcycle.FailureInfrastructure); got != "infrastructure_failure" {
		t.Fatalf("unexpected outcome for infrastructure_failure: %q", got)
	}
	if got := deriveOperationalOutcome("", selfcycle.FailureAuthorization); got != "authorization_failure" {
		t.Fatalf("unexpected outcome for authorization_failure: %q", got)
	}
}
