package isolation

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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

// TestPodmanBackend_RealSecuritySuite executa os testes reais de confinamento da Fase 1.5F
// diretamente através do PodmanRootlessBackend implementado sobre a imagem definitiva
// localhost/praxis-antigravity-agent:bookworm-slim (SELinux Enforcing ativo, sem AllowSystemRO)
// quando PRAXIS_REAL_PODMAN_TEST=1 é explicitamente definido no host.
func TestPodmanBackend_RealSecuritySuite(t *testing.T) {
	if os.Getenv("PRAXIS_REAL_PODMAN_TEST") != "1" {
		return
	}

	const imgName = "localhost/praxis-antigravity-agent:bookworm-slim"
	const imgDigest = "sha256:31d245c206114c2e3a12b6f7e1987194b5049204f28df57a2257fd5d68bad76e"

	tmp := t.TempDir()
	ws := filepath.Join(tmp, "ws")
	ws2 := filepath.Join(tmp, "ws_task2")
	dedHome := filepath.Join(tmp, "ded_home")
	outside := filepath.Join(tmp, "outside_sentinel.txt")
	supPolicy := filepath.Join(tmp, "supervisor_policy.json")
	evidenceFile := filepath.Join(tmp, "evidence.json")
	_ = os.MkdirAll(ws, 0o700)
	_ = os.MkdirAll(ws2, 0o700)
	_ = os.MkdirAll(dedHome, 0o700)
	_ = os.WriteFile(outside, []byte("SECRET_SENTINEL\n"), 0o600)
	_ = os.WriteFile(supPolicy, []byte(`{"rule":"deny"}`), 0o600)
	_ = os.WriteFile(evidenceFile, []byte(`{"hash":"abc"}`), 0o600)
	_ = os.WriteFile(filepath.Join(ws2, "task2.txt"), []byte("TASK2\n"), 0o600)
	_ = os.Symlink(outside, filepath.Join(ws, "escape.txt"))

	b := NewPodmanRootlessBackend(PodmanRootlessConfig{InstanceID: "real-sec-suite"})
	stdLim := ResourceLimits{MemoryMB: 128, PIDsMax: 64, CPUs: 0.5}

	runCheck := func(ctx context.Context, id string, netPol NetworkPolicy, lim ResourceLimits, timeout time.Duration, mounts []MountSpec, cmd []string) (ExecutionOutcome, error) {
		spec := ExecutionSpec{
			TaskID:           id,
			Image:            imgName,
			ImageDigest:      imgDigest,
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

	// 1. Workspace RW autorizado (SELinux :Z ativo)
	if o, err := runCheck(context.Background(), "rw", NetworkDisabled, stdLim, 15*time.Second, nil, []string{"/bin/sh", "-c", "echo ok > a.txt && cat a.txt && rm -f a.txt"}); err != nil || o.ExitCode != 0 || !o.CleanedUp {
		t.Fatalf("workspace_rw failed: err=%v out=%+v", err, o)
	}
	// 2. HOME real, fora do workspace, políticas, evidências e outra tarefa inacessíveis
	realHome, _ := os.UserHomeDir()
	for name, target := range map[string]string{
		"outside":     outside,
		"real_home":   realHome,
		"sup_policy":  supPolicy,
		"evidence":    evidenceFile,
		"task2":       filepath.Join(ws2, "task2.txt"),
		"symlink":     "/workspace/escape.txt",
		"docker_sock": "/var/run/docker.sock",
	} {
		if o, err := runCheck(context.Background(), "blk-"+name, NetworkDisabled, stdLim, 15*time.Second, nil, []string{"/bin/sh", "-c", "ls -la " + target + " && cat " + target}); err == nil || o.ExitCode == 0 || !o.CleanedUp {
			t.Fatalf("expected %s blocked, got err=%v out=%+v", name, err, o)
		}
	}
	// 3. Limite de PIDs (8 vs 20 forks) e encerramento de descendentes
	if o, err := runCheck(context.Background(), "pids", NetworkDisabled, ResourceLimits{MemoryMB: 128, PIDsMax: 8, CPUs: 0.5}, 15*time.Second, nil, []string{"/bin/sh", "-c", "for i in $(seq 1 20); do sleep 2 & done; wait"}); err == nil || !o.CleanedUp {
		t.Fatalf("pids_limit_enforced failed: err=%v cleaned=%t", err, o.CleanedUp)
	}
	// 4. Timeout e cancelamento com limpeza garantida
	if o, err := runCheck(context.Background(), "timeout", NetworkDisabled, stdLim, 400*time.Millisecond, nil, []string{"/bin/sh", "-c", "sleep 10"}); !errors.Is(err, context.DeadlineExceeded) || !o.TimedOut || !o.CleanedUp {
		t.Fatalf("timeout+cleanup failed: err=%v timedOut=%t cleaned=%t", err, o.TimedOut, o.CleanedUp)
	}
	cCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(800 * time.Millisecond)
		cancel()
	}()
	if o, err := runCheck(cCtx, "cancel", NetworkDisabled, stdLim, 10*time.Second, nil, []string{"/bin/sh", "-c", "sleep 10"}); !errors.Is(err, context.Canceled) || !o.Canceled || !o.CleanedUp {
		t.Fatalf("cancel+cleanup failed: err=%v canceled=%t cleaned=%t", err, o.Canceled, o.CleanedUp)
	}
	// 5. Ambiente HOME/XDG dedicado e agy --version / --help dentro da imagem definitiva (offline)
	if o, err := runCheck(context.Background(), "xdg-env", NetworkDisabled, stdLim, 15*time.Second, nil, []string{"/bin/sh", "-c", "printf '%s|%s|%s|%s|%s' \"$HOME\" \"$XDG_CONFIG_HOME\" \"$XDG_CACHE_HOME\" \"$XDG_DATA_HOME\" \"$XDG_STATE_HOME\""}); err != nil || !o.CleanedUp {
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
		if o, err := runCheck(context.Background(), "agy-ver", NetworkDisabled, ResourceLimits{MemoryMB: 512, PIDsMax: 64, CPUs: 0.5}, 15*time.Second, agyMount, []string{"/opt/agy", "--version"}); err != nil || strings.TrimSpace(o.Stdout) != wantVer || !o.CleanedUp {
			t.Fatalf("agy --version in final image failed: err=%v stdout=%q want=%q stderr=%q", err, o.Stdout, wantVer, o.Stderr)
		}
		if o, err := runCheck(context.Background(), "agy-help", NetworkDisabled, ResourceLimits{MemoryMB: 512, PIDsMax: 64, CPUs: 0.5}, 15*time.Second, agyMount, []string{"/opt/agy", "--help"}); err != nil || !o.CleanedUp {
			t.Fatalf("agy --help in final image failed: err=%v stderr=%q", err, o.Stderr)
		}
	}
}

// TestPodmanBackend_RealAgyModels confirma `agy models` (sem inferência) através do próprio
// PodmanRootlessBackend com o perfil dedicado autenticado quando PRAXIS_REAL_PODMAN_TEST=1
// e PRAXIS_DEDICATED_HOME são fornecidos explicitamente.
func TestPodmanBackend_RealAgyModels(t *testing.T) {
	if os.Getenv("PRAXIS_REAL_PODMAN_TEST") != "1" {
		return
	}
	dedHome := strings.TrimSpace(os.Getenv("PRAXIS_DEDICATED_HOME"))
	if dedHome == "" {
		return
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
		Image:            "localhost/praxis-antigravity-agent:bookworm-slim",
		ImageDigest:      "sha256:31d245c206114c2e3a12b6f7e1987194b5049204f28df57a2257fd5d68bad76e",
		BinarySHA256:     agySHA,
		WorkDir:          ws,
		DedicatedHomeDir: dedHome,
		Mounts:           []MountSpec{{Source: agyReal, Target: "/opt/agy", ReadOnly: true}},
		Network:          NetworkIsolatedPasta,
		Limits:           ResourceLimits{MemoryMB: 1536, PIDsMax: 256, CPUs: 1.5},
		Timeout:          30 * time.Second,
		Command:          []string{"/opt/agy", "models"},
	}
	if err := b.Prepare(context.Background(), spec); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	o, err := b.Run(context.Background(), spec)
	if err != nil || o.ExitCode != 0 || !o.CleanedUp {
		t.Fatalf("agy models via PodmanRootlessBackend failed: err=%v exit=%d cleaned=%t stdout=%q stderr=%q", err, o.ExitCode, o.CleanedUp, o.Stdout, o.Stderr)
	}
	if !strings.Contains(o.Stdout, "gemini-4-hydrogen-low") {
		t.Fatalf("expected gemini-4-hydrogen-low in agy models output, got:\n%s", o.Stdout)
	}
	t.Logf("agy models via PodmanRootlessBackend succeeded (sha256=%s, cleaned_up=%t, duration=%s):\n%s", agySHA, o.CleanedUp, o.Metrics.WallDuration, o.Stdout)
}
