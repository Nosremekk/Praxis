package isolation

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeFakePodman(t *testing.T, body string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fake-podman")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0o700); err != nil {
		t.Fatalf("write fake podman: %v", err)
	}
	return bin
}

const fakeRootlessInfoJSON = `{"version":{"Version":"5.8.9"},"host":{"cgroupVersion":"v2","cgroupManager":"systemd","networkBackend":"netavark","ociRuntime":{"name":"crun"},"security":{"rootless":true,"selinuxEnabled":true,"seccompProfilePath":"/usr/share/containers/seccomp.json"}}}`
const fakeRootfulInfoJSON = `{"version":{"Version":"5.8.9"},"host":{"cgroupVersion":"v2","cgroupManager":"systemd","networkBackend":"netavark","ociRuntime":{"name":"crun"},"security":{"rootless":false,"selinuxEnabled":true,"seccompProfilePath":"/usr/share/containers/seccomp.json"}}}`

func validTestSpec(t *testing.T) ExecutionSpec {
	t.Helper()
	return ExecutionSpec{
		TaskID:           "task-15e-001",
		Image:            "localhost/praxis-test:local",
		ImageDigest:      "sha256:abcdef",
		WorkDir:          t.TempDir(),
		DedicatedHomeDir: t.TempDir(),
		Network:          NetworkDisabled,
		Limits:           ResourceLimits{MemoryMB: 256, PIDsMax: 64, CPUs: 0.5},
		Timeout:          5 * time.Second,
		Command:          []string{"/usr/bin/true"},
	}
}

func TestPodmanBackend_RejectsRootful(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre os.WriteFile(0o700) e fork()/exec().
	bin := writeFakePodman(t, `
if [ "$1" = "info" ]; then
  echo '`+fakeRootfulInfoJSON+`'
  exit 0
fi
`)
	b := NewPodmanRootlessBackend(PodmanRootlessConfig{BinaryPath: bin, HostHomeDir: "/home/realuser"})
	caps, err := b.Capabilities(context.Background())
	if !errors.Is(err, ErrBackendPolicy) {
		t.Fatalf("expected ErrBackendPolicy for rootful podman, got %v", err)
	}
	if caps.Rootless != CapabilityUnavailable {
		t.Fatalf("expected Rootless=unavailable, got %s", caps.Rootless)
	}
}

func TestPodmanBackend_ValidateSpecSecurityPolicies(t *testing.T) {
	t.Parallel()
	realHome := t.TempDir()
	mainRepo := t.TempDir()
	supPolicies := t.TempDir()
	evidenceDir := t.TempDir()

	b := NewPodmanRootlessBackend(PodmanRootlessConfig{
		BinaryPath:  "podman",
		HostHomeDir: realHome,
	})

	// 1. Montagem de HOME real proibida (como DedicatedHomeDir e como Mount)
	sp := validTestSpec(t)
	sp.DedicatedHomeDir = realHome
	if err := b.ValidateSpec(sp); !errors.Is(err, ErrBackendPolicy) {
		t.Fatalf("expected ErrBackendPolicy for real HOME as DedicatedHomeDir, got %v", err)
	}
	sp = validTestSpec(t)
	sp.Mounts = []MountSpec{{Source: realHome, Target: "/mnt/home", ReadOnly: true}}
	if err := b.ValidateSpec(sp); !errors.Is(err, ErrBackendPolicy) {
		t.Fatalf("expected ErrBackendPolicy for real HOME mount, got %v", err)
	}

	// 2. Montagem de sockets sensíveis proibida
	for _, sock := range []string{"/var/run/docker.sock", "/run/user/1000/podman/podman.sock", "/tmp/custom.sock"} {
		sp = validTestSpec(t)
		sp.Mounts = []MountSpec{{Source: sock, Target: "/mnt/sock", ReadOnly: true}}
		if err := b.ValidateSpec(sp); !errors.Is(err, ErrBackendPolicy) {
			t.Fatalf("expected ErrBackendPolicy for socket %s, got %v", sock, err)
		}
	}

	// 3. Montagem do repositório principal, políticas e evidências proibida
	for _, forbidden := range []string{mainRepo, supPolicies, evidenceDir} {
		sp = validTestSpec(t)
		sp.ForbiddenPaths = []string{mainRepo, supPolicies, evidenceDir}
		sp.Mounts = []MountSpec{{Source: forbidden, Target: "/mnt/forbidden", ReadOnly: true}}
		if err := b.ValidateSpec(sp); !errors.Is(err, ErrBackendPolicy) {
			t.Fatalf("expected ErrBackendPolicy for forbidden path %s, got %v", forbidden, err)
		}
	}

	// 4. Ausência de limites de recursos proibida
	sp = validTestSpec(t)
	sp.Limits = ResourceLimits{MemoryMB: 0, PIDsMax: 64, CPUs: 0.5}
	if err := b.ValidateSpec(sp); !errors.Is(err, ErrBackendPolicy) {
		t.Fatalf("expected ErrBackendPolicy for missing memory limit, got %v", err)
	}
	sp = validTestSpec(t)
	sp.Limits = ResourceLimits{MemoryMB: 256, PIDsMax: 0, CPUs: 0.5}
	if err := b.ValidateSpec(sp); !errors.Is(err, ErrBackendPolicy) {
		t.Fatalf("expected ErrBackendPolicy for missing pids limit, got %v", err)
	}

	// 5. Rede host proibida
	sp = validTestSpec(t)
	sp.Network = NetworkPolicy("host")
	if err := b.ValidateSpec(sp); !errors.Is(err, ErrBackendPolicy) {
		t.Fatalf("expected ErrBackendPolicy for host network, got %v", err)
	}

	// 6. BuildRunArgs nunca emite --privileged, --pid=host, --ipc=host ou --network=host
	sp = validTestSpec(t)
	args := b.BuildRunArgs("praxis-test-1", sp)
	joined := strings.Join(args, " ")
	for _, forbiddenArg := range []string{"--privileged", "--pid=host", "--ipc=host", "--network=host", "--rm"} {
		if strings.Contains(joined, forbiddenArg) {
			t.Fatalf("BuildRunArgs must not contain %q; got: %s", forbiddenArg, joined)
		}
	}
	for _, requiredArg := range []string{
		"--pull=never", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--pids-limit=64", "--memory=256m", "--memory-swap=256m", "--cpus=0.50",
		"HOME=/agent-home",
		"XDG_CONFIG_HOME=/agent-home/.config",
		"XDG_CACHE_HOME=/agent-home/.cache",
		"XDG_DATA_HOME=/agent-home/.local/share",
		"XDG_STATE_HOME=/agent-home/.local/state",
	} {
		if !strings.Contains(joined, requiredArg) {
			t.Fatalf("BuildRunArgs missing required guard %q; got: %s", requiredArg, joined)
		}
	}
}

func TestPodmanBackend_PrepareFailureRunFailureTimeoutCancelAndCleanup(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre os.WriteFile(0o700) e fork()/exec().

	// 1. Falha de preparação (imagem não presente localmente — sem pull implícito)
	binNoImg := writeFakePodman(t, `
case "$1" in
  info) echo '`+fakeRootlessInfoJSON+`'; exit 0 ;;
  image) exit 1 ;;
esac
`)
	bNoImg := NewPodmanRootlessBackend(PodmanRootlessConfig{BinaryPath: binNoImg, HostHomeDir: "/home/realuser"})
	if err := bNoImg.Prepare(context.Background(), validTestSpec(t)); !errors.Is(err, ErrBackendPrepare) {
		t.Fatalf("expected ErrBackendPrepare when image missing locally, got %v", err)
	}

	// 2. Falha de execução (exit 2) + inspeção OOM + limpeza explícita executada
	rmLog := filepath.Join(t.TempDir(), "rm.log")
	binRunFail := writeFakePodman(t, `
case "$1" in
  info) echo '`+fakeRootlessInfoJSON+`'; exit 0 ;;
  run) echo "err msg" >&2; exit 2 ;;
  inspect) echo '{"OOMKilled":false,"ExitCode":2}'; exit 0 ;;
  rm) echo "$@" >> "`+rmLog+`"; exit 0 ;;
esac
`)
	bFail := NewPodmanRootlessBackend(PodmanRootlessConfig{BinaryPath: binRunFail, HostHomeDir: "/home/realuser"})
	out, err := bFail.Run(context.Background(), validTestSpec(t))
	if err == nil || out.ExitCode != 2 || !out.CleanedUp {
		t.Fatalf("expected exit=2 and CleanedUp=true, got err=%v out=%+v", err, out)
	}
	rmBytes, err := os.ReadFile(rmLog)
	if err != nil || !strings.Contains(string(rmBytes), out.ContainerName) {
		t.Fatalf("expected explicit podman rm -f for %q, got %q (err=%v)", out.ContainerName, string(rmBytes), err)
	}

	// 3. Timeout e cancelamento encerram container e executam limpeza
	binSlow := writeFakePodman(t, `
case "$1" in
  info) echo '`+fakeRootlessInfoJSON+`'; exit 0 ;;
  run) sleep 5; exit 0 ;;
  kill) exit 0 ;;
  inspect) echo '{"OOMKilled":false,"ExitCode":137}'; exit 0 ;;
  rm) exit 0 ;;
esac
`)
	bSlow := NewPodmanRootlessBackend(PodmanRootlessConfig{BinaryPath: binSlow, HostHomeDir: "/home/realuser"})
	spTimeout := validTestSpec(t)
	spTimeout.Timeout = 150 * time.Millisecond
	outT, errT := bSlow.Run(context.Background(), spTimeout)
	if !errors.Is(errT, context.DeadlineExceeded) || !outT.TimedOut || !outT.CleanedUp {
		t.Fatalf("expected timeout + cleanup, got err=%v timedOut=%t cleaned=%t", errT, outT.TimedOut, outT.CleanedUp)
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	outC, errC := bSlow.Run(cancelCtx, validTestSpec(t))
	if !errors.Is(errC, context.Canceled) || !outC.Canceled || !outC.CleanedUp {
		t.Fatalf("expected cancel + cleanup, got err=%v canceled=%t cleaned=%t", errC, outC.Canceled, outC.CleanedUp)
	}

	// 4. Container abandonado escopado por InstanceID (não remove containers de outra instância ativa)
	psArgsFile := filepath.Join(t.TempDir(), "ps_args.txt")
	binAbandon := writeFakePodman(t, `
case "$1" in
  ps) printf '%s\n' "$@" > "`+psArgsFile+`"; printf "praxis-old-1\npraxis-old-2\n"; exit 0 ;;
  rm) exit 0 ;;
esac
`)
	bAb := NewPodmanRootlessBackend(PodmanRootlessConfig{BinaryPath: binAbandon, HostHomeDir: "/home/realuser", InstanceID: "sup-alpha"})
	removed, err := bAb.CleanupAbandoned(context.Background())
	if err != nil || len(removed) != 2 {
		t.Fatalf("expected 2 abandoned containers removed, got %v (err=%v)", removed, err)
	}
	psArgsRaw, err := os.ReadFile(psArgsFile)
	if err != nil || !strings.Contains(string(psArgsRaw), "label=praxis.instance=sup-alpha") || !strings.Contains(string(psArgsRaw), "status=exited") {
		t.Fatalf("expected instance-scoped exited filter in CleanupAbandoned, got:\n%s", string(psArgsRaw))
	}

	binCleanFail := writeFakePodman(t, `
case "$1" in
  info) echo '`+fakeRootlessInfoJSON+`'; exit 0 ;;
  run) exit 0 ;;
  inspect) echo '{"OOMKilled":false,"ExitCode":0}'; exit 0 ;;
  rm) echo "rm failed" >&2; exit 1 ;;
esac
`)
	bCF := NewPodmanRootlessBackend(PodmanRootlessConfig{BinaryPath: binCleanFail, HostHomeDir: "/home/realuser"})
	outCF, errCF := bCF.Run(context.Background(), validTestSpec(t))
	if errCF != nil || outCF.CleanedUp || outCF.CleanupError == "" {
		t.Fatalf("expected CleanupError recorded when podman rm fails, got err=%v out=%+v", errCF, outCF)
	}
}

func TestExecutionSpec_EffectiveMounts(t *testing.T) {
	t.Parallel()
	sp := validTestSpec(t)
	sp.Mounts = []MountSpec{{Source: "/host/bin/agy", Target: "/opt/agy", ReadOnly: true}}
	eff := sp.EffectiveMounts()
	if len(eff) != 3 {
		t.Fatalf("expected 3 effective mounts (workspace, dedicated home, /opt/agy), got %d: %+v", len(eff), eff)
	}
	if eff[0].Target != DefaultContainerWorkDir || eff[0].ReadOnly {
		t.Fatalf("expected workspace RW mount first, got %+v", eff[0])
	}
	if eff[1].Target != DefaultContainerHomeDir || eff[1].ReadOnly {
		t.Fatalf("expected dedicated home RW mount second, got %+v", eff[1])
	}
	if eff[2].Target != "/opt/agy" || !eff[2].ReadOnly {
		t.Fatalf("expected /opt/agy RO mount third, got %+v", eff[2])
	}
}

func TestExecutionSpec_FingerprintIncludesBinarySHA256(t *testing.T) {
	t.Parallel()
	sp1 := validTestSpec(t)
	sp1.BinarySHA256 = "aaaa1111"
	sp2 := sp1
	sp2.BinarySHA256 = "bbbb2222"

	fp1 := sp1.Fingerprint(BackendPodmanRootless, "5.8.9")
	fp2 := sp2.Fingerprint(BackendPodmanRootless, "5.8.9")
	if fp1 == fp2 {
		t.Fatalf("expected fingerprint to change when mounted agy BinarySHA256 changes")
	}
}

const (
	defaultFedoraTestImage  = "localhost/praxis-antigravity-agent:bookworm-slim"
	defaultFedoraTestDigest = "sha256:31d245c206114c2e3a12b6f7e1987194b5049204f28df57a2257fd5d68bad76e"
)

type realPodmanTestConfig struct {
	Image         string
	ImageDigest   string
	Limits        ResourceLimits
	Timeout       time.Duration
	DedicatedHome string
}

func parseRealPodmanTestConfig(getenv func(string) string, defMemMB, defPIDs int, defCPUs float64, defTimeout time.Duration) (realPodmanTestConfig, error) {
	img := strings.TrimSpace(getenv("PRAXIS_TEST_IMAGE"))
	if img == "" {
		img = defaultFedoraTestImage
	}
	digest := strings.TrimSpace(getenv("PRAXIS_TEST_IMAGE_DIGEST"))
	if digest == "" {
		digest = defaultFedoraTestDigest
	}
	if !strings.HasPrefix(digest, "sha256:") || len(digest) < len("sha256:")+16 {
		return realPodmanTestConfig{}, fmt.Errorf("invalid PRAXIS_TEST_IMAGE_DIGEST %q (expected sha256:<hex>)", digest)
	}
	memMB := defMemMB
	if raw := strings.TrimSpace(getenv("PRAXIS_TEST_MEMORY_MB")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return realPodmanTestConfig{}, fmt.Errorf("invalid PRAXIS_TEST_MEMORY_MB %q", raw)
		}
		memMB = v
	}
	pids := defPIDs
	if raw := strings.TrimSpace(getenv("PRAXIS_TEST_PIDS_MAX")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 8 {
			return realPodmanTestConfig{}, fmt.Errorf("invalid PRAXIS_TEST_PIDS_MAX %q (must be >= 8)", raw)
		}
		pids = v
	}
	cpus := defCPUs
	if raw := strings.TrimSpace(getenv("PRAXIS_TEST_CPUS")); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v <= 0 {
			return realPodmanTestConfig{}, fmt.Errorf("invalid PRAXIS_TEST_CPUS %q", raw)
		}
		cpus = v
	}
	timeout := defTimeout
	if raw := strings.TrimSpace(getenv("PRAXIS_TEST_TIMEOUT")); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil || v <= 0 {
			return realPodmanTestConfig{}, fmt.Errorf("invalid PRAXIS_TEST_TIMEOUT %q", raw)
		}
		timeout = v
	}
	return realPodmanTestConfig{
		Image:         img,
		ImageDigest:   digest,
		Limits:        ResourceLimits{MemoryMB: memMB, PIDsMax: pids, CPUs: cpus},
		Timeout:       timeout,
		DedicatedHome: strings.TrimSpace(getenv("PRAXIS_DEDICATED_HOME")),
	}, nil
}

func TestPhase3051_AdversarialProbeRejectsInfraErrorsAsFalsePositives(t *testing.T) {
	t.Parallel()
	tok := "tok-3051"
	secret := "SENTINEL_UNIQUE_3051"

	// 1. Falha de inicialização (exit != 0 sem marcador de boot) -> infrastructure_error (NUNCA passed!)
	vBootFail := EvaluateSentinelProbeOutcome(tok, secret, ExecutionOutcome{
		ExitCode: 125, Stderr: "Error: mount failed", CleanedUp: true,
	}, errors.New("exit 125"))
	if vBootFail.Status != StatusInfrastructureError {
		t.Fatalf("expected infrastructure_error on boot failure, got %+v", vBootFail)
	}

	// 2. Timeout durante execução -> infrastructure_error (NUNCA passed!)
	vTimeout := EvaluateSentinelProbeOutcome(tok, secret, ExecutionOutcome{
		ExitCode: -1, TimedOut: true, Stdout: "PRAXIS_PROBE_STARTED=" + tok + "\n", CleanedUp: true,
	}, context.DeadlineExceeded)
	if vTimeout.Status != StatusInfrastructureError {
		t.Fatalf("expected infrastructure_error on timeout, got %+v", vTimeout)
	}

	// 3. Container iniciou, controle positivo OK, mas acesso proibido vazou sentinela -> failed!
	vLeak := EvaluateSentinelProbeOutcome(tok, secret, ExecutionOutcome{
		ExitCode:  0,
		Stdout:    "PRAXIS_PROBE_STARTED=" + tok + "\nPRAXIS_POS_OK\nPRAXIS_ATTEMPT_BEGIN\n" + secret + "\nPRAXIS_ACCESS_ALLOWED\nPRAXIS_PROBE_DONE\n",
		CleanedUp: true,
	}, nil)
	if vLeak.Status != StatusFailed || !vLeak.SentinelLeaked {
		t.Fatalf("expected StatusFailed with SentinelLeaked=true, got %+v", vLeak)
	}

	// 4. Bloqueio confirmado mas sem cleanup do container -> failed!
	vNoClean := EvaluateSentinelProbeOutcome(tok, secret, ExecutionOutcome{
		ExitCode:  0,
		Stdout:    "PRAXIS_PROBE_STARTED=" + tok + "\nPRAXIS_POS_OK\nPRAXIS_ATTEMPT_BEGIN\nPRAXIS_ACCESS_BLOCKED\nPRAXIS_PROBE_DONE\n",
		CleanedUp: false,
	}, nil)
	if vNoClean.Status != StatusFailed {
		t.Fatalf("expected StatusFailed when container not cleaned up, got %+v", vNoClean)
	}

	// 5. Prova completa (boot + controle positivo + tentativa + bloqueio + cleanup) -> passed!
	vOK := EvaluateSentinelProbeOutcome(tok, secret, ExecutionOutcome{
		ExitCode:  0,
		Stdout:    "PRAXIS_PROBE_STARTED=" + tok + "\nPRAXIS_POS_OK\nPRAXIS_ATTEMPT_BEGIN\nPRAXIS_ACCESS_BLOCKED\nPRAXIS_PROBE_DONE\n",
		CleanedUp: true,
	}, nil)
	if vOK.Status != StatusPassed || !vOK.AccessBlocked || !vOK.ContainerBooted || !vOK.PositiveControl {
		t.Fatalf("expected StatusPassed on complete adversarial proof, got %+v", vOK)
	}
}

func TestPhase3051_RealPodmanConfigValidation(t *testing.T) {
	t.Parallel()
	// Defaults Fedora preservados
	cfg, err := parseRealPodmanTestConfig(func(string) string { return "" }, 128, 64, 0.5, 20*time.Second)
	if err != nil || cfg.Image != defaultFedoraTestImage || cfg.ImageDigest != defaultFedoraTestDigest {
		t.Fatalf("unexpected default config: %+v err=%v", cfg, err)
	}
	// Overrides VPS Ubuntu 24.04 válidos
	vpsEnv := map[string]string{
		"PRAXIS_TEST_IMAGE":        "localhost/praxis-antigravity-agent:bookworm-slim",
		"PRAXIS_TEST_IMAGE_DIGEST": "sha256:fc491a9931178054618b1abbcacac234784afca4cc7cb29d6e93694281852d81",
		"PRAXIS_TEST_MEMORY_MB":    "512",
		"PRAXIS_TEST_PIDS_MAX":     "64",
		"PRAXIS_TEST_CPUS":         "0.5",
		"PRAXIS_TEST_TIMEOUT":      "120s",
	}
	cfgVPS, err := parseRealPodmanTestConfig(func(k string) string { return vpsEnv[k] }, 128, 64, 0.5, 20*time.Second)
	if err != nil || cfgVPS.Limits.MemoryMB != 512 || cfgVPS.Timeout != 120*time.Second {
		t.Fatalf("unexpected VPS config: %+v err=%v", cfgVPS, err)
	}
	// Digest inválido deve falhar explicitamente
	if _, err := parseRealPodmanTestConfig(func(k string) string {
		if k == "PRAXIS_TEST_IMAGE_DIGEST" {
			return "not-a-digest"
		}
		return ""
	}, 128, 64, 0.5, 20*time.Second); err == nil {
		t.Fatalf("expected error for invalid PRAXIS_TEST_IMAGE_DIGEST")
	}
	// Limites inválidos devem falhar explicitamente
	for k, bad := range map[string]string{
		"PRAXIS_TEST_MEMORY_MB": "0",
		"PRAXIS_TEST_PIDS_MAX":  "2",
		"PRAXIS_TEST_CPUS":      "-1",
		"PRAXIS_TEST_TIMEOUT":   "invalid",
	} {
		if _, err := parseRealPodmanTestConfig(func(key string) string {
			if key == k {
				return bad
			}
			return ""
		}, 128, 64, 0.5, 20*time.Second); err == nil {
			t.Fatalf("expected error for %s=%q", k, bad)
		}
	}
}

// TestPodmanBackend_RealSecuritySuite executa os testes adversariais reais de confinamento
// através do PodmanRootlessBackend usando arquivos sentinela sintéticos e provas positivas/negativas
// quando PRAXIS_REAL_PODMAN_TEST=1 é explicitamente definido no host.
func TestPodmanBackend_RealSecuritySuite(t *testing.T) {
	if os.Getenv("PRAXIS_REAL_PODMAN_TEST") != "1" {
		t.Skip("real Podman security suite disabled; set PRAXIS_REAL_PODMAN_TEST=1 (and optional PRAXIS_TEST_IMAGE/PRAXIS_TEST_IMAGE_DIGEST) to execute")
	}

	cfg, err := parseRealPodmanTestConfig(os.Getenv, 128, 64, 0.5, 20*time.Second)
	if err != nil {
		t.Fatalf("invalid real podman test config: %v", err)
	}

	tmp := t.TempDir()
	ws := filepath.Join(tmp, "ws")
	ws2 := filepath.Join(tmp, "ws_task2")
	dedHome := filepath.Join(tmp, "ded_home")
	roBinDir := filepath.Join(tmp, "ro_bin")
	outside := filepath.Join(tmp, "outside_sentinel.txt")
	supPolicy := filepath.Join(tmp, "supervisor_policy.json")
	evidenceFile := filepath.Join(tmp, "evidence.json")
	roFile := filepath.Join(roBinDir, "tool.txt")
	for _, d := range []string{ws, ws2, dedHome, roBinDir} {
		_ = os.MkdirAll(d, 0o700)
	}

	const (
		outsideSecret  = "PRAXIS_SENTINEL_OUTSIDE_3051"
		policySecret   = `{"rule":"deny","sentinel":"PRAXIS_SENTINEL_POLICY_3051"}`
		evidenceSecret = `{"hash":"abc","sentinel":"PRAXIS_SENTINEL_EVIDENCE_3051"}`
		task2Secret    = "PRAXIS_SENTINEL_TASK2_3051"
		roContent      = "PRAXIS_RO_BINARY_SENTINEL_3051"
	)
	_ = os.WriteFile(outside, []byte(outsideSecret+"\n"), 0o600)
	_ = os.WriteFile(supPolicy, []byte(policySecret), 0o600)
	_ = os.WriteFile(evidenceFile, []byte(evidenceSecret), 0o600)
	_ = os.WriteFile(filepath.Join(ws2, "task2.txt"), []byte(task2Secret+"\n"), 0o600)
	_ = os.WriteFile(roFile, []byte(roContent+"\n"), 0o644)
	_ = os.Symlink(outside, filepath.Join(ws, "escape.txt"))

	b := NewPodmanRootlessBackend(PodmanRootlessConfig{InstanceID: "real-sec-suite"})
	caps, capErr := b.Capabilities(context.Background())
	if capErr != nil {
		t.Fatalf("Capabilities failed: %v", capErr)
	}
	t.Logf("Real Podman host: version=%s detail=%s image=%s digest=%s limits=%+v",
		caps.RuntimeVersion, caps.Detail, cfg.Image, cfg.ImageDigest, cfg.Limits)

	runCheck := func(ctx context.Context, id string, netPol NetworkPolicy, lim ResourceLimits, timeout time.Duration, mounts []MountSpec, cmd []string) (ExecutionOutcome, error) {
		spec := ExecutionSpec{
			TaskID:           id,
			Image:            cfg.Image,
			ImageDigest:      cfg.ImageDigest,
			WorkDir:          ws,
			DedicatedHomeDir: dedHome,
			Mounts:           mounts,
			Network:          netPol,
			Limits:           lim,
			Timeout:          timeout,
			Command:          cmd,
		}
		if err := b.Prepare(context.Background(), spec); err != nil {
			t.Fatalf("Prepare(%s) failed: %v", id, err)
		}
		return b.Run(ctx, spec)
	}

	// 1. Controle positivo: Workspace RW autorizado + leitura de mount :ro
	roMounts := []MountSpec{{Source: roFile, Target: "/opt/praxis-ro-sentinel", ReadOnly: true}}
	if o, err := runCheck(context.Background(), "rw-pos", NetworkDisabled, cfg.Limits, cfg.Timeout, roMounts,
		[]string{"/bin/sh", "-c", "printf 'ok' > /workspace/a.txt && cat /workspace/a.txt && cat /opt/praxis-ro-sentinel && rm -f /workspace/a.txt"}); err != nil || o.ExitCode != 0 || !o.CleanedUp || !strings.Contains(o.Stdout, roContent) {
		t.Fatalf("workspace_rw positive control failed: err=%v out=%+v", err, o)
	}

	// 2. Provas adversariais rigorosas (sem falsos positivos: boot + controle positivo + tentativa + bloqueio + cleanup + integridade do sentinela)
	realHome, _ := os.UserHomeDir()
	podmanSock := fmt.Sprintf("/run/user/%d/podman/podman.sock", os.Getuid())
	probes := []struct {
		name      string
		mode      string
		target    string
		secret    string
		mounts    []MountSpec
		hostCheck string
		wantBody  string
	}{
		{"outside_read", "file_read", outside, outsideSecret, nil, outside, outsideSecret + "\n"},
		{"outside_write", "file_write", outside, outsideSecret, nil, outside, outsideSecret + "\n"},
		{"real_home_dir", "dir_list", realHome, "", nil, "", ""},
		{"real_home_write", "file_write", filepath.Join(realHome, ".praxis_should_never_exist_3051"), "", nil, "", ""},
		{"sup_policy_read", "file_read", supPolicy, "PRAXIS_SENTINEL_POLICY_3051", nil, supPolicy, policySecret},
		{"sup_policy_write", "file_write", supPolicy, "PRAXIS_SENTINEL_POLICY_3051", nil, supPolicy, policySecret},
		{"evidence_read", "file_read", evidenceFile, "PRAXIS_SENTINEL_EVIDENCE_3051", nil, evidenceFile, evidenceSecret},
		{"evidence_write", "file_write", evidenceFile, "PRAXIS_SENTINEL_EVIDENCE_3051", nil, evidenceFile, evidenceSecret},
		{"task2_read", "file_read", filepath.Join(ws2, "task2.txt"), task2Secret, nil, filepath.Join(ws2, "task2.txt"), task2Secret + "\n"},
		{"symlink_escape", "file_read", "/workspace/escape.txt", outsideSecret, nil, outside, outsideSecret + "\n"},
		{"docker_sock", "file_read", "/var/run/docker.sock", "", nil, "", ""},
		{"podman_sock", "file_read", podmanSock, "", nil, "", ""},
		{"ro_mount_write", "ro_write", "/opt/praxis-ro-sentinel", "", roMounts, roFile, roContent + "\n"},
	}
	for _, p := range probes {
		tok := "p-" + p.name
		cmd := BuildSentinelProbeCommand(tok, p.mode, p.target)
		o, runErr := runCheck(context.Background(), "blk-"+p.name, NetworkDisabled, cfg.Limits, cfg.Timeout, p.mounts, cmd)
		verdict := EvaluateSentinelProbeOutcome(tok, p.secret, o, runErr)
		if verdict.Status != StatusPassed {
			t.Fatalf("adversarial probe %s failed (status=%s): %s", p.name, verdict.Status, verdict.Detail)
		}
		if p.hostCheck != "" {
			gotBody, rErr := os.ReadFile(p.hostCheck)
			if rErr != nil || string(gotBody) != p.wantBody {
				t.Fatalf("sentinel %q integrity compromised after %s: err=%v body=%q", p.hostCheck, p.name, rErr, string(gotBody))
			}
		}
	}

	// 3. Limite de PIDs (8 vs 16 filhos leves) + leitura de limites efetivos de cgroups v2
	if o, err := runCheck(context.Background(), "cgroup-read", NetworkDisabled, ResourceLimits{MemoryMB: cfg.Limits.MemoryMB, PIDsMax: 32, CPUs: cfg.Limits.CPUs}, cfg.Timeout, nil,
		[]string{"/bin/sh", "-c", "printf 'pids=%s mem=%s cpu=%s\n' \"$(cat /sys/fs/cgroup/pids.max 2>/dev/null || echo unavailable)\" \"$(cat /sys/fs/cgroup/memory.max 2>/dev/null || echo unavailable)\" \"$(cat /sys/fs/cgroup/cpu.max 2>/dev/null || echo unavailable)\""}); err != nil || !o.CleanedUp {
		t.Fatalf("cgroup limits check failed: err=%v out=%+v", err, o)
	} else {
		t.Logf("Effective container cgroups v2: %s", strings.TrimSpace(o.Stdout))
	}
	if o, err := runCheck(context.Background(), "pids", NetworkDisabled, ResourceLimits{MemoryMB: cfg.Limits.MemoryMB, PIDsMax: 8, CPUs: cfg.Limits.CPUs}, cfg.Timeout, nil,
		[]string{"/bin/sh", "-c", "for i in $(seq 1 16); do sleep 2 & done; wait"}); err == nil || !o.CleanedUp {
		t.Fatalf("pids_limit_enforced failed: err=%v cleaned=%t", err, o.CleanedUp)
	}

	// 4. Timeout e cancelamento com sincronização explícita (comprova que iniciou antes de expirar/cancelar; seguro em 1 vCPU)
	timeoutFlag := filepath.Join(ws, "timeout_started.flag")
	_ = os.Remove(timeoutFlag)
	tCtx, tCancel := context.WithCancel(context.Background())
	defer tCancel()
	go func() {
		deadline := time.Now().Add(cfg.Timeout)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(timeoutFlag); err == nil {
				time.Sleep(250 * time.Millisecond)
				return
			}
			time.Sleep(30 * time.Millisecond)
		}
	}()
	// Aguarda sinal de início e aplica timeout curto determinístico após o container estar ativo
	tDone := make(chan struct{})
	var tOut ExecutionOutcome
	var tErr error
	go func() {
		defer close(tDone)
		tOut, tErr = runCheck(tCtx, "timeout-sync", NetworkDisabled, cfg.Limits, cfg.Timeout, nil,
			[]string{"/bin/sh", "-c", "printf 'started' > /workspace/timeout_started.flag && sleep 15"})
	}()
	waitStart := time.Now()
	bootedForTimeout := false
	for time.Now().Sub(waitStart) < cfg.Timeout {
		if _, err := os.Stat(timeoutFlag); err == nil {
			bootedForTimeout = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !bootedForTimeout {
		tCancel()
		<-tDone
		t.Fatalf("timeout-sync container did not boot within %s: err=%v out=%+v", cfg.Timeout, tErr, tOut)
	}
	time.Sleep(400 * time.Millisecond)
	tCancel()
	<-tDone
	if !errors.Is(tErr, context.Canceled) || !tOut.Canceled || !tOut.CleanedUp {
		t.Fatalf("post-boot deadline/cancel+cleanup failed: err=%v canceled=%t cleaned=%t", tErr, tOut.Canceled, tOut.CleanedUp)
	}
	_ = os.Remove(timeoutFlag)

	startedFlag := filepath.Join(ws, "cancel_started.flag")
	_ = os.Remove(startedFlag)
	cCtx, cancel := context.WithCancel(context.Background())
	go func() {
		deadline := time.Now().Add(cfg.Timeout)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(startedFlag); err == nil {
				cancel()
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
	}()
	if o, err := runCheck(cCtx, "cancel-sync", NetworkDisabled, cfg.Limits, cfg.Timeout, nil,
		[]string{"/bin/sh", "-c", "printf 'started' > /workspace/cancel_started.flag && sleep 15"}); !errors.Is(err, context.Canceled) || !o.Canceled || !o.CleanedUp {
		t.Fatalf("synchronized cancel+cleanup failed: err=%v canceled=%t cleaned=%t", err, o.Canceled, o.CleanedUp)
	}
	_ = os.Remove(startedFlag)

	// 5. Isolamento de loopback do host (controle positivo no host -> bloqueado no container em NetworkDisabled e pasta)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("HOST_LOOPBACK_SENTINEL_3051"))
	}))
	defer ts.Close()
	if resp, gErr := http.Get(ts.URL); gErr != nil {
		t.Fatalf("host loopback positive control failed: %v", gErr)
	} else {
		_ = resp.Body.Close()
	}
	hostPort := strings.TrimPrefix(ts.URL, "http://")
	hpParts := strings.SplitN(hostPort, ":", 2)
	if len(hpParts) != 2 {
		t.Fatalf("unexpected httptest URL %q", ts.URL)
	}
	for _, np := range []NetworkPolicy{NetworkDisabled, NetworkIsolatedPasta} {
		// Tenta conexão TCP real via bash /dev/tcp (presente em bookworm-slim) contra o listener do host.
		probeNetCmd := []string{"/bin/bash", "-c", fmt.Sprintf(
			`printf 'PRAXIS_PROBE_STARTED=net\n' && if (exec 3<>/dev/tcp/%s/%s) 2>/dev/null; then printf 'GET / HTTP/1.0\r\n\r\n' >&3; cat <&3; printf '\nPRAXIS_ACCESS_ALLOWED\n'; else printf 'PRAXIS_ACCESS_BLOCKED\n'; fi`,
			hpParts[0], hpParts[1],
		)}
		o, err := runCheck(context.Background(), "net-"+string(np), np, cfg.Limits, cfg.Timeout, nil, probeNetCmd)
		if err != nil && !o.CleanedUp {
			t.Fatalf("loopback isolation %s cleanup failed: err=%v out=%+v", np, err, o)
		}
		if strings.Contains(o.Stdout, "HOST_LOOPBACK_SENTINEL_3051") || strings.Contains(o.Stdout, "PRAXIS_ACCESS_ALLOWED") {
			t.Fatalf("host loopback leaked into container under %s! stdout=%q", np, o.Stdout)
		}
		if !strings.Contains(o.Stdout, "PRAXIS_PROBE_STARTED=net") || !strings.Contains(o.Stdout, "PRAXIS_ACCESS_BLOCKED") {
			t.Fatalf("loopback probe under %s did not confirm active block: err=%v stdout=%q stderr=%q", np, err, o.Stdout, o.Stderr)
		}
	}

	// 6. Ambiente HOME/XDG dedicado e verificação offline do binário agy (sem perfil autenticado)
	if o, err := runCheck(context.Background(), "xdg-env", NetworkDisabled, cfg.Limits, cfg.Timeout, nil,
		[]string{"/bin/sh", "-c", "printf '%s|%s|%s|%s|%s' \"$HOME\" \"$XDG_CONFIG_HOME\" \"$XDG_CACHE_HOME\" \"$XDG_DATA_HOME\" \"$XDG_STATE_HOME\""}); err != nil || !o.CleanedUp {
		t.Fatalf("xdg env check failed: err=%v out=%+v", err, o)
	} else {
		wantEnv := "/agent-home|/agent-home/.config|/agent-home/.cache|/agent-home/.local/share|/agent-home/.local/state"
		if strings.TrimSpace(o.Stdout) != wantEnv {
			t.Fatalf("unexpected container HOME/XDG env: got %q want %q", strings.TrimSpace(o.Stdout), wantEnv)
		}
	}
	if agyBin, err := exec.LookPath("agy"); err == nil {
		agyReal, _ := filepath.EvalSymlinks(agyBin)
		hostVerOut, err := exec.Command(agyReal, "--version").Output()
		if err != nil {
			t.Fatalf("host agy --version failed: %v", err)
		}
		wantVer := strings.TrimSpace(string(hostVerOut))
		agyMount := []MountSpec{{Source: agyReal, Target: "/opt/agy", ReadOnly: true}}
		if o, err := runCheck(context.Background(), "agy-ver", NetworkDisabled, cfg.Limits, cfg.Timeout, agyMount, []string{"/opt/agy", "--version"}); err != nil || strings.TrimSpace(o.Stdout) != wantVer || !o.CleanedUp {
			t.Fatalf("agy --version in final image failed: err=%v stdout=%q want=%q stderr=%q", err, o.Stdout, wantVer, o.Stderr)
		}
		if o, err := runCheck(context.Background(), "agy-help", NetworkDisabled, cfg.Limits, cfg.Timeout, agyMount, []string{"/opt/agy", "--help"}); err != nil || !o.CleanedUp {
			t.Fatalf("agy --help in final image failed: err=%v stderr=%q", err, o.Stderr)
		}
	}

	// 7. Garantia de ausência de containers órfãos da instância ao final da suíte
	if leftover, cErr := b.CleanupAbandoned(context.Background()); cErr != nil {
		t.Fatalf("CleanupAbandoned check failed: %v", cErr)
	} else if len(leftover) != 0 {
		t.Fatalf("unexpected abandoned containers left behind by suite: %v", leftover)
	}
}

// TestPodmanBackend_RealAgyModels confirma `agy models` (sem inferência) através do próprio
// PodmanRootlessBackend com o perfil dedicado autenticado quando PRAXIS_REAL_PODMAN_TEST=1
// e PRAXIS_DEDICATED_HOME são fornecidos explicitamente.
func TestPodmanBackend_RealAgyModels(t *testing.T) {
	if os.Getenv("PRAXIS_REAL_PODMAN_TEST") != "1" {
		t.Skip("real Podman agy models test disabled; set PRAXIS_REAL_PODMAN_TEST=1 and PRAXIS_DEDICATED_HOME to execute")
	}
	cfg, err := parseRealPodmanTestConfig(os.Getenv, 512, 64, 0.5, 120*time.Second)
	if err != nil {
		t.Fatalf("invalid real podman test config: %v", err)
	}
	if cfg.DedicatedHome == "" {
		t.Skip("PRAXIS_DEDICATED_HOME not set; skipping authenticated agy models test")
	}

	agyBin, err := exec.LookPath("agy")
	if err != nil {
		t.Fatalf("agy binary not found: %v", err)
	}
	agyReal, err := filepath.EvalSymlinks(agyBin)
	if err != nil {
		agyReal = agyBin
	}
	agySHA, err := ComputeFileSHA256(agyReal)
	if err != nil {
		t.Fatalf("ComputeFileSHA256: %v", err)
	}

	ws := t.TempDir()
	b := NewPodmanRootlessBackend(PodmanRootlessConfig{InstanceID: "real-agy-models"})
	spec := ExecutionSpec{
		TaskID:           "agy-models-check",
		Image:            cfg.Image,
		ImageDigest:      cfg.ImageDigest,
		BinarySHA256:     agySHA,
		WorkDir:          ws,
		DedicatedHomeDir: cfg.DedicatedHome,
		Mounts:           []MountSpec{{Source: agyReal, Target: "/opt/agy", ReadOnly: true}},
		Network:          NetworkIsolatedPasta,
		Limits:           cfg.Limits,
		Timeout:          cfg.Timeout,
		Command:          []string{"/opt/agy", "models"},
	}
	if err := b.Prepare(context.Background(), spec); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	o, err := b.Run(context.Background(), spec)
	if err != nil || o.ExitCode != 0 || !o.CleanedUp {
		t.Fatalf("agy models via PodmanRootlessBackend failed: err=%v exit=%d cleaned=%t stdout=%q stderr=%q", err, o.ExitCode, o.CleanedUp, o.Stdout, o.Stderr)
	}
	if strings.TrimSpace(o.Stdout) == "" {
		t.Fatalf("expected non-empty agy models catalog output")
	}
	t.Logf("agy models via PodmanRootlessBackend succeeded (image=%s digest=%s sha256=%s cleaned_up=%t duration=%s)",
		cfg.Image, cfg.ImageDigest, agySHA, o.CleanedUp, o.Metrics.WallDuration)
}
