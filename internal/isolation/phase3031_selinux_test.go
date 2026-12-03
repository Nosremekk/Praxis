package isolation

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPhase3031_PodmanWithoutSELinuxOmitsZLabelsAndPOSIXShellJSON(t *testing.T) {
	// 11. Ausência de SELinux (ex.: Ubuntu 24.04 com AppArmor) -> omite :Z e :z nas montagens!
	fakePodman := filepath.Join(t.TempDir(), "fake-podman")
	script := `#!/bin/sh
case "$1" in
  info)
    printf '%s\n' '{"version":{"Version":"4.9.3"},"host":{"cgroupVersion":"v2","cgroupManager":"systemd","networkBackend":"netavark","ociRuntime":{"name":"crun"},"security":{"rootless":true,"selinuxEnabled":false,"seccompProfilePath":"/usr/share/containers/seccomp.json"}}}'
    exit 0 ;;
esac
exit 0
`
	if err := os.WriteFile(fakePodman, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake podman: %v", err)
	}

	b := NewPodmanRootlessBackend(PodmanRootlessConfig{BinaryPath: fakePodman, InstanceID: "ubuntu-test"})
	caps, err := b.Capabilities(context.Background())
	if err != nil {
		t.Fatalf("Capabilities failed: %v", err)
	}
	if caps.RuntimeVersion != "4.9.3" || caps.MACLabeling != CapabilityUnknown {
		t.Fatalf("unexpected caps for non-SELinux host: %+v", caps)
	}

	spec := ExecutionSpec{
		TaskID:           "t-ubuntu",
		Image:            "localhost/praxis-antigravity-agent:bookworm-slim",
		WorkDir:          t.TempDir(),
		DedicatedHomeDir: t.TempDir(),
		Mounts:           []MountSpec{{Source: fakePodman, Target: "/opt/agy", ReadOnly: true}},
		Network:          NetworkIsolatedPasta,
		Limits:           ResourceLimits{MemoryMB: 1024, PIDsMax: 128, CPUs: 1.0},
		Timeout:          30 * time.Second,
		Command:          []string{"/opt/agy", "--version"},
		DisableSELinux:   false,
	}
	args := b.BuildRunArgs("praxis-test-c", spec)
	joined := strings.Join(args, " ")
	if strings.Contains(joined, ":rw,Z") || strings.Contains(joined, ":ro,z") {
		t.Fatalf("mounts must omit SELinux :Z/:z labels when SELinux is disabled, got: %s", joined)
	}
	if !strings.Contains(joined, ":/workspace:rw") || !strings.Contains(joined, ":/opt/agy:ro") {
		t.Fatalf("expected clean :rw and :ro mounts, got: %s", joined)
	}

	// 8. Fixtures JSON via printf '%s\n' devem produzir JSON válido em todos os shells POSIX disponíveis (sh, bash, dash).
	payload := `{"status":"SUCCESS","response":"PRAXIS_OK\n","num_turns":1}`
	for _, sh := range []string{"/bin/sh", "bash", "dash"} {
		shPath, lErr := exec.LookPath(sh)
		if lErr != nil {
			continue
		}
		out, err := exec.Command(shPath, "-c", `printf '%s\n' '`+payload+`'`).Output()
		if err != nil {
			t.Fatalf("shell %s printf failed: %v", shPath, err)
		}
		var parsed struct {
			Status   string `json:"status"`
			Response string `json:"response"`
			NumTurns int    `json:"num_turns"`
		}
		if err := json.Unmarshal(out, &parsed); err != nil {
			t.Fatalf("shell %s produced invalid JSON (%q): %v", shPath, string(out), err)
		}
		if parsed.Status != "SUCCESS" || parsed.Response != "PRAXIS_OK\n" || parsed.NumTurns != 1 {
			t.Fatalf("shell %s unexpected parsed payload: %+v", shPath, parsed)
		}
	}
}
