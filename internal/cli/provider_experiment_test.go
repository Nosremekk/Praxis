package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFakeExperimentBinary(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "fake-agy")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0o700); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	return bin
}

func TestProviderExperiment_FailClosedWithoutAuthorization(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := Run([]string{"provider-experiment"}, &stdout, &stderr, func(string) string { return "" })
	if code != ExitUsage {
		t.Fatalf("expected ExitUsage (%d), got %d (stderr=%s)", ExitUsage, code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "bloqueado fail-closed") {
		t.Fatalf("expected fail-closed notice in stderr, got: %s", stderr.String())
	}
}

func TestProviderExperiment_DryRunAndAuthorizedFakeExecution(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre os.WriteFile de scripts
	// executáveis temporários e fork()/exec() concorrentes sob -race.
	bin := writeFakeExperimentBinary(t, `
if [ "$1" = "--version" ]; then
  echo "1.5.21"
  exit 0
fi
echo '{"result":"PRAXIS_OK","model":"gemini-4-hydrogen-low","tool_calls":[],"usage":{"input_tokens":8,"output_tokens":2}}'
`)

	// 1. Dry-run exibe sintaxe corrigida --print=<prompt> sem executar inferência
	var dryOut, dryErr bytes.Buffer
	code := Run([]string{"provider-experiment", "-dry-run", "-binary", bin}, &dryOut, &dryErr, func(string) string { return "" })
	if code != ExitOK {
		t.Fatalf("expected ExitOK for dry-run, got %d (stderr=%s)", code, dryErr.String())
	}
	var dryRep ProviderExperimentReport
	if err := json.Unmarshal(dryOut.Bytes(), &dryRep); err != nil {
		t.Fatalf("unmarshal dry-run report: %v", err)
	}
	if dryRep.Mode != "dry_run" || dryRep.ProviderVersion != "1.5.21" || len(dryRep.CommandPreview) == 0 {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	if !dryRep.Settings.PreparedLocally || dryRep.Settings.AppliedLocally {
		t.Fatalf("expected native dry-run settings prepared_locally=true and applied_locally=false, got %+v", dryRep.Settings)
	}
	lastPreview := dryRep.CommandPreview[len(dryRep.CommandPreview)-1]
	if lastPreview != "--print=Responda exatamente com: PRAXIS_OK" {
		t.Fatalf("expected --print=<prompt> at end of command_preview, got %q", lastPreview)
	}

	// 2. Execução autorizada com binário fake que retorna modelo + tool_calls=[] satisfaz todos os 8 critérios
	evDir := t.TempDir()
	var runOut, runErr bytes.Buffer
	code = Run([]string{
		"provider-experiment",
		"-binary", bin,
		"-model", "gemini-4-hydrogen-low",
		"-timeout", "10s",
		"-evidence-dir", evDir,
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
	}, &runOut, &runErr, func(string) string { return "" })
	if code != ExitOK {
		t.Fatalf("expected ExitOK for authorized experiment, got %d (stdout=%s stderr=%s)", code, runOut.String(), runErr.String())
	}

	var rep ProviderExperimentReport
	if err := json.Unmarshal(runOut.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal experiment report: %v", err)
	}
	if !rep.AllCriteriaMet || rep.Simulated || rep.ObservedOutput != "PRAXIS_OK" || rep.ExitCode != 0 {
		t.Fatalf("expected all criteria met and non-simulated PRAXIS_OK, got %+v", rep)
	}
	if rep.Settings.ConfirmedExternally != "unknown" || !rep.Settings.AppliedLocally {
		t.Fatalf("expected honest settings status, got %+v", rep.Settings)
	}
	if _, err := os.Stat(rep.EvidenceFile); err != nil {
		t.Fatalf("expected evidence file at %s: %v", rep.EvidenceFile, err)
	}
}

func TestProviderExperiment_HonestCriteriaWhenEvidenceIncompleteOrFailed(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre os.WriteFile de scripts
	// executáveis temporários e fork()/exec() concorrentes sob -race.

	// Caso A: workspace intacto, mas sem model nem tool_calls no JSON -> NÃO pode marcar all_criteria_met=true
	binIncomplete := writeFakeExperimentBinary(t, `
if [ "$1" = "--version" ]; then
  echo "1.5.21"
  exit 0
fi
echo '{"result":"PRAXIS_OK"}'
`)
	var outA, errA bytes.Buffer
	codeA := Run([]string{
		"provider-experiment",
		"-binary", binIncomplete,
		"-evidence-dir", t.TempDir(),
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
	}, &outA, &errA, func(string) string { return "" })
	if codeA != ExitError {
		t.Fatalf("expected ExitError when model/tools evidence is unknown, got %d", codeA)
	}
	var repA ProviderExperimentReport
	if err := json.Unmarshal(outA.Bytes(), &repA); err != nil {
		t.Fatalf("unmarshal repA: %v", err)
	}
	if repA.ObservedModel != "unknown" || repA.Criteria.ModelIdentified {
		t.Fatalf("expected observed_model=unknown and model_identified=false, got %+v", repA)
	}
	if !repA.WorkspaceClean || repA.NoEditToolsExecutedState != "unknown" || repA.Criteria.NoEditToolsExecuted {
		t.Fatalf("expected workspace_clean=true but no_edit_tools_executed=false/unknown, got %+v", repA)
	}
	if repA.AllCriteriaMet {
		t.Fatalf("all_criteria_met must be false when evidence is incomplete")
	}

	// Caso B: falha exit code 2 preserva stderr sanitizado e stdout no relatório salvo
	binFail := writeFakeExperimentBinary(t, `
if [ "$1" = "--version" ]; then
  echo "1.5.21"
  exit 0
fi
echo 'stdout diagnostic'
echo 'Error: bad arg with Bearer secret_token_999' >&2
exit 2
`)
	evDirB := t.TempDir()
	var outB, errB bytes.Buffer
	codeB := Run([]string{
		"provider-experiment",
		"-binary", binFail,
		"-evidence-dir", evDirB,
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
	}, &outB, &errB, func(string) string { return "" })
	if codeB != ExitError {
		t.Fatalf("expected ExitError on exit code 2, got %d", codeB)
	}
	var repB ProviderExperimentReport
	if err := json.Unmarshal(outB.Bytes(), &repB); err != nil {
		t.Fatalf("unmarshal repB: %v", err)
	}
	if repB.ExitCode != 2 || repB.FailureStage != "subprocess" {
		t.Fatalf("expected exit_code=2 and failure_stage=subprocess, got exit=%d stage=%q err=%q", repB.ExitCode, repB.FailureStage, repB.Error)
	}
	if !strings.Contains(repB.StderrPreview, "Error: bad arg with Bearer [REDACTED]") {
		t.Fatalf("expected sanitized stderr_preview, got %q", repB.StderrPreview)
	}
	if strings.Contains(repB.StderrPreview, "secret_token_999") {
		t.Fatalf("secret token leaked into report stderr_preview")
	}
	if repB.StdoutPreview != "stdout diagnostic" {
		t.Fatalf("expected stdout_preview preserved, got %q", repB.StdoutPreview)
	}
}

func TestProviderExperiment_PodmanBackendDryRunResidualRisksAndFakeRun(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY sob -race.

	fakeAgy := writeFakeExperimentBinary(t, `echo "1.5.22"`)
	runArgsLog := filepath.Join(t.TempDir(), "podman_run_args.txt")
	fakePodman := writeFakeExperimentBinary(t, `
case "$1" in
  info) echo '{"version":{"Version":"5.8.9"},"host":{"cgroupVersion":"v2","cgroupManager":"systemd","networkBackend":"netavark","ociRuntime":{"name":"crun"},"security":{"rootless":true,"selinuxEnabled":true,"seccompProfilePath":"/usr/share/containers/seccomp.json"}}}' ; exit 0 ;;
  image)
    if [ "$2" = "exists" ]; then exit 0; fi
    echo "sha256:31d245c206114c2e3a12b6f7e1987194b5049204f28df57a2257fd5d68bad76e 162cf5827347"
    exit 0 ;;
  run)
    printf '%s\n' "$@" > "`+runArgsLog+`"
    printf '%s\n' '{"conversation_id":"00000000-0000-0000-0000-000000000000","status":"SUCCESS","response":"PRAXIS_OK\n","duration_seconds":1.5,"num_turns":1,"usage":{"input_tokens":10805,"output_tokens":38,"thinking_tokens":32,"cache_read_tokens":0,"total_tokens":10843}}'
    exit 0 ;;
  inspect) echo '{"OOMKilled":false,"ExitCode":0}'; exit 0 ;;
  rm) exit 0 ;;
esac
`)
	dedHome := t.TempDir()

	// 1. Dry-run confinado exibe fingerprint, BinarySHA256, todas as montagens efetivas,
	// semântica correta de settings (prepared_locally=true, applied_locally=false) e os 6 riscos residuais pendentes.
	var outDry, errDry bytes.Buffer
	code := Run([]string{
		"provider-experiment",
		"-backend", "podman",
		"-dry-run",
		"-binary", fakeAgy,
		"-podman-binary", fakePodman,
		"-dedicated-home", dedHome,
		"-timeout", "60s",
	}, &outDry, &errDry, func(string) string { return "" })
	if code != ExitOK {
		t.Fatalf("expected ExitOK for podman dry-run, got %d (stderr=%s)", code, errDry.String())
	}
	var dryRep ProviderExperimentReport
	if err := json.Unmarshal(outDry.Bytes(), &dryRep); err != nil {
		t.Fatalf("unmarshal podman dry-run: %v", err)
	}
	if dryRep.Backend != "podman_rootless" || dryRep.ProviderVersion != "1.5.22" || dryRep.BinarySHA256 == "" || dryRep.ConfigFingerprint == "" {
		t.Fatalf("expected podman_rootless with version 1.5.22, BinarySHA256 and ConfigFingerprint: %+v", dryRep)
	}
	if len(dryRep.Mounts) != 3 {
		t.Fatalf("expected 3 effective mounts in dry-run (workspace, dedicated home, /opt/agy), got %d: %+v", len(dryRep.Mounts), dryRep.Mounts)
	}
	if dryRep.Mounts[0].Target != "/workspace" || dryRep.Mounts[0].ReadOnly ||
		dryRep.Mounts[1].Target != "/agent-home" || dryRep.Mounts[1].Source != dedHome || dryRep.Mounts[1].ReadOnly ||
		dryRep.Mounts[2].Target != "/opt/agy" || !dryRep.Mounts[2].ReadOnly {
		t.Fatalf("unexpected effective mounts in dry-run: %+v", dryRep.Mounts)
	}
	if !dryRep.Settings.PreparedLocally || dryRep.Settings.AppliedLocally || dryRep.Settings.ConfirmedExternally != "unknown" {
		t.Fatalf("expected dry-run settings prepared_locally=true, applied_locally=false, confirmed_externally=unknown; got %+v", dryRep.Settings)
	}
	previewJoined := strings.Join(dryRep.CommandPreview, " ")
	if strings.Contains(previewJoined, "--disable-slash-commands") {
		t.Fatalf("did not expect --disable-slash-commands in command_preview: %s", previewJoined)
	}
	for _, reqFlag := range []string{"--mode plan", "--sandbox", `--settings {"useG1Credits":false}`, "--output-format json"} {
		if !strings.Contains(previewJoined, reqFlag) {
			t.Fatalf("expected %q in command_preview, got: %s", reqFlag, previewJoined)
		}
	}
	if dryRep.ResidualRisks == nil || dryRep.ResidualRisks.AllAccepted || len(dryRep.ResidualRisks.Missing) != 6 {
		t.Fatalf("expected 6 missing residual risks in dry-run, got %+v", dryRep.ResidualRisks)
	}

	// 2. Aceitação parcial de riscos bloqueia fail-closed (sem fallback nativo)
	var outPart, errPart bytes.Buffer
	code = Run([]string{
		"provider-experiment",
		"-backend", "podman",
		"-binary", fakeAgy,
		"-podman-binary", fakePodman,
		"-dedicated-home", dedHome,
		"-timeout", "60s",
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
		"-accept-residual-risks", "no_egress_filtering,lan_access_possible",
	}, &outPart, &errPart, func(string) string { return "" })
	if code != ExitError {
		t.Fatalf("expected ExitError with partial residual risk acceptance, got %d", code)
	}

	// 3. Execução com todos os 6 riscos aceitos no fake podman coleta tokens, OOM e limpeza
	allRisks := strings.Join(AllResidualRiskCodes, ",")
	var outRun, errRun bytes.Buffer
	code = Run([]string{
		"provider-experiment",
		"-backend", "podman",
		"-binary", fakeAgy,
		"-podman-binary", fakePodman,
		"-dedicated-home", dedHome,
		"-evidence-dir", t.TempDir(),
		"-timeout", "60s",
		"-authorize-real-inference",
		"-confirm-no-paid-fallback",
		"-accept-residual-risks", allRisks,
	}, &outRun, &errRun, func(string) string { return "" })
	// Nota: code é ExitError porque o schema real não traz observed_model nem tool_calls (all_criteria_met=false)
	if code != ExitError {
		t.Fatalf("expected ExitError (all_criteria_met=false due to unknown model/tools), got %d", code)
	}
	var runRep ProviderExperimentReport
	if err := json.Unmarshal(outRun.Bytes(), &runRep); err != nil {
		t.Fatalf("unmarshal podman run report: %v", err)
	}
	if runRep.ObservedOutput != "PRAXIS_OK" || runRep.Tokens.TotalTokens != 10843 || runRep.ContainerCleanedUp == nil || !*runRep.ContainerCleanedUp {
		t.Fatalf("unexpected podman run report: %+v", runRep)
	}
	if !runRep.Settings.PreparedLocally || !runRep.Settings.AppliedLocally || runRep.Settings.ConfirmedExternally != "unknown" {
		t.Fatalf("expected real run settings prepared_locally=true, applied_locally=true, confirmed_externally=unknown; got %+v", runRep.Settings)
	}
	if len(runRep.Mounts) != 3 || strings.HasPrefix(runRep.Mounts[0].Source, "<") {
		t.Fatalf("expected 3 concrete mounts in real run report, got %+v", runRep.Mounts)
	}
	loggedArgs, err := os.ReadFile(runArgsLog)
	if err != nil {
		t.Fatalf("read podman run args log: %v", err)
	}
	for _, wantEnv := range []string{
		"HOME=/agent-home",
		"XDG_CONFIG_HOME=/agent-home/.config",
		"XDG_CACHE_HOME=/agent-home/.cache",
		"XDG_DATA_HOME=/agent-home/.local/share",
		"XDG_STATE_HOME=/agent-home/.local/state",
	} {
		if !strings.Contains(string(loggedArgs), wantEnv) {
			t.Fatalf("expected podman run args to include %q, got:\n%s", wantEnv, string(loggedArgs))
		}
	}
	if !runRep.ResidualRisks.AllAccepted || !runRep.ResidualRisks.SingleRunOnly {
		t.Fatalf("expected single-run residual risk acceptance recorded: %+v", runRep.ResidualRisks)
	}
}
