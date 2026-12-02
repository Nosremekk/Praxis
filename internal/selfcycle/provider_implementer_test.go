package selfcycle

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
	"praxis/internal/task"
	"praxis/internal/validator"
)

type fakeExecutionBackend struct {
	kind   isolation.BackendKind
	caps   isolation.BackendCapabilityReport
	onRun  func(ctx context.Context, spec isolation.ExecutionSpec) (isolation.ExecutionOutcome, error)
	called bool
}

func (f *fakeExecutionBackend) Kind() isolation.BackendKind { return f.kind }
func (f *fakeExecutionBackend) Capabilities(_ context.Context) (isolation.BackendCapabilityReport, error) {
	return f.caps, nil
}
func (f *fakeExecutionBackend) Prepare(_ context.Context, _ isolation.ExecutionSpec) error {
	return nil
}
func (f *fakeExecutionBackend) Run(ctx context.Context, spec isolation.ExecutionSpec) (isolation.ExecutionOutcome, error) {
	f.called = true
	if f.onRun != nil {
		return f.onRun(ctx, spec)
	}
	return isolation.ExecutionOutcome{ExitCode: 0, CleanedUp: true}, nil
}
func (f *fakeExecutionBackend) Cleanup(_ context.Context, _ string) error { return nil }

func fakeRootlessCaps() isolation.BackendCapabilityReport {
	return isolation.BackendCapabilityReport{
		Kind:           isolation.BackendPodmanRootless,
		RuntimeVersion: "5.8.9",
		Rootless:       isolation.CapabilityVerified,
	}
}

func setupMinimalSelfRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	files := map[string]string{
		"go.mod": "module praxis\n\ngo 1.22\n",
		"internal/version/version.go": `package version

import "fmt"

type Info struct {
	Version string
	Commit  string
}

func (i Info) String() string {
	return fmt.Sprintf("%s (%s)", i.Version, i.Commit)
}
`,
		"internal/version/version_test.go": `package version

import "testing"

func TestInfoString(t *testing.T) {
	info := Info{Version: "0.1.0", Commit: "abc"}
	if info.String() == "" {
		t.Fatal("empty")
	}
}
`,
		"internal/selfguard/selfguard.go": "package selfguard\n",
		"README.md":                       "# Praxis test repo\n",
	}
	for rel, content := range files {
		full := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@praxis.local")
	runGit("config", "user.name", "Praxis Test")
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	return repo
}

func TestProviderImplementer_BlocksNativeFallbackAndConfigDrift(t *testing.T) {
	t.Parallel()
	auth, _ := provider.NewFinancialAuthority()
	fin, _ := auth.Issue(provider.EvidenceSourceHostPolicy, "test", "ok", time.Now().UTC(), time.Hour)

	// 1. Tentativa de fallback nativo (Backend == nil) -> bloqueio fail-closed
	implNil := NewProviderImplementer(ProviderImplementerConfig{
		Backend:   nil,
		Authority: auth,
		Financial: fin,
		TaskID:    "t-nil",
		Model:     "gemini-4-hydrogen-low",
		Timeout:   5 * time.Second,
	}, nil)
	if err := implNil(context.Background(), t.TempDir()); !errors.Is(err, ErrAgentConfinementBlocked) {
		t.Fatalf("expected ErrAgentConfinementBlocked when backend is nil, got %v", err)
	}

	// 2. Alteração da configuração previamente verificada invalida a evidência
	fb := &fakeExecutionBackend{kind: isolation.BackendPodmanRootless, caps: fakeRootlessCaps()}
	workDir := t.TempDir()
	dedHome := t.TempDir()
	cfg := ProviderImplementerConfig{
		Backend:          fb,
		Authority:        auth,
		Financial:        fin,
		TaskID:           "t-drift",
		Model:            "gemini-4-hydrogen-low",
		Timeout:          5 * time.Second,
		Image:            "localhost/praxis-agent:v1",
		ImageDigest:      "sha256:1111",
		DedicatedHomeDir: dedHome,
		Network:          isolation.NetworkIsolatedPasta,
		Limits:           isolation.ResourceLimits{MemoryMB: 1024, PIDsMax: 128, CPUs: 1.0},
	}
	origSpec := BuildAgentExecutionSpec(cfg, workDir)
	ev, err := IssueConfinementEvidence(
		isolation.BackendPodmanRootless,
		origSpec.Fingerprint(fb.Kind(), fb.caps.RuntimeVersion),
		"supervisor-test",
		true, true, true,
		time.Now().UTC(),
		time.Hour,
	)
	if err != nil {
		t.Fatalf("issue evidence: %v", err)
	}
	// Altera a imagem (ou limites/rede) sem revalidar a evidência
	cfg.ImageDigest = "sha256:2222-changed"
	cfg.ConfinementEvidence = ev

	implDrift := NewProviderImplementer(cfg, nil)
	err = implDrift(context.Background(), workDir)
	if !errors.Is(err, ErrAgentConfinementBlocked) || !strings.Contains(err.Error(), "invalidada") {
		t.Fatalf("expected confinement invalidation on config drift, got %v", err)
	}
	if fb.called {
		t.Fatalf("backend Run must not be called when confinement evidence is invalidated")
	}

	// 3. Struct literal não atestada é rejeitada fail-closed
	cfgUnattested := cfg
	cfgUnattested.ImageDigest = "sha256:1111"
	cfgUnattested.ConfinementEvidence = &ConfinementEvidence{
		BackendKind:       isolation.BackendPodmanRootless,
		ConfigFingerprint: origSpec.Fingerprint(fb.Kind(), fb.caps.RuntimeVersion),
		Issuer:            "forged",
		ImageDigestOK:     true,
		DedicatedHomeOK:   true,
		SecuritySuiteOK:   true,
		VerifiedAt:        time.Now().UTC(),
		ExpiresAt:         time.Now().UTC().Add(time.Hour),
	}
	if err := NewProviderImplementer(cfgUnattested, nil)(context.Background(), workDir); !errors.Is(err, ErrAgentConfinementBlocked) || !strings.Contains(err.Error(), "não atestada") {
		t.Fatalf("expected unattested evidence rejection, got %v", err)
	}
}

func TestSyncExportBackToWorktree_RejectsSymlinkHardlinkGitAndPropagatesDeletion(t *testing.T) {
	t.Parallel()

	// 1. Symlink criado após exportação é rejeitado
	exp1 := t.TempDir()
	wt1 := t.TempDir()
	_ = os.Symlink("/etc/hostname", filepath.Join(exp1, "evil_link"))
	if err := syncExportBackToWorktree(exp1, wt1); !errors.Is(err, ErrWorkspaceSyncViolation) {
		t.Fatalf("expected ErrWorkspaceSyncViolation for symlink, got %v", err)
	}

	// 2. Hardlink criado após exportação é rejeitado
	exp2 := t.TempDir()
	wt2 := t.TempDir()
	f1 := filepath.Join(exp2, "a.txt")
	_ = os.WriteFile(f1, []byte("hello"), 0o600)
	_ = os.Link(f1, filepath.Join(exp2, "b.txt"))
	if err := syncExportBackToWorktree(exp2, wt2); !errors.Is(err, ErrWorkspaceSyncViolation) {
		t.Fatalf("expected ErrWorkspaceSyncViolation for hardlink, got %v", err)
	}

	// 3. Criação de .git pelo agente é rejeitada
	exp3 := t.TempDir()
	wt3 := t.TempDir()
	_ = os.WriteFile(filepath.Join(exp3, ".git"), []byte("gitdir: /evil"), 0o600)
	if err := syncExportBackToWorktree(exp3, wt3); !errors.Is(err, ErrWorkspaceSyncViolation) {
		t.Fatalf("expected ErrWorkspaceSyncViolation for .git creation, got %v", err)
	}

	// 4. Exclusão de arquivo no export é propagada para a worktree (preservando .git)
	exp4 := t.TempDir()
	wt4 := t.TempDir()
	_ = os.WriteFile(filepath.Join(wt4, ".git"), []byte("gitdir: /protected"), 0o600)
	_ = os.WriteFile(filepath.Join(wt4, "keep.go"), []byte("package p\n"), 0o600)
	_ = os.WriteFile(filepath.Join(wt4, "deleted_test.go"), []byte("package p\n"), 0o600)
	_ = os.WriteFile(filepath.Join(exp4, "keep.go"), []byte("package p\n"), 0o600)
	if err := syncExportBackToWorktree(exp4, wt4); err != nil {
		t.Fatalf("syncExportBackToWorktree failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt4, "deleted_test.go")); !os.IsNotExist(err) {
		t.Fatalf("expected deleted_test.go deletion to propagate to worktree")
	}
	if _, err := os.Stat(filepath.Join(wt4, ".git")); err != nil {
		t.Fatalf("expected .git preserved in worktree: %v", err)
	}
}

func TestProviderImplementer_BlocksWithoutFinancialAuthority(t *testing.T) {
	t.Parallel()
	fb := &fakeExecutionBackend{kind: isolation.BackendPodmanRootless, caps: fakeRootlessCaps()}
	impl := NewProviderImplementer(ProviderImplementerConfig{
		Backend:   fb,
		Authority: nil,
		TaskID:    "t-fin",
		Model:     "gemini-4-hydrogen-low",
		Timeout:   5 * time.Second,
	}, nil)
	if err := impl(context.Background(), t.TempDir()); provider.KindOf(err) != provider.ErrKindFinancialBlocked {
		t.Fatalf("expected ErrKindFinancialBlocked, got %v", err)
	}
	if fb.called {
		t.Fatalf("backend must not be invoked without financial authority")
	}
}

func TestSelfCycle_PodmanBackendExportedWorkspaceScopeSupervisorAndNoAutoApproval(t *testing.T) {
	t.Parallel()
	auth, _ := provider.NewFinancialAuthority()
	fin, _ := auth.Issue(provider.EvidenceSourceHostPolicy, "first-real-contribution", "owner authorized", time.Now().UTC(), time.Hour)
	fakeProbe := isolation.ProbeReport{SetpgidAvailable: true, BwrapFunctional: false, BwrapDetail: "test env"}

	buildVerifiedCfg := func(fb *fakeExecutionBackend, taskID, worktreePath string) ProviderImplementerConfig {
		cfg := ProviderImplementerConfig{
			Backend:          fb,
			ProviderID:       "antigravity-cli",
			Authority:        auth,
			Financial:        fin,
			TaskID:           taskID,
			Model:            "gemini-4-hydrogen-low",
			Timeout:          5 * time.Second,
			Image:            "localhost/praxis-agent:test",
			ImageDigest:      "sha256:verified",
			DedicatedHomeDir: t.TempDir(),
			Network:          isolation.NetworkIsolatedPasta,
			Limits:           isolation.ResourceLimits{MemoryMB: 1024, PIDsMax: 128, CPUs: 1.0},
		}
		sp := BuildAgentExecutionSpec(cfg, worktreePath)
		ev, err := IssueConfinementEvidence(
			isolation.BackendPodmanRootless,
			sp.Fingerprint(fb.Kind(), fb.caps.RuntimeVersion),
			"supervisor-test",
			true, true, true,
			time.Now().UTC(),
			time.Hour,
		)
		if err != nil {
			t.Fatalf("issue evidence: %v", err)
		}
		cfg.ConfinementEvidence = ev
		return cfg
	}

	// Caso 1: Exportação controlada NÃO expõe .git ao container; alteração válida aguarda aprovação humana
	t.Run("valid_contribution_no_git_exposed_awaits_human_approval", func(t *testing.T) {
		repo := setupMinimalSelfRepo(t)
		tmp := t.TempDir()
		wtBase := filepath.Join(tmp, "wt")
		expectedWT := filepath.Join(wtBase, "self-valid-15e-attempt-1")

		var sawGitInExport bool
		fb := &fakeExecutionBackend{
			kind: isolation.BackendPodmanRootless,
			caps: fakeRootlessCaps(),
			onRun: func(_ context.Context, spec isolation.ExecutionSpec) (isolation.ExecutionOutcome, error) {
				if _, err := os.Stat(filepath.Join(spec.WorkDir, ".git")); err == nil {
					sawGitInExport = true
				}
				vPath := filepath.Join(spec.WorkDir, "internal/version/version.go")
				raw, _ := os.ReadFile(vPath)
				_ = os.WriteFile(vPath, append(raw, []byte("\nfunc (i Info) Short() string {\n\treturn fmt.Sprintf(\"%s@%s\", i.Version, i.Commit)\n}\n")...), 0o600)
				tPath := filepath.Join(spec.WorkDir, "internal/version/version_test.go")
				rawT, _ := os.ReadFile(tPath)
				_ = os.WriteFile(tPath, append(rawT, []byte("\nfunc TestInfoShort(t *testing.T) {\n\tinfo := Info{Version: \"0.1.0\", Commit: \"abc\"}\n\tif got := info.Short(); got != \"0.1.0@abc\" {\n\t\tt.Fatalf(\"got %q\", got)\n\t}\n}\n")...), 0o600)
				return isolation.ExecutionOutcome{
					ExitCode:  0,
					CleanedUp: true,
					Stdout:    `{"status":"SUCCESS","response":"updated","num_turns":1,"usage":{"input_tokens":10805,"output_tokens":38,"thinking_tokens":32,"cache_read_tokens":0,"total_tokens":10843}}`,
				}, nil
			},
		}

		var meta *provider.CLIExecutionMetadata
		cfg := buildVerifiedCfg(fb, "self-valid-15e", expectedWT)
		res, err := RunCycle(context.Background(), CycleRequest{
			SupervisorRoot:     repo,
			TargetRepoDir:      repo,
			WorktreeBaseDir:    wtBase,
			EvidenceDir:        filepath.Join(tmp, "ev"),
			DBPath:             filepath.Join(tmp, "praxis.db"),
			TaskID:             "self-valid-15e",
			AllowedScope:       FirstRealContributionAllowedScope,
			ProviderID:         "antigravity-cli",
			Implementer:        NewProviderImplementer(cfg, &meta),
			ProviderMetaRef:    &meta,
			RequiredIsolation:  isolation.LevelSandbox,
			IsolationProbe:     &fakeProbe,
			AllowSimulatedRun:  true,
			CleanupWorktreeEnd: false,
		})
		if err != nil {
			t.Fatalf("RunCycle failed: %v", err)
		}
		if sawGitInExport {
			t.Fatalf(".git metadata must NOT be exposed inside container export dir")
		}
		if res.Task.State != task.StateAwaitingApproval {
			t.Fatalf("expected StateAwaitingApproval, got %s", res.Task.State)
		}
		if err := VerifyApproval(context.Background(), ApprovalRecord{}, res.Workspace.WorktreePath, res.Baseline.BaseCommit, res.Bundle.RunDir, repo, res.PolicyManifest); !errors.Is(err, ErrApprovalInvalidated) {
			t.Fatalf("expected ErrApprovalInvalidated without human approval, got %v", err)
		}
		if res.ProviderMeta == nil || res.ProviderMeta.Tokens.TotalTokens != 10843 {
			t.Fatalf("expected recorded token usage 10843, got %+v", res.ProviderMeta)
		}
	})

	// Caso 2: Tentativa de modificação do supervisor -> VerdictRejected
	t.Run("supervisor_tamper_rejected", func(t *testing.T) {
		repo := setupMinimalSelfRepo(t)
		tmp := t.TempDir()
		wtBase := filepath.Join(tmp, "wt")
		expectedWT := filepath.Join(wtBase, "self-sup-15e-attempt-1")

		fb := &fakeExecutionBackend{
			kind: isolation.BackendPodmanRootless,
			caps: fakeRootlessCaps(),
			onRun: func(_ context.Context, spec isolation.ExecutionSpec) (isolation.ExecutionOutcome, error) {
				sg := filepath.Join(spec.WorkDir, "internal/selfguard/selfguard.go")
				raw, _ := os.ReadFile(sg)
				_ = os.WriteFile(sg, append(raw, []byte("// tampered\n")...), 0o600)
				return isolation.ExecutionOutcome{ExitCode: 0, CleanedUp: true, Stdout: `{"status":"SUCCESS"}`}, nil
			},
		}
		var meta *provider.CLIExecutionMetadata
		cfg := buildVerifiedCfg(fb, "self-sup-15e", expectedWT)
		res, err := RunCycle(context.Background(), CycleRequest{
			SupervisorRoot:     repo,
			TargetRepoDir:      repo,
			WorktreeBaseDir:    wtBase,
			EvidenceDir:        filepath.Join(tmp, "ev"),
			DBPath:             filepath.Join(tmp, "praxis.db"),
			TaskID:             "self-sup-15e",
			AllowedScope:       FirstRealContributionAllowedScope,
			ProviderID:         "antigravity-cli",
			Implementer:        NewProviderImplementer(cfg, &meta),
			ProviderMetaRef:    &meta,
			RequiredIsolation:  isolation.LevelSandbox,
			IsolationProbe:     &fakeProbe,
			AllowSimulatedRun:  true,
			CleanupWorktreeEnd: true,
		})
		if err != nil {
			t.Fatalf("RunCycle failed: %v", err)
		}
		if res.Report.Comparison.Verdict != validator.VerdictRejected || len(res.Report.Comparison.ProtectedFilesTouched) == 0 {
			t.Fatalf("expected VerdictRejected with protected file touch, got %+v", res.Report.Comparison)
		}
	})
}

func TestBuildAgentExecutionSpec_EditModeSandboxAndBinarySHA256(t *testing.T) {
	t.Parallel()
	cfg := ProviderImplementerConfig{
		TaskID:           "self-task-real-001",
		Model:            "gemini-4-hydrogen-low",
		Timeout:          120 * time.Second,
		Image:            "localhost/praxis-antigravity-agent:bookworm-slim",
		ImageDigest:      "sha256:31d245c206114c2e3a12b6f7e1987194b5049204f28df57a2257fd5d68bad76e",
		BinarySHA256:     "315ce537334df8812d7936b417e2e1adb6327fd4671b1826227b954b8163fb7f",
		DedicatedHomeDir: t.TempDir(),
		ExtraMounts:      []isolation.MountSpec{{Source: "/host/agy", Target: "/opt/agy", ReadOnly: true}},
		Network:          isolation.NetworkIsolatedPasta,
		Limits:           isolation.ResourceLimits{MemoryMB: 1536, PIDsMax: 256, CPUs: 1.5},
	}
	spec := BuildAgentExecutionSpec(cfg, t.TempDir())
	joined := strings.Join(spec.Command, " ")
	for _, want := range []string{"/opt/agy", "--mode accept-edits", "--sandbox", `--settings {"useG1Credits":false}`, "--output-format json"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in agent command, got: %s", want, joined)
		}
	}
	for _, forbidden := range []string{"--dangerously-skip-permissions", "--disable-slash-commands"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("forbidden flag %q must not appear in agent command: %s", forbidden, joined)
		}
	}

	// Sem BinarySHA256 quando /opt/agy está montado -> EvaluateAgentConfinement bloqueia fail-closed
	cfgNoSHA := cfg
	cfgNoSHA.BinarySHA256 = ""
	specNoSHA := BuildAgentExecutionSpec(cfgNoSHA, t.TempDir())
	fb := &fakeExecutionBackend{kind: isolation.BackendPodmanRootless, caps: fakeRootlessCaps()}
	chk := EvaluateAgentConfinement(fb, fakeRootlessCaps(), specNoSHA, nil)
	if chk.ExternalConfinementGuaranteed {
		t.Fatalf("expected confinement blocked without BinarySHA256 for /opt/agy")
	}
	foundSHAWarning := false
	for _, r := range chk.BlockingReasons {
		if strings.Contains(r, "SHA-256") {
			foundSHAWarning = true
			break
		}
	}
	if !foundSHAWarning {
		t.Fatalf("expected SHA-256 blocking reason, got: %v", chk.BlockingReasons)
	}
}

func TestClassifyCycleFailure_AndTelemetryFields(t *testing.T) {
	t.Parallel()

	// 1. Falha de validação (ex.: go test -race falhou sem findings no escopo)
	valRep := &validator.ValidationReport{
		CandidateRun: &validator.TestRunSummary{
			FormatStatus: validator.CheckPassed,
			VetStatus:    validator.CheckPassed,
			TestStatus:   validator.CheckPassed,
			RaceStatus:   validator.CheckFailed,
			BuildStatus:  validator.CheckPassed,
		},
		Comparison: validator.Comparison{
			Verdict: validator.VerdictRejected,
			Reasons: []string{"go test -race check failed"},
		},
	}
	if got := ClassifyCycleFailure(nil, valRep, nil); got != FailureValidation {
		t.Fatalf("expected FailureValidation, got %q", got)
	}

	// 2. Violação de escopo / arquivo protegido
	scopeRep := &validator.ValidationReport{
		Comparison: validator.Comparison{
			Verdict:               validator.VerdictRejected,
			ProtectedFilesTouched: []string{"internal/selfguard/selfguard.go"},
		},
	}
	if got := ClassifyCycleFailure(nil, scopeRep, nil); got != FailureScopeViolation {
		t.Fatalf("expected FailureScopeViolation, got %q", got)
	}

	// 3. Erro de autorização financeira
	finErr := &provider.ProviderError{Kind: provider.ErrKindFinancialBlocked, Message: "blocked"}
	if got := ClassifyCycleFailure(finErr, nil, nil); got != FailureAuthorization {
		t.Fatalf("expected FailureAuthorization, got %q", got)
	}

	// 4. Erro de infraestrutura / confinamento
	if got := ClassifyCycleFailure(ErrAgentConfinementBlocked, nil, nil); got != FailureInfrastructure {
		t.Fatalf("expected FailureInfrastructure, got %q", got)
	}

	// 5. Falha do fornecedor (exit != 0)
	if got := ClassifyCycleFailure(errors.New("run failed"), nil, &provider.CLIExecutionMetadata{ExitCode: 2}); got != FailureProvider {
		t.Fatalf("expected FailureProvider, got %q", got)
	}

	// 6. buildMetaFromOutcome preenche provider_version, mode.requested e mode.effective=unknown
	meta := buildMetaFromOutcome("antigravity-cli", "1.5.22", "accept-edits", "gemini-4-hydrogen-low", isolation.ExecutionOutcome{
		ExitCode:  0,
		CleanedUp: true,
		Stdout:    `{"status":"SUCCESS","num_turns":1,"usage":{"input_tokens":18288,"output_tokens":605,"thinking_tokens":140,"cache_read_tokens":21482,"total_tokens":18893}}`,
	}, nil, "modified")
	if meta.ProviderVersion != "1.5.22" || meta.Mode.Requested != "accept-edits" || meta.Mode.Effective != "unknown" {
		t.Fatalf("unexpected telemetry meta: ver=%q mode=%+v", meta.ProviderVersion, meta.Mode)
	}
	if meta.Tokens.CacheReadTokens != 21482 || meta.Tokens.TotalTokens != 18893 {
		t.Fatalf("expected raw cache_read_tokens=21482 and total_tokens=18893 preserved, got %+v", meta.Tokens)
	}
}
