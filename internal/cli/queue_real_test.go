package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/config"
	"praxis/internal/isolation"
	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/scheduler"
	"praxis/internal/selector"
	"praxis/internal/selfcycle"
	"praxis/internal/storage"
	"praxis/internal/task"
	"praxis/internal/tools"
	"praxis/internal/validator"
)

type fakeRealQueueBackend struct {
	failProbe      bool
	failRun        bool
	probeCount     int
	inferenceCount int
	capturedPrompt string
	writeDocPath   string
	agyVersion     string
}

func (f *fakeRealQueueBackend) Kind() isolation.BackendKind { return isolation.BackendPodmanRootless }
func (f *fakeRealQueueBackend) Prepare(_ context.Context, _ isolation.ExecutionSpec) error {
	return nil
}
func (f *fakeRealQueueBackend) Cleanup(_ context.Context, _ string) error { return nil }
func (f *fakeRealQueueBackend) Capabilities(_ context.Context) (isolation.BackendCapabilityReport, error) {
	return isolation.BackendCapabilityReport{
		Kind:                    isolation.BackendPodmanRootless,
		RuntimeVersion:          "5.8.9-sim",
		Rootless:                isolation.CapabilityVerified,
		ReadOnlyRootFS:          isolation.CapabilityVerified,
		FilesystemIsolation:     isolation.CapabilityVerified,
		PIDNamespace:            isolation.CapabilityVerified,
		HostLoopbackIsolatedNet: isolation.CapabilityVerified,
		CgroupMemoryLimit:       isolation.CapabilityVerified,
		CgroupPIDsLimit:         isolation.CapabilityVerified,
		CgroupCPULimit:          isolation.CapabilityVerified,
		Seccomp:                 isolation.CapabilityVerified,
		NoNewPrivileges:         isolation.CapabilityVerified,
	}, nil
}
func (f *fakeRealQueueBackend) Run(_ context.Context, spec isolation.ExecutionSpec) (isolation.ExecutionOutcome, error) {
	// Diferencia probe offline (/opt/agy --version com NetworkDisabled) da execução de inferência (--print=...).
	isProbe := spec.Network == isolation.NetworkDisabled && len(spec.Command) == 2 && spec.Command[1] == "--version"
	if isProbe {
		f.probeCount++
		if f.failProbe {
			return isolation.ExecutionOutcome{ExitCode: 1, Stderr: "probe failed", CleanedUp: true}, os.ErrPermission
		}
		ver := f.agyVersion
		if ver == "" {
			ver = "1.5.23"
		}
		return isolation.ExecutionOutcome{ExitCode: 0, Stdout: ver + "\n", CleanedUp: true}, nil
	}

	f.inferenceCount++
	for _, arg := range spec.Command {
		if strings.HasPrefix(arg, "--print=") {
			f.capturedPrompt = strings.TrimPrefix(arg, "--print=")
		}
	}
	if f.failRun {
		return isolation.ExecutionOutcome{ExitCode: 1, Stderr: "simulated backend crash", CleanedUp: true}, os.ErrDeadlineExceeded
	}
	if f.writeDocPath != "" && spec.WorkDir != "" {
		dst := filepath.Join(spec.WorkDir, filepath.FromSlash(f.writeDocPath))
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		_ = os.WriteFile(dst, []byte("# Exp Architecture\n\n## Visão Geral\nDocumentação validada.\n"), 0o644)
	}
	stdout := `{"status":"SUCCESS","response":"ok","duration_seconds":1.2,"num_turns":1,"model":"gemini-4-carbon-high","usage":{"input_tokens":100,"output_tokens":50,"thinking_tokens":10,"cache_read_tokens":0,"total_tokens":150}}`
	return isolation.ExecutionOutcome{
		ExitCode:  0,
		Stdout:    stdout,
		CleanedUp: true,
		Metrics:   isolation.ResourceMetrics{WallDuration: 20 * time.Millisecond},
	}, nil
}

func TestPhase251_DedicatedProfileValidation(t *testing.T) {
	repo := t.TempDir()
	sup := t.TempDir()
	validDir := t.TempDir()

	if _, err := ValidateDedicatedProfileDir("", repo, sup); err == nil {
		t.Fatalf("expected error for empty dedicated home")
	}
	if _, err := ValidateDedicatedProfileDir(filepath.Join(validDir, "missing"), repo, sup); err == nil {
		t.Fatalf("expected error for missing dedicated home")
	}
	if hostHome, err := os.UserHomeDir(); err == nil && hostHome != "" {
		if _, err := ValidateDedicatedProfileDir(hostHome, repo, sup); err == nil {
			t.Fatalf("expected rejection of host HOME directory")
		}
	}
	if _, err := ValidateDedicatedProfileDir(repo, repo, sup); err == nil {
		t.Fatalf("expected rejection of profile overlapping repo")
	}
	sym := filepath.Join(t.TempDir(), "sym-prof")
	_ = os.Symlink(validDir, sym)
	if _, err := ValidateDedicatedProfileDir(sym, repo, sup); err == nil {
		t.Fatalf("expected rejection of symlink profile dir")
	}
	if got, err := ValidateDedicatedProfileDir(validDir, repo, sup); err != nil || got == "" {
		t.Fatalf("expected valid dedicated dir, got %q err=%v", got, err)
	}
}

func TestPhase2511_ProductionConfinementIssuanceWithoutOverride(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	supRoot, _ := filepath.Abs(filepath.Join("..", ".."))
	repo := initCLITestRepo(t, map[string][]byte{
		"go.mod":               []byte("module example.com/qreal\n\ngo 1.24\n"),
		"docs/architecture.md": []byte("# Initial\nPlaceholder.\n"),
	})
	dedHome := filepath.Join(base, "dedicated-profile")
	_ = os.MkdirAll(dedHome, 0o700)

	fakeBin := filepath.Join(base, "fake-agy")
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\necho 1.5.23\n"), 0o755)

	appPaths := config.AppPaths{
		DataDir:      filepath.Join(base, "data"),
		StateDir:     filepath.Join(base, "state"),
		WorktreesDir: filepath.Join(base, "data", "worktrees"),
		EvidenceDir:  filepath.Join(base, "data", "evidence"),
		ReportsDir:   filepath.Join(base, "data", "reports"),
		ProfilesDir:  filepath.Join(base, "data", "profiles"),
		DBPath:       filepath.Join(base, "data", "praxis.db"),
	}
	_ = appPaths.EnsureDirs()

	store, err := storage.Open(ctx, appPaths.DBPath, storage.Options{InstanceID: "test-2511"})
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer store.Close()

	now := time.Now().UTC()
	proj := project.Project{
		ID: "p-real", Name: "Real Queue Test", RootPath: repo, TargetBranch: "main", Active: true,
		MaxAuthLevel: task.AuthLevelDevLocal, ValidationProfile: "documentation",
		AllowedScopes: []string{"docs/architecture.md"}, AllowedTools: []string{"git.repo.inventory"},
		DefaultProvider: "antigravity-cli", DefaultModel: "gemini-4-carbon-high",
		PromotionPolicy: "human_approval_required", DefaultTimeout: 60 * time.Second, GitRepo: true,
	}
	_ = store.CreateProject(ctx, proj)

	mSnap := provider.ParseAntigravityModelsDiscovery("antigravity-cli", "1.5.23", "gemini-4-carbon-high  Gemini 4 Carbon (High)\n", now)
	_, _ = store.ApplyModelDiscoverySnapshot(ctx, mSnap)
	qSnap := provider.ParseAntigravityUsageJSON("antigravity-cli", "1.5.23",
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Carbon","buckets":[{"id":"g-w","window":"weekly","remaining_fraction":0.30,"reset_time":"2026-12-08T11:18:41Z"}]}]}}}`,
		now, 15*time.Minute)
	_ = store.SaveQuotaSnapshot(ctx, qSnap)
	_ = store.SaveScheduleConfig(ctx, scheduler.ScheduleConfig{
		Timezone: "America/Sao_Paulo", WindowStart: "00:00", WindowEnd: "23:59",
		MinimumQuotaRemainingPercent: 10, MaxAICalls: 3, Concurrency: 1,
		Profile: selector.ProfileOvernight, PromotionPolicy: scheduler.PromotionHumanApprovalRequired,
	})

	grant := scheduler.OperationalGrant{
		ID: "g-real-1", ProjectID: proj.ID, AuthorizedBy: "vini", MaxAuthLevel: task.AuthLevelDevLocal,
		AllowedScopes: []string{"docs/architecture.md"}, AuthorizedProviders: []string{"antigravity-cli"},
		AuthorizedModels: []string{"gemini-4-carbon-high"}, SelectionPolicy: selector.ProfileOvernight,
		AllowedTaskKinds: []task.Kind{task.KindAgent}, ExpiresAt: now.Add(time.Hour),
		MaxRealAICalls: 3, MaxTasks: 3, MaxDuration: time.Hour, MaxContextBytes: 128 * 1024,
		FinancialMode: provider.FinancialModeSubscription, PaidFallbackAllowed: false,
		ContractualCompatibilityOK: true, PromotionPolicy: scheduler.PromotionHumanApprovalRequired, CreatedAt: now,
	}
	grant.GrantHash = scheduler.ComputeGrantHash(grant)
	_ = store.SaveGrant(ctx, grant)

	claimed := task.Task{
		ID: "t-real-1", ProjectID: proj.ID, Title: "Update doc", Objective: "Document repo",
		Kind: task.KindAgent, Priority: task.PriorityHigh, AuthLevel: task.AuthLevelDevLocal,
		Scope: []string{"docs/architecture.md"}, ValidationProfile: "documentation",
		RequestedModel: "gemini-4-carbon-high", State: task.StateReady, MaxAttempts: 1, Timeout: 60 * time.Second,
		AgentRequest: &provider.ExecutionRequest{TaskID: "t-real-1", Prompt: "[TRUSTED] Document docs/architecture.md", Model: "gemini-4-carbon-high", Timeout: 60 * time.Second},
	}
	_ = store.Create(ctx, claimed)

	ctxBundle, _ := tools.BuildContext(ctx, tools.ContextRequest{
		ProjectID: proj.ID, RepoDir: repo, Objective: claimed.Objective, AllowedScope: claimed.Scope, ValidationProfile: "documentation",
	})

	// 1. Dry-run comum (VerifyConfinement=false): NÃO executa probe, reporta not_verified_in_dry_run, ZERO inferências
	fb := &fakeRealQueueBackend{writeDocPath: "docs/architecture.md", agyVersion: "1.5.23"}
	dryOpts := QueueRealExecOptions{
		GrantID:               grant.ID,
		ExecutionMode:         "supervised",
		DedicatedHomeDir:      dedHome,
		DryRun:                true,
		VerifyConfinement:     false,
		Now:                   now,
		BackendOverride:       fb,
		BinaryPathOverride:    fakeBin,
		BinaryVersionOverride: "1.5.23",
	}
	preDry, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", dryOpts)
	if fb.probeCount != 0 || fb.inferenceCount != 0 || preDry.ConfinementEvidenceState != "not_verified_in_dry_run" {
		t.Fatalf("dry-run without -verify-confinement must not run probes: probes=%d inf=%d state=%s", fb.probeCount, fb.inferenceCount, preDry.ConfinementEvidenceState)
	}

	// 2. Dry-run com -verify-confinement (SEM ConfinementEvidenceOverride!): executa 1 probe offline, ZERO inferência, ZERO reserva!
	dryVerifyOpts := dryOpts
	dryVerifyOpts.VerifyConfinement = true
	preVer, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", dryVerifyOpts)
	if fb.probeCount != 1 || fb.inferenceCount != 0 || preVer.ConfinementEvidenceState != "valid" || !preVer.ConfinementVerifiedThisRun {
		t.Fatalf("dry-run -verify-confinement expected valid evidence with 1 probe and 0 inferences: probes=%d inf=%d state=%s",
			fb.probeCount, fb.inferenceCount, preVer.ConfinementEvidenceState)
	}
	if resList, _ := store.ListReservations(ctx, ""); len(resList) != 0 {
		t.Fatalf("dry-run must never create budget reservations, got %d", len(resList))
	}

	// 3. Falha na verificação de confinamento em executeRealQueueAgentTask: bloqueia ANTES de reservar orçamento e ANTES de inferir!
	fbFailProbe := &fakeRealQueueBackend{failProbe: true, agyVersion: "1.5.23"}
	execOpts := QueueRealExecOptions{
		GrantID:                grant.ID,
		ExecutionMode:          "supervised",
		DedicatedHomeDir:       dedHome,
		AuthorizeRealInference: true,
		ConfirmNoPaidFallback:  true,
		AuthorizeFingerprint:   preDry.ExecutionFingerprint,
		AcceptRisksCSV:         strings.Join(ContributionRiskCodes, ","),
		Now:                    now,
		BackendOverride:        fbFailProbe,
		BinaryPathOverride:     fakeBin,
		BinaryVersionOverride:  "1.5.23",
	}
	var item QueueExecutionItem
	finish := func(st task.State, outcome, verdict, reason string, _ *task.Result) QueueExecutionItem {
		item.FinalState = st
		item.OperationalOutcome = outcome
		item.TechnicalVerdict = verdict
		item.Reason = reason
		return item
	}
	resProbeFail := executeRealQueueAgentTask(ctx, store, appPaths, supRoot, proj, &claimed, &item, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", execOpts, finish)
	if resProbeFail.FinalState != task.StateFailed || fbFailProbe.probeCount != 1 || fbFailProbe.inferenceCount != 0 {
		t.Fatalf("failed confinement probe must block before inference: res=%+v probes=%d inf=%d", resProbeFail, fbFailProbe.probeCount, fbFailProbe.inferenceCount)
	}
	if resList, _ := store.ListReservations(ctx, ""); len(resList) != 0 {
		t.Fatalf("failed confinement probe must NOT reserve budget prematurely! got %+v", resList)
	}

	// 4. Caminho de produção COMPLETO SEM ConfinementEvidenceOverride -> emite evidência automaticamente, reserva orçamento, executa e valida!
	fbProd := &fakeRealQueueBackend{writeDocPath: "docs/architecture.md", agyVersion: "1.5.23"}
	execOpts.BackendOverride = fbProd
	item = QueueExecutionItem{TaskID: claimed.ID, ProjectID: proj.ID, Kind: claimed.Kind}
	resProd := executeRealQueueAgentTask(ctx, store, appPaths, supRoot, proj, &claimed, &item, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", execOpts, finish)
	if resProd.FinalState != task.StateAwaitingApproval || resProd.TechnicalVerdict != "approved_technical" || fbProd.probeCount != 1 || fbProd.inferenceCount != 1 {
		t.Fatalf("production path without override failed: res=%+v probes=%d inf=%d", resProd, fbProd.probeCount, fbProd.inferenceCount)
	}
	if fbProd.capturedPrompt != "[TRUSTED] Document docs/architecture.md" {
		t.Fatalf("expected exact authorized prompt, got %q", fbProd.capturedPrompt)
	}

	// 5. Mudança de imagem OCI invalida fingerprint -> bloqueado ANTES de probe ou reserva!
	fbImg := &fakeRealQueueBackend{agyVersion: "1.5.23"}
	imgOpts := execOpts
	imgOpts.BackendOverride = fbImg
	imgOpts.Image = "localhost/other-image:latest"
	resImg := executeRealQueueAgentTask(ctx, store, appPaths, supRoot, proj, &claimed, &item, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", imgOpts, finish)
	if resImg.FinalState != task.StateAwaitingApproval || fbImg.probeCount != 0 || fbImg.inferenceCount != 0 {
		t.Fatalf("image change must fail fingerprint before probe/inference: res=%+v probes=%d inf=%d", resImg, fbImg.probeCount, fbImg.inferenceCount)
	}

	// 6. Rotação de binário -> bloqueado ANTES de probe ou reserva!
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\necho 1.5.24\n"), 0o755)
	fbRot := &fakeRealQueueBackend{agyVersion: "1.5.24"}
	rotOpts := execOpts
	rotOpts.BackendOverride = fbRot
	rotOpts.BinaryVersionOverride = "1.5.24"
	preRot, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", rotOpts)
	if !strings.Contains(strings.Join(preRot.BlockingReasons, ";"), "provider_binary_changed") || fbRot.probeCount != 0 {
		t.Fatalf("expected provider_binary_changed without running probe, got %+v", preRot.BlockingReasons)
	}

	// 7. Classificação de estados de evidência: expired e incompatible
	expiredEv, _ := selfcycle.IssueConfinementEvidence(isolation.BackendPodmanRootless, "fp-x", "test", true, true, true, now.Add(-2*time.Hour), time.Hour)
	if st := classifyConfinementEvidenceState(expiredEv, selfcycle.AgentConfinementCheck{}, false, now); st != "expired" {
		t.Fatalf("expected expired state, got %q", st)
	}
	validEv, _ := selfcycle.IssueConfinementEvidence(isolation.BackendPodmanRootless, "fp-wrong", "test", true, true, true, now, time.Hour)
	if st := classifyConfinementEvidenceState(validEv, selfcycle.AgentConfinementCheck{EvidenceMatched: false}, false, now); st != "incompatible" {
		t.Fatalf("expected incompatible state, got %q", st)
	}
}

func TestPhase2511_CLIHelpFixes(t *testing.T) {
	var out, errBuf bytes.Buffer
	// 1. praxis grant create -help retorna ExitOK sem exigir -project/-authorized-by
	code := Run([]string{"grant", "create", "-help"}, &out, &errBuf, os.Getenv)
	if code != ExitOK || !strings.Contains(out.String(), "-max-ai-calls") {
		t.Fatalf("grant create -help failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"grant", "create", "--help"}, &out, &errBuf, os.Getenv)
	if code != ExitOK || !strings.Contains(out.String(), "-contractual-confirmed") {
		t.Fatalf("grant create --help failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}

	// 2. praxis help lista os comandos atuais implementados e documenta confinement-test (-json)
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"help"}, &out, &errBuf, os.Getenv)
	if code != ExitOK {
		t.Fatalf("help failed: code=%d", code)
	}
	for _, cmd := range []string{"queue", "tool", "provider", "model", "quota", "plan", "grant", "schedule", "report", "confinement-test"} {
		if !strings.Contains(out.String(), cmd) {
			t.Fatalf("general help missing command %q", cmd)
		}
	}
}
