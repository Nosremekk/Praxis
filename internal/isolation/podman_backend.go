package isolation

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	DefaultPodmanBinary     = "podman"
	maxPodmanStdoutBytes    = 1 * 1024 * 1024 // 1 MiB
	maxPodmanStderrBytes    = 64 * 1024       // 64 KiB
	podmanInfoTimeout       = 10 * time.Second
	podmanCleanupTimeout    = 10 * time.Second
	podmanKillGracePeriod   = 300 * time.Millisecond
	DefaultContainerWorkDir = "/workspace"
	DefaultContainerHomeDir = "/agent-home"
)

// PodmanRootlessConfig configura o backend Podman rootless sem opções inseguras.
type PodmanRootlessConfig struct {
	BinaryPath    string
	HostHomeDir   string // usado para impedir montagem acidental do $HOME real
	InstanceID    string // identifica esta instância do Praxis para isolar CleanupAbandoned
	AllowSystemRO bool   // permite mounts :ro de /usr, /etc, /bin, /sbin, /lib, /lib64 apenas em workloads locais sem imagem completa
}

// PodmanRootlessBackend implementa ExecutionBackend utilizando `podman` rootless
// exclusivamente via os/exec com argumentos estruturados (zero shell).
type PodmanRootlessBackend struct {
	cfg            PodmanRootlessConfig
	mu             sync.Mutex
	selinuxChecked bool
	selinuxActive  bool
}

func (b *PodmanRootlessBackend) isSELinuxActive() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.selinuxChecked {
		return b.selinuxActive
	}
	_, err := os.Stat("/sys/fs/selinux/enforce")
	return err == nil
}

// NewPodmanRootlessBackend cria o backend mínimo Podman rootless.
func NewPodmanRootlessBackend(cfg PodmanRootlessConfig) *PodmanRootlessBackend {
	if strings.TrimSpace(cfg.BinaryPath) == "" {
		cfg.BinaryPath = DefaultPodmanBinary
	}
	if strings.TrimSpace(cfg.HostHomeDir) == "" {
		cfg.HostHomeDir, _ = os.UserHomeDir()
	}
	if strings.TrimSpace(cfg.InstanceID) == "" {
		buf := make([]byte, 6)
		_, _ = rand.Read(buf)
		cfg.InstanceID = "inst-" + hex.EncodeToString(buf)
	}
	return &PodmanRootlessBackend{cfg: cfg}
}

// InstanceID retorna o identificador desta instância do supervisor para escopo de limpeza.
func (b *PodmanRootlessBackend) InstanceID() string {
	return b.cfg.InstanceID
}

func (b *PodmanRootlessBackend) Kind() BackendKind {
	return BackendPodmanRootless
}

type podmanInfoJSON struct {
	Version struct {
		Version string `json:"Version"`
	} `json:"version"`
	Host struct {
		CgroupVersion  string `json:"cgroupVersion"`
		CgroupManager  string `json:"cgroupManager"`
		NetworkBackend string `json:"networkBackend"`
		OCIRuntime     struct {
			Name string `json:"name"`
		} `json:"ociRuntime"`
		Security struct {
			Rootless           bool   `json:"rootless"`
			SELinuxEnabled     bool   `json:"selinuxEnabled"`
			SeccompProfilePath string `json:"seccompProfilePath"`
		} `json:"security"`
	} `json:"host"`
}

// Capabilities descobre deterministicamente as capacidades do Podman instalado,
// bloqueando fail-closed caso o ambiente esteja configurado como rootful.
func (b *PodmanRootlessBackend) Capabilities(ctx context.Context) (BackendCapabilityReport, error) {
	rep := BackendCapabilityReport{
		Kind:                    BackendPodmanRootless,
		RuntimeVersion:          "unknown",
		Rootless:                CapabilityUnavailable,
		ReadOnlyRootFS:          CapabilityUnknown,
		FilesystemIsolation:     CapabilityUnknown,
		PIDNamespace:            CapabilityUnknown,
		HostLoopbackIsolatedNet: CapabilityUnknown,
		EgressFiltering:         CapabilityUnavailable, // pasta isola loopback, não filtra egress
		CgroupMemoryLimit:       CapabilityUnknown,
		CgroupPIDsLimit:         CapabilityUnknown,
		CgroupCPULimit:          CapabilityUnknown,
		Seccomp:                 CapabilityUnknown,
		NoNewPrivileges:         CapabilityUnknown,
		MACLabeling:             CapabilityUnknown,
		OCIProjectImages:        CapabilityUnknown,
	}

	binPath, err := exec.LookPath(b.cfg.BinaryPath)
	if err != nil {
		rep.Detail = fmt.Sprintf("podman binary %q not found in PATH", b.cfg.BinaryPath)
		return rep, fmt.Errorf("%w: %v", ErrBackendUnavailable, err)
	}

	infoCtx, cancel := context.WithTimeout(ctx, podmanInfoTimeout)
	defer cancel()

	cmd := exec.CommandContext(infoCtx, binPath, "info", "--format", "json")
	out, err := cmd.CombinedOutput()
	if err != nil {
		rep.Detail = fmt.Sprintf("podman info failed: %v", err)
		return rep, fmt.Errorf("%w: podman info failed: %v", ErrBackendUnavailable, err)
	}

	var info podmanInfoJSON
	if err := json.Unmarshal(out, &info); err != nil {
		rep.Detail = fmt.Sprintf("decode podman info: %v", err)
		return rep, fmt.Errorf("%w: invalid podman info json: %v", ErrBackendUnavailable, err)
	}

	if info.Version.Version != "" {
		rep.RuntimeVersion = info.Version.Version
	}

	if !info.Host.Security.Rootless {
		rep.Rootless = CapabilityUnavailable
		rep.Detail = "podman is running in rootful mode; rootless execution is mandatory"
		return rep, fmt.Errorf("%w: rootful podman is forbidden", ErrBackendPolicy)
	}

	rep.Rootless = CapabilityVerified
	rep.ReadOnlyRootFS = CapabilityConfigured
	rep.FilesystemIsolation = CapabilityConfigured
	rep.PIDNamespace = CapabilityConfigured
	rep.NoNewPrivileges = CapabilityConfigured
	rep.OCIProjectImages = CapabilityConfigured

	if info.Host.CgroupVersion == "v2" {
		rep.CgroupMemoryLimit = CapabilityAnnounced
		rep.CgroupPIDsLimit = CapabilityAnnounced
		rep.CgroupCPULimit = CapabilityAnnounced
	} else {
		rep.CgroupMemoryLimit = CapabilityUnavailable
		rep.CgroupPIDsLimit = CapabilityUnavailable
		rep.CgroupCPULimit = CapabilityUnavailable
	}

	if info.Host.Security.SeccompProfilePath != "" {
		rep.Seccomp = CapabilityAnnounced
	}
	b.mu.Lock()
	b.selinuxChecked = true
	b.selinuxActive = info.Host.Security.SELinuxEnabled
	b.mu.Unlock()
	if info.Host.Security.SELinuxEnabled {
		rep.MACLabeling = CapabilityAnnounced
	} else {
		rep.MACLabeling = CapabilityUnknown
	}
	if _, err := exec.LookPath("pasta"); err == nil {
		rep.HostLoopbackIsolatedNet = CapabilityAnnounced
	} else {
		rep.HostLoopbackIsolatedNet = CapabilityUnknown
	}

	rep.Detail = fmt.Sprintf("podman=%s oci=%s cgroup=%s/%s net=%s",
		rep.RuntimeVersion, info.Host.OCIRuntime.Name, info.Host.CgroupVersion, info.Host.CgroupManager, info.Host.NetworkBackend)
	return rep, nil
}

// ValidateSpec aplica todas as regras de segurança fail-closed sobre a especificação de execução.
func (b *PodmanRootlessBackend) ValidateSpec(spec ExecutionSpec) error {
	if strings.TrimSpace(spec.TaskID) == "" {
		return fmt.Errorf("%w: task_id is required for unique container identification", ErrBackendPolicy)
	}
	if strings.TrimSpace(spec.Image) == "" {
		return fmt.Errorf("%w: OCI image is required", ErrBackendPolicy)
	}
	if strings.TrimSpace(spec.WorkDir) == "" {
		return fmt.Errorf("%w: explicit authorized work_dir is required", ErrBackendPolicy)
	}
	if len(spec.Command) == 0 {
		return fmt.Errorf("%w: command cannot be empty", ErrBackendPolicy)
	}
	if spec.Timeout <= 0 {
		return fmt.Errorf("%w: explicit positive timeout is required", ErrBackendPolicy)
	}
	if spec.Limits.MemoryMB <= 0 || spec.Limits.PIDsMax <= 0 || spec.Limits.CPUs <= 0 {
		return fmt.Errorf("%w: mandatory resource limits (memory_mb, pids_max, cpus) must all be > 0", ErrBackendPolicy)
	}

	switch spec.Network {
	case NetworkDisabled, NetworkIsolatedPasta:
		// permitido
	default:
		return fmt.Errorf("%w: forbidden or unsupported network policy %q (host network is prohibited)", ErrBackendPolicy, spec.Network)
	}

	workAbs, err := filepath.Abs(spec.WorkDir)
	if err != nil {
		return fmt.Errorf("%w: resolve work_dir: %v", ErrBackendPolicy, err)
	}
	if err := b.checkForbiddenHostPath(workAbs, false, spec.ForbiddenPaths); err != nil {
		return err
	}

	if strings.TrimSpace(spec.DedicatedHomeDir) != "" {
		homeAbs, err := filepath.Abs(spec.DedicatedHomeDir)
		if err != nil {
			return fmt.Errorf("%w: resolve dedicated_home_dir: %v", ErrBackendPolicy, err)
		}
		if err := b.checkForbiddenHostPath(homeAbs, false, spec.ForbiddenPaths); err != nil {
			return err
		}
		if b.cfg.HostHomeDir != "" {
			realHome, _ := filepath.Abs(b.cfg.HostHomeDir)
			if sameOrParentPath(homeAbs, realHome) {
				return fmt.Errorf("%w: dedicated_home_dir %q cannot be or contain real host HOME", ErrBackendPolicy, homeAbs)
			}
		}
	}

	for _, m := range spec.Mounts {
		if strings.TrimSpace(m.Source) == "" || strings.TrimSpace(m.Target) == "" {
			return fmt.Errorf("%w: mount source and target must be non-empty", ErrBackendPolicy)
		}
		srcAbs, err := filepath.Abs(m.Source)
		if err != nil {
			return fmt.Errorf("%w: resolve mount source %q: %v", ErrBackendPolicy, m.Source, err)
		}
		if err := b.checkForbiddenHostPath(srcAbs, m.ReadOnly, spec.ForbiddenPaths); err != nil {
			return err
		}
	}

	return nil
}

func (b *PodmanRootlessBackend) checkForbiddenHostPath(absPath string, readOnly bool, extraForbidden []string) error {
	clean := filepath.Clean(absPath)
	lower := strings.ToLower(clean)

	// Proíbe qualquer socket Docker/Podman ou caminhos de controle de runtime.
	if strings.HasSuffix(lower, ".sock") ||
		strings.Contains(lower, "docker.sock") ||
		strings.Contains(lower, "podman.sock") ||
		strings.HasPrefix(clean, "/var/run") ||
		strings.HasPrefix(clean, "/run/user") ||
		strings.HasPrefix(clean, "/run/docker") ||
		strings.HasPrefix(clean, "/run/podman") {
		return fmt.Errorf("%w: mounting sensitive runtime/socket path %q is forbidden", ErrBackendPolicy, clean)
	}

	// Proíbe diretórios amplos do host.
	if clean == "/" || clean == "/home" || clean == "/root" || clean == "/proc" || clean == "/sys" || clean == "/dev" {
		return fmt.Errorf("%w: mounting broad host path %q is forbidden", ErrBackendPolicy, clean)
	}

	// Diretórios de sistema (/usr, /etc, /bin, /sbin, /lib, /lib64) só permitidos em RO quando AllowSystemRO=true.
	systemDirs := []string{"/usr", "/etc", "/bin", "/sbin", "/lib", "/lib64"}
	for _, sd := range systemDirs {
		if clean == sd {
			if !readOnly || !b.cfg.AllowSystemRO {
				return fmt.Errorf("%w: mounting host system path %q (ro=%t) is forbidden", ErrBackendPolicy, clean, readOnly)
			}
		}
	}

	// Proíbe montar o $HOME real do usuário.
	if b.cfg.HostHomeDir != "" {
		realHome, _ := filepath.Abs(b.cfg.HostHomeDir)
		if clean == filepath.Clean(realHome) {
			return fmt.Errorf("%w: mounting real host HOME %q is forbidden", ErrBackendPolicy, clean)
		}
		for _, sens := range []string{".ssh", ".aws", ".gnupg", ".kube", ".docker"} {
			sensPath := filepath.Join(realHome, sens)
			if sameOrParentPath(clean, sensPath) || sameOrParentPath(sensPath, clean) {
				return fmt.Errorf("%w: mounting sensitive credential path %q is forbidden", ErrBackendPolicy, clean)
			}
		}
	}

	// Proíbe caminhos explicitamente protegidos (repositório principal, políticas, evidências).
	for _, f := range extraForbidden {
		if strings.TrimSpace(f) == "" {
			continue
		}
		fAbs, err := filepath.Abs(f)
		if err != nil {
			continue
		}
		if clean == filepath.Clean(fAbs) || sameOrParentPath(clean, fAbs) || (!readOnly && sameOrParentPath(fAbs, clean)) {
			return fmt.Errorf("%w: mounting protected path %q overlaps forbidden path %q", ErrBackendPolicy, clean, fAbs)
		}
	}
	return nil
}

func sameOrParentPath(candidateParent, child string) bool {
	p := filepath.Clean(candidateParent)
	c := filepath.Clean(child)
	if p == c {
		return true
	}
	if p == "/" {
		return true
	}
	return strings.HasPrefix(c, p+string(os.PathSeparator))
}

// Prepare valida capacidades rootless, política de segurança, diretórios locais e
// presença local da imagem (proibindo downloads implícitos).
func (b *PodmanRootlessBackend) Prepare(ctx context.Context, spec ExecutionSpec) error {
	if _, err := b.Capabilities(ctx); err != nil {
		return fmt.Errorf("%w: %v", ErrBackendPrepare, err)
	}
	if err := b.ValidateSpec(spec); err != nil {
		return fmt.Errorf("%w: %v", ErrBackendPrepare, err)
	}

	if st, err := os.Stat(spec.WorkDir); err != nil || !st.IsDir() {
		return fmt.Errorf("%w: work_dir %q is not an accessible directory", ErrBackendPrepare, spec.WorkDir)
	}
	if spec.DedicatedHomeDir != "" {
		if st, err := os.Stat(spec.DedicatedHomeDir); err != nil || !st.IsDir() {
			return fmt.Errorf("%w: dedicated_home_dir %q is not an accessible directory", ErrBackendPrepare, spec.DedicatedHomeDir)
		}
	}

	binPath, err := exec.LookPath(b.cfg.BinaryPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBackendUnavailable, err)
	}

	chkCtx, cancel := context.WithTimeout(ctx, podmanInfoTimeout)
	defer cancel()

	// Verifica existência local da imagem sem realizar download implícito.
	imgCmd := exec.CommandContext(chkCtx, binPath, "image", "exists", spec.Image)
	if err := imgCmd.Run(); err != nil {
		return fmt.Errorf("%w: image %q not present locally (implicit pull is disabled)", ErrBackendPrepare, spec.Image)
	}

	// Se um digest explícito foi exigido, valida o digest local da imagem.
	if strings.TrimSpace(spec.ImageDigest) != "" {
		insCmd := exec.CommandContext(chkCtx, binPath, "image", "inspect", "--format", "{{.Digest}} {{.ID}}", spec.Image)
		out, err := insCmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), strings.TrimSpace(spec.ImageDigest)) {
			return fmt.Errorf("%w: local image %q digest mismatch (expected %q)", ErrBackendPrepare, spec.Image, spec.ImageDigest)
		}
	}
	return nil
}

// BuildRunArgs constrói deterministicamente os argumentos estruturados do `podman run`.
// Jamais utiliza shell, jamás passa --privileged, --pid=host, --ipc=host ou --network=host.
func (b *PodmanRootlessBackend) BuildRunArgs(containerName string, spec ExecutionSpec) []string {
	cWorkDir := strings.TrimSpace(spec.ContainerWorkDir)
	if cWorkDir == "" {
		cWorkDir = DefaultContainerWorkDir
	}

	args := []string{
		"run",
		"--name", containerName,
		"--pull=never",
		"--read-only",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--pids-limit=" + strconv.Itoa(spec.Limits.PIDsMax),
		fmt.Sprintf("--memory=%dm", spec.Limits.MemoryMB),
		fmt.Sprintf("--memory-swap=%dm", spec.Limits.MemoryMB),
		fmt.Sprintf("--cpus=%.2f", spec.Limits.CPUs),
		"--network=" + string(spec.Network),
		"--tmpfs", "/tmp:rw,exec,nosuid,nodev",
		"--label", "praxis.managed=true",
		"--label", "praxis.instance=" + sanitizeContainerToken(b.cfg.InstanceID),
		"--label", "praxis.task=" + sanitizeContainerToken(spec.TaskID),
	}

	if spec.DisableSELinux {
		args = append(args, "--security-opt=label=disable")
	}

	for k, v := range spec.Labels {
		args = append(args, "--label", sanitizeContainerToken(k)+"="+sanitizeContainerToken(v))
	}

	// Workspace autorizado em RW (com relabel SELinux privado :Z somente quando SELinux está ativo no host).
	useSELinuxLabels := !spec.DisableSELinux && b.isSELinuxActive()
	workAbs, _ := filepath.Abs(spec.WorkDir)
	rwOpt := ":rw"
	if useSELinuxLabels {
		rwOpt = ":rw,Z"
	}
	args = append(args, "-v", workAbs+":"+cWorkDir+rwOpt, "-w", cWorkDir)

	// HOME dedicado opcional (nunca o $HOME real), com equivalência integral de variáveis XDG.
	if strings.TrimSpace(spec.DedicatedHomeDir) != "" {
		homeAbs, _ := filepath.Abs(spec.DedicatedHomeDir)
		args = append(args, "-v", homeAbs+":"+DefaultContainerHomeDir+rwOpt)
		for _, kv := range DedicatedHomeEnv() {
			args = append(args, "-e", kv)
		}
	}

	// Montagens explícitas validadas (:ro,z para compartilhamento somente leitura quando SELinux ativo).
	for _, m := range spec.Mounts {
		srcAbs, _ := filepath.Abs(m.Source)
		mode := rwOpt
		if m.ReadOnly {
			if useSELinuxLabels {
				mode = ":ro,z"
			} else {
				mode = ":ro"
			}
		}
		args = append(args, "-v", srcAbs+":"+m.Target+mode)
	}

	// Ambiente previamente sanitizado.
	for _, kv := range spec.Env {
		if strings.Contains(kv, "=") {
			args = append(args, "-e", kv)
		}
	}

	args = append(args, spec.Image)
	args = append(args, spec.Command...)
	return args
}

// Run executa a especificação dentro de um container Podman rootless efêmero,
// aplica timeout/cancelamento, coleta métricas do container (incluindo OOMKilled)
// e garante limpeza explícita via `podman rm -f` sem depender apenas de `--rm`.
func (b *PodmanRootlessBackend) Run(ctx context.Context, spec ExecutionSpec) (ExecutionOutcome, error) {
	start := time.Now()
	caps, capErr := b.Capabilities(ctx)
	out := ExecutionOutcome{
		ExitCode:         -1,
		GuaranteesReport: caps,
		ConfigHash:       spec.Fingerprint(b.Kind(), caps.RuntimeVersion),
	}
	if capErr != nil {
		return out, capErr
	}
	if err := b.ValidateSpec(spec); err != nil {
		return out, err
	}

	binPath, err := exec.LookPath(b.cfg.BinaryPath)
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrBackendUnavailable, err)
	}

	containerName := buildUniqueContainerName(spec.TaskID)
	out.ContainerName = containerName
	args := b.BuildRunArgs(containerName, spec)

	runCtx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()

	cmd := exec.Command(binPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdoutBuf := &boundedBuf{limit: maxPodmanStdoutBytes}
	stderrBuf := &boundedBuf{limit: maxPodmanStderrBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		out.Metrics.WallDuration = time.Since(start)
		return out, fmt.Errorf("start podman container: %w", err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var runErr error
	select {
	case runErr = <-waitCh:
	case <-runCtx.Done():
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			out.TimedOut = true
		} else {
			out.Canceled = true
		}
		// Tenta encerrar o container e o grupo de processos.
		killCtx, killCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = exec.CommandContext(killCtx, binPath, "kill", containerName).Run()
		killCancel()

		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-waitCh:
		case <-time.After(podmanKillGracePeriod):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-waitCh
		}
		runErr = runCtx.Err()
	}

	out.Metrics.WallDuration = time.Since(start)
	out.Stdout = stdoutBuf.String()
	out.Stderr = stderrBuf.String()
	out.StdoutTruncated = stdoutBuf.Truncated()
	out.StderrTruncated = stderrBuf.Truncated()

	// Inspeciona o container antes da remoção para coletar OOMKilled e estado real.
	inspCtx, inspCancel := context.WithTimeout(context.Background(), 5*time.Second)
	b.collectContainerInspectMetrics(inspCtx, binPath, containerName, &out.Metrics)
	inspCancel()

	// Limpeza explícita garantida (não depende de --rm).
	cleanCtx, cleanCancel := context.WithTimeout(context.Background(), podmanCleanupTimeout)
	cleanErr := b.Cleanup(cleanCtx, containerName)
	cleanCancel()
	if cleanErr != nil {
		out.CleanedUp = false
		out.CleanupError = cleanErr.Error()
	} else {
		out.CleanedUp = true
	}

	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			out.ExitCode = exitErr.ExitCode()
		} else {
			out.ExitCode = -1
		}
		return out, runErr
	}

	out.ExitCode = 0
	return out, nil
}

// Cleanup força a remoção determinística de um container específico pelo nome.
func (b *PodmanRootlessBackend) Cleanup(ctx context.Context, containerName string) error {
	if strings.TrimSpace(containerName) == "" {
		return nil
	}
	binPath, err := exec.LookPath(b.cfg.BinaryPath)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBackendCleanup, err)
	}
	cmd := exec.CommandContext(ctx, binPath, "rm", "-f", "--ignore", containerName)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: podman rm -f %s: %v (%s)", ErrBackendCleanup, containerName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// CleanupAbandoned remove exclusivamente containers órfãos/encerrados pertencentes
// a ESTA instância do Praxis (`praxis.instance=<InstanceID>`), nunca removendo
// containers de outra instância ativa.
// Ressalva: em uma futura recuperação pós-reinicialização do supervisor (onde um novo
// InstanceID é gerado), será necessária reconciliação explícita contra o estado SQLite
// para remover containers abandonados de instâncias anteriores encerradas.
func (b *PodmanRootlessBackend) CleanupAbandoned(ctx context.Context) ([]string, error) {
	binPath, err := exec.LookPath(b.cfg.BinaryPath)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBackendCleanup, err)
	}
	instLabel := "label=praxis.instance=" + sanitizeContainerToken(b.cfg.InstanceID)
	seen := make(map[string]struct{})
	var candidates []string
	for _, st := range []string{"created", "exited"} {
		lsCmd := exec.CommandContext(ctx, binPath, "ps", "-a",
			"--filter", "label=praxis.managed=true",
			"--filter", instLabel,
			"--filter", "status="+st,
			"--format", "{{.Names}}",
		)
		raw, err := lsCmd.CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("%w: list abandoned containers (%s): %v (%s)", ErrBackendCleanup, st, err, strings.TrimSpace(string(raw)))
		}
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			name := strings.TrimSpace(line)
			if name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			candidates = append(candidates, name)
		}
	}
	var removed []string
	for _, name := range candidates {
		if err := b.Cleanup(ctx, name); err != nil {
			return removed, err
		}
		removed = append(removed, name)
	}
	return removed, nil
}

func (b *PodmanRootlessBackend) collectContainerInspectMetrics(ctx context.Context, binPath, containerName string, m *ResourceMetrics) {
	cmd := exec.CommandContext(ctx, binPath, "inspect", "--format", "{{json .State}}", containerName)
	raw, err := cmd.Output()
	if err != nil {
		m.MetricsNote = "podman inspect unavailable after exit"
		return
	}
	var st struct {
		OOMKilled bool `json:"OOMKilled"`
		ExitCode  int  `json:"ExitCode"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), &st); err == nil {
		m.OOMKilled = st.OOMKilled
		m.MetricsAvailable = true
		m.MetricsNote = "collected wall_duration and container State.OOMKilled via podman inspect; live cgroup peak counters require active-cgroup sampling"
	}
}

func buildUniqueContainerName(taskID string) string {
	buf := make([]byte, 4)
	_, _ = rand.Read(buf)
	return fmt.Sprintf("praxis-%s-%s", sanitizeContainerToken(taskID), hex.EncodeToString(buf))
}

func sanitizeContainerToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		return "task"
	}
	if len(out) > 40 {
		return out[:40]
	}
	return out
}

type boundedBuf struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		if len(p) > 0 {
			b.truncated = true
		}
		return len(p), nil
	}
	if len(p) > rem {
		_, _ = b.buf.Write(p[:rem])
		b.truncated = true
	} else {
		_, _ = b.buf.Write(p)
	}
	return len(p), nil
}

func (b *boundedBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *boundedBuf) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
