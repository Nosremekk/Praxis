package cli

import (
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
	failRun        bool
	capturedPrompt string
	writeDocPath   string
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

func TestPhase251_RealQueuePathGuardsAndSimulatedBackendExecution(t *testing.T) {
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

	store, err := storage.Open(ctx, appPaths.DBPath, storage.Options{InstanceID: "test-251"})
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer store.Close()

	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	proj := project.Project{
		ID: "p-real", Name: "Real Queue Test", RootPath: repo, TargetBranch: "main", Active: true,
		MaxAuthLevel: task.AuthLevelDevLocal, ValidationProfile: "documentation",
		AllowedScopes: []string{"docs/architecture.md"}, AllowedTools: []string{"git.repo.inventory"},
		DefaultProvider: "antigravity-cli", DefaultModel: "gemini-4-carbon-high",
		PromotionPolicy: "human_approval_required", DefaultTimeout: 60 * time.Second, GitRepo: true,
	}
	_ = store.CreateProject(ctx, proj)

	// Popula catálogo + cota válida (30% > 10%)
	mSnap := provider.ParseAntigravityModelsDiscovery("antigravity-cli", "1.5.23", "gemini-4-carbon-high  Gemini 4 Carbon (High)\n", now)
	_, _ = store.ApplyModelDiscoverySnapshot(ctx, mSnap)
	qSnap := provider.ParseAntigravityUsageJSON("antigravity-cli", "1.5.23",
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Carbon","buckets":[{"id":"g-w","window":"weekly","remaining_fraction":0.30,"reset_time":"2026-12-08T11:18:41Z"}]}]}}}`,
		now, 15*time.Minute)
	_ = store.SaveQuotaSnapshot(ctx, qSnap)
	_ = store.SaveScheduleConfig(ctx, scheduler.ScheduleConfig{
		Timezone: "America/Sao_Paulo", WindowStart: "00:00", WindowEnd: "23:59",
		MinimumQuotaRemainingPercent: 10, MaxAICalls: 2, Concurrency: 1,
		Profile: selector.ProfileOvernight, PromotionPolicy: scheduler.PromotionHumanApprovalRequired,
	})

	// Concessão válida
	grant := scheduler.OperationalGrant{
		ID: "g-real-1", ProjectID: proj.ID, AuthorizedBy: "vini", MaxAuthLevel: task.AuthLevelDevLocal,
		AllowedScopes: []string{"docs/architecture.md"}, AuthorizedProviders: []string{"antigravity-cli"},
		AuthorizedModels: []string{"gemini-4-carbon-high"}, SelectionPolicy: selector.ProfileOvernight,
		AllowedTaskKinds: []task.Kind{task.KindAgent}, ExpiresAt: now.Add(time.Hour),
		MaxRealAICalls: 2, MaxTasks: 2, MaxDuration: time.Hour, MaxContextBytes: 128 * 1024,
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

	fakeBackend := &fakeRealQueueBackend{writeDocPath: "docs/architecture.md"}
	baseOpts := QueueRealExecOptions{
		GrantID:                grant.ID,
		ExecutionMode:          "supervised",
		DedicatedHomeDir:       dedHome,
		AuthorizeRealInference: true,
		ConfirmNoPaidFallback:  true,
		AcceptRisksCSV:         strings.Join(ContributionRiskCodes, ","),
		Now:                    now,
		BackendOverride:        fakeBackend,
		BinaryPathOverride:     fakeBin,
		BinaryVersionOverride:  "1.5.23",
	}

	// 1. Preflight inicial sem fingerprint -> bloqueado por fingerprint mismatch, mas retorna o fingerprint exato
	pre1, implCfg, _, caps, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", baseOpts)
	if pre1.ReadyForExecution || pre1.ExecutionFingerprint == "" {
		t.Fatalf("expected fingerprint mismatch block before authorization, got %+v", pre1)
	}
	if pre1.Backend != isolation.BackendPodmanRootless {
		t.Fatalf("expected PodmanRootless backend, got %s", pre1.Backend)
	}

	// Emite ConfinementEvidence válida vinculada ao spec para exercitar o caminho real completo com backend simulado
	spec := selfcycle.BuildAgentExecutionSpec(implCfg, "<disposable-exported-workspace-without-.git>")
	evVal, evErr := selfcycle.IssueConfinementEvidence(
		isolation.BackendPodmanRootless,
		spec.Fingerprint(isolation.BackendPodmanRootless, caps.RuntimeVersion),
		"test-supervisor",
		true, true, true,
		now, time.Hour,
	)
	if evErr != nil {
		t.Fatalf("IssueConfinementEvidence: %v", evErr)
	}
	baseOpts.ConfinementEvidenceOverride = evVal
	baseOpts.AuthorizeFingerprint = pre1.ExecutionFingerprint

	// 2. Execução completa pelo caminho real integrado (com backend simulado) -> awaiting_approval + reserva confirmed_consumed + prompt entregue!
	item := QueueExecutionItem{TaskID: claimed.ID, ProjectID: proj.ID, Kind: claimed.Kind}
	finish := func(st task.State, outcome, verdict, reason string, res *task.Result) QueueExecutionItem {
		item.FinalState = st
		item.OperationalOutcome = outcome
		item.TechnicalVerdict = verdict
		item.Reason = reason
		return item
	}
	resItem := executeRealQueueAgentTask(ctx, store, appPaths, supRoot, proj, &claimed, &item, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", baseOpts, finish)
	if resItem.FinalState != task.StateAwaitingApproval || resItem.TechnicalVerdict != "approved_technical" || !resItem.ContextDelivered {
		t.Fatalf("expected approved_technical awaiting_approval with delivered context, got %+v", resItem)
	}
	if fakeBackend.capturedPrompt != "[TRUSTED] Document docs/architecture.md" {
		t.Fatalf("expected exact authorized prompt delivered to backend, got %q", fakeBackend.capturedPrompt)
	}
	reservations, _ := store.ListReservations(ctx, "")
	if len(reservations) != 1 || reservations[0].State != scheduler.ReservationConfirmedConsumed {
		t.Fatalf("expected 1 confirmed_consumed reservation, got %+v", reservations)
	}

	// 3. Rotação do binário do provedor (SHA-256 alterado) -> bloqueado fail-closed!
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\necho 1.5.24\n"), 0o755)
	optsRot := baseOpts
	optsRot.BinaryVersionOverride = "1.5.24"
	preRot, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", optsRot)
	if preRot.ReadyForExecution || !strings.Contains(strings.Join(preRot.BlockingReasons, ";"), "provider_binary_changed") {
		t.Fatalf("expected provider_binary_changed block, got %+v", preRot.BlockingReasons)
	}

	// Restaura binário para testar falha do backend -> reserva marcada uncertain_consumed!
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\necho 1.5.23\n"), 0o755)
	failBackend := &fakeRealQueueBackend{failRun: true}
	optsFail := baseOpts
	optsFail.BackendOverride = failBackend
	claimed2 := claimed
	claimed2.ID = "t-real-2"
	preFail, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed2, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", optsFail)
	optsFail.AuthorizeFingerprint = preFail.ExecutionFingerprint
	item2 := QueueExecutionItem{TaskID: claimed2.ID, ProjectID: proj.ID, Kind: claimed2.Kind}
	resFail := executeRealQueueAgentTask(ctx, store, appPaths, supRoot, proj, &claimed2, &item2, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", optsFail, finish)
	if resFail.FinalState != task.StateFailed {
		t.Fatalf("expected failed state on backend crash, got %+v", resFail)
	}
	reservations, _ = store.ListReservations(ctx, "")
	foundUncertain := false
	for _, r := range reservations {
		if r.TaskID == "t-real-2" && r.State == scheduler.ReservationUncertainConsumed {
			foundUncertain = true
		}
	}
	if !foundUncertain {
		t.Fatalf("expected uncertain_consumed reservation on backend failure, got %+v", reservations)
	}

	// 4. Bloqueio contratual (ContractualCompatibilityOK = false) bloqueia mesmo em modo supervised!
	noContractGrant := grant
	noContractGrant.ID = "g-no-contract"
	noContractGrant.ContractualCompatibilityOK = false
	noContractGrant.GrantHash = scheduler.ComputeGrantHash(noContractGrant)
	_ = store.SaveGrant(ctx, noContractGrant)
	optsNoC := baseOpts
	optsNoC.GrantID = noContractGrant.ID
	preNoC, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", optsNoC)
	if preNoC.ReadyForExecution || !strings.Contains(strings.Join(preNoC.BlockingReasons, ";"), "contractual compatibility") {
		t.Fatalf("expected contractual compatibility block even in supervised mode, got %+v", preNoC.BlockingReasons)
	}

	// 5. Bloqueio por cota insuficiente (5% < 10%)
	qLow := provider.ParseAntigravityUsageJSON("antigravity-cli", "1.5.23",
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Carbon","buckets":[{"id":"g-w","window":"weekly","remaining_fraction":0.05,"reset_time":"2026-12-08T11:18:41Z"}]}]}}}`,
		now.Add(time.Minute), 15*time.Minute)
	_ = store.SaveQuotaSnapshot(ctx, qLow)
	optsLowQ := baseOpts
	optsLowQ.Now = now.Add(time.Minute)
	preLowQ, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", optsLowQ)
	if preLowQ.ReadyForExecution || !strings.Contains(strings.Join(preLowQ.BlockingReasons, ";"), "quota_below_reserve") {
		t.Fatalf("expected quota_below_reserve block, got %+v", preLowQ.BlockingReasons)
	}
}
