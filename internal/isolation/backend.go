package isolation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"time"
)

// BackendKind identifica o backend de execução de processos isolados.
type BackendKind string

const (
	BackendUnknown        BackendKind = "unknown"
	BackendBubblewrap     BackendKind = "bubblewrap"
	BackendPodmanRootless BackendKind = "podman_rootless"
)

// CapabilityStatus diferencia rigorosamente o grau de evidência de cada capacidade.
type CapabilityStatus string

const (
	CapabilityAnnounced   CapabilityStatus = "announced"
	CapabilityConfigured  CapabilityStatus = "configured"
	CapabilityVerified    CapabilityStatus = "verified"
	CapabilityUnavailable CapabilityStatus = "unavailable"
	CapabilityUnknown     CapabilityStatus = "unknown"
)

// NetworkPolicy especifica explicitamente a política de rede solicitada para o ambiente.
type NetworkPolicy string

const (
	NetworkDisabled         NetworkPolicy = "none"
	NetworkIsolatedPasta    NetworkPolicy = "pasta"           // namespace isolado sem filtragem de egress
	NetworkEgressRestricted NetworkPolicy = "egress_filtered" // futuro: rede interna + proxy
)

var (
	ErrBackendUnavailable = errors.New("execution backend unavailable")
	ErrBackendPolicy      = errors.New("execution backend security policy violation")
	ErrBackendPrepare     = errors.New("execution backend prepare failed")
	ErrBackendCleanup     = errors.New("execution backend cleanup failed")
)

// BackendCapabilityReport descreve o estado de cada garantia de isolamento sem
// forçar backends heterogêneos a aparentarem garantias equivalentes.
type BackendCapabilityReport struct {
	Kind                    BackendKind      `json:"kind"`
	RuntimeVersion          string           `json:"runtime_version"`
	Rootless                CapabilityStatus `json:"rootless"`
	ReadOnlyRootFS          CapabilityStatus `json:"read_only_rootfs"`
	FilesystemIsolation     CapabilityStatus `json:"filesystem_isolation"`
	PIDNamespace            CapabilityStatus `json:"pid_namespace"`
	HostLoopbackIsolatedNet CapabilityStatus `json:"host_loopback_isolated_net"`
	EgressFiltering         CapabilityStatus `json:"egress_filtering"`
	CgroupMemoryLimit       CapabilityStatus `json:"cgroup_memory_limit"`
	CgroupPIDsLimit         CapabilityStatus `json:"cgroup_pids_limit"`
	CgroupCPULimit          CapabilityStatus `json:"cgroup_cpu_limit"`
	Seccomp                 CapabilityStatus `json:"seccomp"`
	NoNewPrivileges         CapabilityStatus `json:"no_new_privileges"`
	MACLabeling             CapabilityStatus `json:"mac_labeling"` // SELinux ou AppArmor
	OCIProjectImages        CapabilityStatus `json:"oci_project_images"`
	Detail                  string           `json:"detail,omitempty"`
}

// MountSpec descreve uma montagem explícita e controlada no ambiente isolado.
type MountSpec struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
}

// ResourceLimits define limites configuráveis por tarefa (sem valores mágicos fixos).
type ResourceLimits struct {
	MemoryMB int     `json:"memory_mb"`
	PIDsMax  int     `json:"pids_max"`
	CPUs     float64 `json:"cpus"`
}

// ExecutionSpec descreve a especificação completa, determinística e auditável
// de uma execução isolada através de um ExecutionBackend.
type ExecutionSpec struct {
	TaskID           string            `json:"task_id"`
	Image            string            `json:"image"`
	ImageDigest      string            `json:"image_digest,omitempty"`
	BinarySHA256     string            `json:"binary_sha256,omitempty"` // vincula executável externo montado (ex.: agy) às evidências
	WorkDir          string            `json:"work_dir"`
	ContainerWorkDir string            `json:"container_work_dir,omitempty"`
	DedicatedHomeDir string            `json:"dedicated_home_dir,omitempty"`
	Mounts           []MountSpec       `json:"mounts,omitempty"`
	Network          NetworkPolicy     `json:"network"`
	Limits           ResourceLimits    `json:"limits"`
	Timeout          time.Duration     `json:"timeout"`
	Env              []string          `json:"-"` // nunca serializar valores de env
	Command          []string          `json:"command"`
	ForbiddenPaths   []string          `json:"-"` // caminhos proibidos do host (repo principal, $HOME real, políticas, evidências)
	DisableSELinux   bool              `json:"disable_selinux,omitempty"`
	Labels           map[string]string `json:"labels,omitempty"`
}

// EffectiveMounts retorna todas as montagens efetivas aplicadas pelo backend,
// incluindo o workspace descartável/autorizado, o perfil dedicado (quando informado)
// e todas as montagens explícitas adicionais (ex.: /opt/agy:ro).
func (s ExecutionSpec) EffectiveMounts() []MountSpec {
	out := make([]MountSpec, 0, len(s.Mounts)+2)
	if s.WorkDir != "" {
		target := s.ContainerWorkDir
		if target == "" {
			target = DefaultContainerWorkDir
		}
		out = append(out, MountSpec{
			Source:   s.WorkDir,
			Target:   target,
			ReadOnly: false,
		})
	}
	if s.DedicatedHomeDir != "" {
		out = append(out, MountSpec{
			Source:   s.DedicatedHomeDir,
			Target:   DefaultContainerHomeDir,
			ReadOnly: false,
		})
	}
	out = append(out, s.Mounts...)
	return out
}

// DedicatedHomeEnv retorna as variáveis de ambiente determinísticas que vinculam
// HOME e os diretórios XDG ao perfil dedicado montado em /agent-home.
func DedicatedHomeEnv() []string {
	return []string{
		"HOME=" + DefaultContainerHomeDir,
		"XDG_CONFIG_HOME=" + DefaultContainerHomeDir + "/.config",
		"XDG_CACHE_HOME=" + DefaultContainerHomeDir + "/.cache",
		"XDG_DATA_HOME=" + DefaultContainerHomeDir + "/.local/share",
		"XDG_STATE_HOME=" + DefaultContainerHomeDir + "/.local/state",
	}
}

// ComputeFileSHA256 calcula deterministicamente o SHA-256 de um executável ou arquivo local.
func ComputeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Fingerprint calcula um hash determinístico da configuração efetiva de segurança
// (backend, imagem, digest, mounts, rede, limites) para invalidar verificações
// anteriores sempre que qualquer parâmetro relevante mudar.
func (s ExecutionSpec) Fingerprint(kind BackendKind, runtimeVersion string) string {
	type fpMount struct {
		Source   string `json:"s"`
		Target   string `json:"t"`
		ReadOnly bool   `json:"ro"`
	}
	mounts := make([]fpMount, 0, len(s.Mounts))
	for _, m := range s.Mounts {
		mounts = append(mounts, fpMount{Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly})
	}
	sort.Slice(mounts, func(i, j int) bool {
		if mounts[i].Target != mounts[j].Target {
			return mounts[i].Target < mounts[j].Target
		}
		return mounts[i].Source < mounts[j].Source
	})
	payload := struct {
		Kind      BackendKind    `json:"k"`
		Runtime   string         `json:"r"`
		Image     string         `json:"img"`
		Digest    string         `json:"dig"`
		BinSHA    string         `json:"bin_sha,omitempty"`
		Home      string         `json:"home"`
		Mounts    []fpMount      `json:"m"`
		Net       NetworkPolicy  `json:"net"`
		Limits    ResourceLimits `json:"lim"`
		NoSELinux bool           `json:"noselinux"`
	}{
		Kind:      kind,
		Runtime:   runtimeVersion,
		Image:     s.Image,
		Digest:    s.ImageDigest,
		BinSHA:    s.BinarySHA256,
		Home:      s.DedicatedHomeDir,
		Mounts:    mounts,
		Net:       s.Network,
		Limits:    s.Limits,
		NoSELinux: s.DisableSELinux,
	}
	b, _ := json.Marshal(payload)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ResourceMetrics registra métricas reais observadas do ambiente de execução,
// distinguindo explicitamente métricas indisponíveis de zeros artificiais.
type ResourceMetrics struct {
	WallDuration     time.Duration `json:"wall_duration"`
	CgroupMemoryPeak int64         `json:"cgroup_memory_peak_bytes,omitempty"`
	CgroupMemoryCurr int64         `json:"cgroup_memory_current_bytes,omitempty"`
	CPUUsageNanos    int64         `json:"cpu_usage_nanos,omitempty"`
	PIDsPeak         int64         `json:"pids_peak,omitempty"`
	OOMKilled        bool          `json:"oom_killed"`
	MetricsAvailable bool          `json:"metrics_available"`
	MetricsNote      string        `json:"metrics_note,omitempty"`
}

// ExecutionOutcome consolida o resultado determinístico de ExecutionBackend.Run.
type ExecutionOutcome struct {
	ContainerName    string                  `json:"container_name,omitempty"`
	ExitCode         int                     `json:"exit_code"`
	Stdout           string                  `json:"stdout,omitempty"`
	Stderr           string                  `json:"stderr,omitempty"`
	StdoutTruncated  bool                    `json:"stdout_truncated"`
	StderrTruncated  bool                    `json:"stderr_truncated"`
	Canceled         bool                    `json:"canceled"`
	TimedOut         bool                    `json:"timed_out"`
	CleanedUp        bool                    `json:"cleaned_up"`
	CleanupError     string                  `json:"cleanup_error,omitempty"`
	Metrics          ResourceMetrics         `json:"metrics"`
	GuaranteesReport BackendCapabilityReport `json:"guarantees_report"`
	ConfigHash       string                  `json:"config_hash"`
}

// ExecutionBackend define a abstração mínima para backends de execução isolada.
// Não força garantias equivalentes entre backends heterogêneos.
type ExecutionBackend interface {
	Kind() BackendKind
	Capabilities(ctx context.Context) (BackendCapabilityReport, error)
	Prepare(ctx context.Context, spec ExecutionSpec) error
	Run(ctx context.Context, spec ExecutionSpec) (ExecutionOutcome, error)
	Cleanup(ctx context.Context, containerName string) error
}

// FormatLimitsSummary produz um resumo legível dos limites configurados.
func (l ResourceLimits) FormatLimitsSummary() string {
	return fmt.Sprintf("memory=%dMiB pids=%d cpus=%.2f", l.MemoryMB, l.PIDsMax, l.CPUs)
}
