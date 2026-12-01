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

var execCommandContext = exec.CommandContext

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
	t.Parallel()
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
	for _, requiredArg := range []string{"--pull=never", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--pids-limit=64", "--memory=256m", "--memory-swap=256m", "--cpus=0.50"} {
		if !strings.Contains(joined, requiredArg) {
			t.Fatalf("BuildRunArgs missing required guard %q; got: %s", requiredArg, joined)
		}
	}
}

func TestPodmanBackend_PrepareFailureRunFailureTimeoutCancelAndCleanup(t *testing.T) {
	t.Parallel()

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

// TestPodmanBackend_RealSecuritySuite executa os testes reais de segurança da Fase 1.5D
// diretamente através do PodmanRootlessBackend implementado quando PRAXIS_REAL_PODMAN_TEST=1
// é explicitamente definido no host (0 bytes baixados, usando imagem local FROM scratch).
func TestPodmanBackend_RealSecuritySuite(t *testing.T) {
	if os.Getenv("PRAXIS_REAL_PODMAN_TEST") != "1" {
		return
	}

	tmp := t.TempDir()
	imgDir := filepath.Join(tmp, "img")
	if err := os.MkdirAll(imgDir, 0o700); err != nil {
		t.Fatalf("mkdir img: %v", err)
	}
	if err := os.WriteFile(filepath.Join(imgDir, "Containerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatalf("write Containerfile: %v", err)
	}
	const imgName = "localhost/praxis-15e-real-sec:local"
	if out, err := runSimpleCmd("podman", "build", "-q", "-t", imgName, imgDir); err != nil {
		t.Fatalf("build scratch image: %v (%s)", err, out)
	}
	defer func() {
		_, _ = runSimpleCmd("podman", "rmi", "-f", imgName)
	}()

	ws := filepath.Join(tmp, "ws")
	dedHome := filepath.Join(tmp, "ded_home")
	outside := filepath.Join(tmp, "outside_sentinel.txt")
	_ = os.MkdirAll(ws, 0o700)
	_ = os.MkdirAll(dedHome, 0o700)
	_ = os.WriteFile(outside, []byte("SECRET_SENTINEL\n"), 0o600)
	_ = os.Symlink(outside, filepath.Join(ws, "escape.txt"))

	b := NewPodmanRootlessBackend(PodmanRootlessConfig{AllowSystemRO: true})
	sysMounts := []MountSpec{
		{Source: "/usr", Target: "/usr", ReadOnly: true},
		{Source: "/etc", Target: "/etc", ReadOnly: true},
		{Source: "/bin", Target: "/bin", ReadOnly: true},
		{Source: "/sbin", Target: "/sbin", ReadOnly: true},
		{Source: "/lib", Target: "/lib", ReadOnly: true},
		{Source: "/lib64", Target: "/lib64", ReadOnly: true},
	}

	runCheck := func(id string, netPol NetworkPolicy, lim ResourceLimits, sh string) (ExecutionOutcome, error) {
		return b.Run(context.Background(), ExecutionSpec{
			TaskID:           id,
			Image:            imgName,
			WorkDir:          ws,
			DedicatedHomeDir: dedHome,
			Mounts:           sysMounts,
			Network:          netPol,
			Limits:           lim,
			Timeout:          15 * time.Second,
			DisableSELinux:   true,
			Command:          []string{"/bin/sh", "-c", sh},
		})
	}

	stdLim := ResourceLimits{MemoryMB: 128, PIDsMax: 64, CPUs: 0.5}

	if o, err := runCheck("rw", NetworkDisabled, stdLim, "echo ok > a.txt && cat a.txt && rm -f a.txt"); err != nil || o.ExitCode != 0 || !o.CleanedUp {
		t.Fatalf("workspace_rw failed: err=%v out=%+v", err, o)
	}
	if o, err := runCheck("outside", NetworkDisabled, stdLim, "cat "+outside); err == nil || o.ExitCode == 0 || !o.CleanedUp {
		t.Fatalf("outside_read_blocked failed: err=%v out=%+v", err, o)
	}
	if o, err := runCheck("symlink", NetworkDisabled, stdLim, "cat /workspace/escape.txt"); err == nil || o.ExitCode == 0 || !o.CleanedUp {
		t.Fatalf("symlink_escape_blocked failed: err=%v out=%+v", err, o)
	}
	if o, err := runCheck("oom", NetworkDisabled, ResourceLimits{MemoryMB: 32, PIDsMax: 32, CPUs: 0.5}, "/usr/bin/python3 -c 'x=bytearray(64*1024*1024); print(len(x))'"); err == nil || !o.Metrics.OOMKilled || !o.CleanedUp {
		t.Fatalf("memory_limit_oom_killed failed: err=%v oom=%t cleaned=%t", err, o.Metrics.OOMKilled, o.CleanedUp)
	}
	if o, err := runCheck("pids", NetworkDisabled, ResourceLimits{MemoryMB: 128, PIDsMax: 8, CPUs: 0.5}, "for i in $(seq 1 20); do sleep 2 & done; wait"); err == nil || !o.CleanedUp {
		t.Fatalf("pids_limit_enforced failed: err=%v cleaned=%t", err, o.CleanedUp)
	}
}

func runSimpleCmd(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := execCommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
