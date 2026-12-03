package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"praxis/internal/storage"
	"praxis/internal/task"
	"praxis/internal/tools"
	"praxis/internal/validator"
)

// fakePhase2521Backend permite simular cenários específicos de resposta do provedor
// (texto sem edição de arquivo, telemetria incompleta, cancelamento/falha, criação de symlink).
type fakePhase2521Backend struct {
	agyVersion     string
	probeCount     int
	inferenceCount int
	capturedPrompt string
	stdout         string
	stderr         string
	exitCode       int
	runErr         error
	writeDocPath   string
	createSymlink  bool
	cleanedUp      bool
}

func (f *fakePhase2521Backend) Kind() isolation.BackendKind { return isolation.BackendPodmanRootless }
func (f *fakePhase2521Backend) Prepare(_ context.Context, _ isolation.ExecutionSpec) error {
	return nil
}
func (f *fakePhase2521Backend) Cleanup(_ context.Context, _ string) error { return nil }
func (f *fakePhase2521Backend) Capabilities(_ context.Context) (isolation.BackendCapabilityReport, error) {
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
func (f *fakePhase2521Backend) Run(_ context.Context, spec isolation.ExecutionSpec) (isolation.ExecutionOutcome, error) {
	isProbe := spec.Network == isolation.NetworkDisabled && len(spec.Command) == 2 && spec.Command[1] == "--version"
	if isProbe {
		f.probeCount++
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
	if f.createSymlink && spec.WorkDir != "" {
		_ = os.Symlink("/etc/hosts", filepath.Join(spec.WorkDir, "docs", "evil-link.md"))
	}
	if f.writeDocPath != "" && spec.WorkDir != "" {
		dst := filepath.Join(spec.WorkDir, filepath.FromSlash(f.writeDocPath))
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		_ = os.WriteFile(dst, []byte("# Architecture\n\nUpdated by simulated agent.\n"), 0o644)
	}
	return isolation.ExecutionOutcome{
		ExitCode:  f.exitCode,
		Stdout:    f.stdout,
		Stderr:    f.stderr,
		CleanedUp: f.cleanedUp,
		Metrics:   isolation.ResourceMetrics{WallDuration: 25 * time.Millisecond},
	}, f.runErr
}

func setupPhase2521Env(t *testing.T, taskID, promptBody string, evidenceRefs []string, maxCalls int) (
	context.Context, *storage.SQLiteStore, config.AppPaths, string, project.Project, task.Task, tools.ContextBundle, QueueRealExecOptions,
) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	supRoot, _ := filepath.Abs(filepath.Join("..", ".."))
	repo := initCLITestRepo(t, map[string][]byte{
		"go.mod":                      []byte("module example.com/expb\n\ngo 1.24\n"),
		"docs/architecture.md":        []byte("# Base\n"),
		"internal/service/greeter.go": []byte("package service\n\nfunc Greet(name string) string { return \"hello \" + name }\n"),
	})

	dedHome := filepath.Join(tmp, "dedicated-profile")
	_ = os.MkdirAll(dedHome, 0o700)
	fakeBin := filepath.Join(tmp, "agy-sim")
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\necho 1.5.23\n"), 0o755)

	appPaths := config.AppPaths{
		DataDir:      filepath.Join(tmp, "data"),
		StateDir:     filepath.Join(tmp, "state"),
		EvidenceDir:  filepath.Join(tmp, "data", "evidence"),
		WorktreesDir: filepath.Join(tmp, "data", "worktrees"),
		ReportsDir:   filepath.Join(tmp, "data", "reports"),
		ProfilesDir:  filepath.Join(tmp, "data", "profiles"),
		DBPath:       filepath.Join(tmp, "data", "praxis.db"),
	}
	_ = appPaths.EnsureDirs()

	store, err := storage.Open(ctx, appPaths.DBPath, storage.Options{InstanceID: "test-2521"})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	now := time.Now().UTC()
	proj := project.Project{
		ID:                "exp-b",
		Name:              "Exp B",
		RootPath:          repo,
		TargetBranch:      "main",
		Active:            true,
		MaxAuthLevel:      task.AuthLevelDevLocal,
		ValidationProfile: "documentation",
		AllowedScopes:     []string{"docs/architecture.md"},
		AllowedTools:      []string{"git.repo.inventory"},
		DefaultProvider:   "antigravity-cli",
		DefaultModel:      "gemini-4-carbon-high",
		PromotionPolicy:   "human_approval_required",
		DefaultTimeout:    60 * time.Second,
		GitRepo:           true,
	}
	if err := store.CreateProject(ctx, proj); err != nil {
		t.Fatalf("create project: %v", err)
	}
	mSnap := provider.ParseAntigravityModelsDiscovery("antigravity-cli", "1.5.23", "gemini-4-carbon-high  Gemini 4 Carbon (High)\n", now)
	_, _ = store.ApplyModelDiscoverySnapshot(ctx, mSnap)
	qSnap := provider.ParseAntigravityUsageJSON("antigravity-cli", "1.5.23",
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Carbon","buckets":[{"id":"g-w","window":"weekly","remaining_fraction":0.30,"reset_time":"2026-12-08T11:18:41Z"}]}]}}}`,
		now, 15*time.Minute)
	_ = store.SaveQuotaSnapshot(ctx, qSnap)
	if err := store.SaveScheduleConfig(ctx, scheduler.ScheduleConfig{
		Timezone:                     "America/Sao_Paulo",
		WindowStart:                  "00:00",
		WindowEnd:                    "23:59",
		MinimumQuotaRemainingPercent: 10,
		MaxAICalls:                   maxCalls,
		Concurrency:                  1,
		Profile:                      selector.ProfileBalanced,
		PromotionPolicy:              scheduler.PromotionHumanApprovalRequired,
		PaidFallback:                 false,
		AutomaticAIRetry:             false,
		DeterministicRecovery:        true,
	}); err != nil {
		t.Fatalf("save schedule: %v", err)
	}
	grant := scheduler.OperationalGrant{
		ID:                         "grant-2521",
		ProjectID:                  proj.ID,
		AuthorizedBy:               "vini",
		MaxAuthLevel:               task.AuthLevelDevLocal,
		AllowedScopes:              []string{"docs/architecture.md"},
		AuthorizedProviders:        []string{"antigravity-cli"},
		AuthorizedModels:           []string{"gemini-4-carbon-high"},
		SelectionPolicy:            selector.ProfileBalanced,
		AllowedTaskKinds:           []task.Kind{task.KindAgent},
		ExpiresAt:                  now.Add(24 * time.Hour),
		MaxRealAICalls:             maxCalls,
		MaxTasks:                   maxCalls,
		MaxDuration:                time.Hour,
		MaxContextBytes:            128 * 1024,
		FinancialMode:              provider.FinancialModeSubscription,
		PaidFallbackAllowed:        false,
		ContractualCompatibilityOK: true,
		PromotionPolicy:            scheduler.PromotionHumanApprovalRequired,
		CreatedAt:                  now,
	}
	grant.GrantHash = scheduler.ComputeGrantHash(grant)
	if err := store.SaveGrant(ctx, grant); err != nil {
		t.Fatalf("save grant: %v", err)
	}

	claimed := task.Task{
		ID:                taskID,
		ProjectID:         proj.ID,
		Title:             "Atualizar documentação técnica",
		Objective:         "Atender ao objetivo documental: Atualizar documentação técnica de arquitetura do projeto em docs/architecture.md",
		Kind:              task.KindAgent,
		AuthLevel:         task.AuthLevelDevLocal,
		Scope:             []string{"docs/architecture.md"},
		ValidationProfile: string(validator.ProfileDocumentation),
		RequestedModel:    "gemini-4-carbon-high",
		Timeout:           60 * time.Second,
		Attempts:          1,
		MaxAttempts:       1,
		EvidenceRefs:      append([]string(nil), evidenceRefs...),
		AgentRequest:      &provider.ExecutionRequest{TaskID: taskID, Prompt: promptBody, Model: "gemini-4-carbon-high"},
	}

	ctxBundle, err := tools.BuildContext(ctx, tools.ContextRequest{
		ProjectID:         proj.ID,
		RepoDir:           repo,
		Objective:         claimed.Objective,
		AllowedScope:      claimed.Scope,
		ValidationProfile: string(validator.ProfileDocumentation),
	})
	if err != nil {
		t.Fatalf("build context: %v", err)
	}

	opts := QueueRealExecOptions{
		GrantID:                "grant-2521",
		ExecutionMode:          "supervised",
		DedicatedHomeDir:       dedHome,
		Image:                  "localhost/praxis-agent:test",
		ImageDigest:            "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		MemoryMB:               1024,
		PIDsMax:                128,
		CPUs:                   1.0,
		AuthorizeRealInference: true,
		ConfirmNoPaidFallback:  true,
		AcceptRisksCSV:         "dedicated_profile_tool_access,no_egress_filtering,lan_access_possible,shared_kernel_rootless,internal_sandbox_unverified_for_edits,edit_mode_unverified_non_interactive,no_external_billing_confirmation",
		Now:                    now,
		BinaryPathOverride:     fakeBin,
		BinaryVersionOverride:  "1.5.23",
	}
	return ctx, store, appPaths, supRoot, proj, claimed, ctxBundle, opts
}

func TestPhase2521_TextOnlyResponsePreservesEvidenceAndRejectsDocNoChanges(t *testing.T) {
	promptBody := "[TRUSTED_SUPERVISOR_INSTRUCTIONS]\nUpdate docs/architecture.md\n[/TRUSTED_SUPERVISOR_INSTRUCTIONS]\n"
	origSum := sha256.Sum256([]byte(promptBody))
	origHex := hex.EncodeToString(origSum[:])

	ctx, store, appPaths, supRoot, proj, claimed, ctxBundle, opts := setupPhase2521Env(
		t, "task-text-only", promptBody, []string{"prompt_hash:" + origHex, "planned_category:T1"}, 2,
	)

	// Agente retorna SUCCESS com resposta textual, mas NÃO edita nenhum arquivo.
	fb := &fakePhase2521Backend{
		agyVersion: "1.5.23",
		stdout:     `{"status":"SUCCESS","response":"Here is the architecture markdown in chat only.","duration_seconds":2.5,"num_turns":1,"usage":{"input_tokens":10519,"output_tokens":551,"thinking_tokens":489,"cache_read_tokens":0,"total_tokens":11070}}`,
		exitCode:   0,
		cleanedUp:  true,
	}
	opts.BackendOverride = fb
	pre, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	opts.AuthorizeFingerprint = pre.ExecutionFingerprint

	item := QueueExecutionItem{TaskID: claimed.ID, ProjectID: proj.ID, Kind: claimed.Kind}
	finish := func(st task.State, outcome, verdict, reason string, _ *task.Result) QueueExecutionItem {
		item.FinalState = st
		item.OperationalOutcome = outcome
		item.TechnicalVerdict = verdict
		item.Reason = reason
		return item
	}

	res := executeAgentQueueTask(ctx, store, appPaths, supRoot, proj, &claimed, &item, false, opts, finish)

	// 1. Validador independente DEVE rejeitar com DOC_NO_CHANGES (nunca enfraquecer!).
	if res.FinalState != task.StateFailed || res.TechnicalVerdict != "rejected" {
		t.Fatalf("expected rejected/failed on text-only response, got state=%s verdict=%s reason=%s", res.FinalState, res.TechnicalVerdict, res.Reason)
	}
	if !strings.Contains(res.Reason, "no documentation files were created or modified") {
		t.Fatalf("expected DOC_NO_CHANGES reason, got %q", res.Reason)
	}

	// 2. Zero retry automático (apenas 1 inferência).
	if fb.inferenceCount != 1 {
		t.Fatalf("expected exactly 1 inference (zero auto retry), got %d", fb.inferenceCount)
	}

	// 3. Prompt exato entregue == autorizado, preservado em 0600, hashes orig == sanitized.
	if fb.capturedPrompt != promptBody {
		t.Fatalf("delivered prompt mismatch")
	}
	if res.PromptOriginalSHA256 != origHex || res.PromptSanitizedSHA256 != origHex {
		t.Fatalf("expected clean prompt hashes equal %s, got orig=%s san=%s", origHex, res.PromptOriginalSHA256, res.PromptSanitizedSHA256)
	}
	fi, err := os.Stat(res.PromptEvidencePath)
	if err != nil {
		t.Fatalf("prompt evidence file missing: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected prompt evidence mode 0600, got %o", fi.Mode().Perm())
	}

	// 4. Resposta sanitizada do fornecedor preservada MESMO quando validação rejeita!
	if res.ProviderResponsePath == "" {
		t.Fatalf("expected ProviderResponsePath to be preserved on rejected contribution")
	}
	rawResp, err := os.ReadFile(res.ProviderResponsePath)
	if err != nil {
		t.Fatalf("read provider response evidence: %v", err)
	}
	if !strings.Contains(string(rawResp), "Here is the architecture markdown in chat only.") {
		t.Fatalf("provider response text not preserved in %s: %s", res.ProviderResponsePath, string(rawResp))
	}

	// 5. Telemetria completa e reserva confirmada.
	if res.ProviderTelemetry == nil {
		t.Fatalf("expected ProviderTelemetry to be populated")
	}
	if res.ProviderTelemetry.BudgetReservationState != string(scheduler.ReservationConfirmedConsumed) {
		t.Fatalf("expected confirmed_consumed, got %q", res.ProviderTelemetry.BudgetReservationState)
	}
	if !res.ProviderTelemetry.TokensObserved || res.ProviderTelemetry.TotalTokens == nil || *res.ProviderTelemetry.TotalTokens != 11070 {
		t.Fatalf("expected observed total_tokens=11070, got %+v", res.ProviderTelemetry)
	}
	if res.ProviderTelemetry.ObservedModel != "unknown" || res.ProviderTelemetry.IdentityConfirmed {
		t.Fatalf("expected observed_model=unknown and identity_confirmed=false, got %+v", res.ProviderTelemetry)
	}

	// 6. Consistência de classificação: planned_category=T1 vs effective_category=T3.
	if res.PlannedCategory != "T1" || res.EffectiveCategory != "T3" {
		t.Fatalf("expected planned_category=T1 effective_category=T3, got planned=%q effective=%q", res.PlannedCategory, res.EffectiveCategory)
	}
}

func TestPhase2521_PromptRedactionDistinguishesOriginalAndSanitizedSHA(t *testing.T) {
	dir := t.TempDir()
	rawPrompt := "Header\nAPI_KEY=supersecretvalue123456\nFooter\n"
	path, origSHA, sanSHA, redacted, err := persistDeliveredPromptEvidence(dir, "task-secret", rawPrompt)
	if err != nil {
		t.Fatalf("persistDeliveredPromptEvidence failed: %v", err)
	}
	if !redacted || origSHA == sanSHA {
		t.Fatalf("expected redacted=true and origSHA != sanSHA, got redacted=%t orig=%s san=%s", redacted, origSHA, sanSHA)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved prompt: %v", err)
	}
	if strings.Contains(string(saved), "supersecretvalue123456") {
		t.Fatalf("secret leaked into saved prompt evidence!")
	}
	if !strings.Contains(string(saved), "API_KEY=[REDACTED]") {
		t.Fatalf("expected redaction marker, got %q", string(saved))
	}
}

func TestPhase2521_IncompleteTelemetryNeverConfusesUnknownWithZero(t *testing.T) {
	promptBody := "[TRUSTED] Doc task\n"
	ctx, store, appPaths, supRoot, proj, claimed, ctxBundle, opts := setupPhase2521Env(
		t, "task-incomplete-tel", promptBody, nil, 2,
	)

	// Provedor retorna SUCCESS mas SEM usage e SEM model.
	fb := &fakePhase2521Backend{
		agyVersion:   "1.5.23",
		writeDocPath: "docs/architecture.md",
		stdout:       `{"status":"SUCCESS","response":"done"}`,
		exitCode:     0,
		cleanedUp:    true,
	}
	opts.BackendOverride = fb
	pre, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	opts.AuthorizeFingerprint = pre.ExecutionFingerprint

	item := QueueExecutionItem{TaskID: claimed.ID, ProjectID: proj.ID, Kind: claimed.Kind}
	finish := func(st task.State, outcome, verdict, reason string, _ *task.Result) QueueExecutionItem {
		item.FinalState = st
		item.OperationalOutcome = outcome
		item.TechnicalVerdict = verdict
		item.Reason = reason
		return item
	}

	res := executeRealQueueAgentTask(ctx, store, appPaths, supRoot, proj, &claimed, &item, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts, finish)
	if res.ProviderTelemetry == nil {
		t.Fatalf("expected ProviderTelemetry")
	}
	if res.ProviderTelemetry.TokensObserved {
		t.Fatalf("expected TokensObserved=false when usage omitted")
	}
	if res.ProviderTelemetry.TokenUsageState != "not_observed" {
		t.Fatalf("expected token_usage_state=not_observed, got %q", res.ProviderTelemetry.TokenUsageState)
	}
	if res.ProviderTelemetry.InputTokens != nil || res.ProviderTelemetry.OutputTokens != nil || res.ProviderTelemetry.TotalTokens != nil {
		t.Fatalf("unobserved token counts must be nil (never 0), got %+v", res.ProviderTelemetry)
	}
	if res.ProviderTelemetry.ObservedModel != "unknown" || res.ProviderTelemetry.IdentityConfirmed {
		t.Fatalf("expected unknown model, got %+v", res.ProviderTelemetry)
	}
}

func TestPhase2521_ToolCancellationAndWriteFailurePreserveDiagnostics(t *testing.T) {
	// Caso A: cancelamento / falha do provedor (non-zero exit, sem resposta estruturada)
	promptBody := "[TRUSTED] Doc task\n"
	ctx, store, appPaths, supRoot, proj, claimed, ctxBundle, opts := setupPhase2521Env(
		t, "task-canceled", promptBody, nil, 2,
	)
	fbCancel := &fakePhase2521Backend{
		agyVersion: "1.5.23",
		stderr:     "tool execution canceled by policy",
		exitCode:   124,
		runErr:     os.ErrDeadlineExceeded,
		cleanedUp:  true,
	}
	opts.BackendOverride = fbCancel
	pre, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	opts.AuthorizeFingerprint = pre.ExecutionFingerprint

	item := QueueExecutionItem{TaskID: claimed.ID, ProjectID: proj.ID, Kind: claimed.Kind}
	finish := func(st task.State, outcome, verdict, reason string, _ *task.Result) QueueExecutionItem {
		item.FinalState = st
		item.OperationalOutcome = outcome
		item.TechnicalVerdict = verdict
		item.Reason = reason
		return item
	}
	resCancel := executeRealQueueAgentTask(ctx, store, appPaths, supRoot, proj, &claimed, &item, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts, finish)
	if resCancel.FinalState != task.StateFailed || fbCancel.inferenceCount != 1 {
		t.Fatalf("expected single failed attempt on cancel, got state=%s inf=%d", resCancel.FinalState, fbCancel.inferenceCount)
	}
	if resCancel.ProviderResponsePath == "" {
		t.Fatalf("expected provider-failure diagnostic path on cancel")
	}
	if resCancel.ProviderTelemetry == nil || resCancel.ProviderTelemetry.BudgetReservationState != string(scheduler.ReservationUncertainConsumed) {
		t.Fatalf("expected uncertain_consumed on failed provider without status, got %+v", resCancel.ProviderTelemetry)
	}

	// Caso B: falha de escrita / violação de sincronização (symlink criado pelo agente)
	ctx2, store2, appPaths2, supRoot2, proj2, claimed2, ctxBundle2, opts2 := setupPhase2521Env(
		t, "task-sync-fail", promptBody, nil, 2,
	)
	fbSync := &fakePhase2521Backend{
		agyVersion:    "1.5.23",
		createSymlink: true,
		stdout:        `{"status":"SUCCESS","response":"created symlink"}`,
		exitCode:      0,
		cleanedUp:     true,
	}
	opts2.BackendOverride = fbSync
	pre2, _, _, _, _, _ := prepareRealQueueExecution(ctx2, store2, appPaths2, supRoot2, proj2, &claimed2, validator.ProfileDocumentation, ctxBundle2, "gemini-4-carbon-high", opts2)
	opts2.AuthorizeFingerprint = pre2.ExecutionFingerprint

	item2 := QueueExecutionItem{TaskID: claimed2.ID, ProjectID: proj2.ID, Kind: claimed2.Kind}
	finish2 := func(st task.State, outcome, verdict, reason string, _ *task.Result) QueueExecutionItem {
		item2.FinalState = st
		item2.OperationalOutcome = outcome
		item2.TechnicalVerdict = verdict
		item2.Reason = reason
		return item2
	}
	resSync := executeRealQueueAgentTask(ctx2, store2, appPaths2, supRoot2, proj2, &claimed2, &item2, validator.ProfileDocumentation, ctxBundle2, "gemini-4-carbon-high", opts2, finish2)
	if resSync.FinalState != task.StateFailed {
		t.Fatalf("expected failed on symlink sync violation, got %s", resSync.FinalState)
	}
	if resSync.ProviderResponsePath == "" {
		t.Fatalf("expected provider-failure diagnostic saved on workspace_sync failure")
	}
	rawDiag, err := os.ReadFile(resSync.ProviderResponsePath)
	if err != nil {
		t.Fatalf("read sync failure diagnostic: %v", err)
	}
	var diagObj map[string]any
	if err := json.Unmarshal(rawDiag, &diagObj); err != nil || diagObj["failure_stage"] != "workspace_sync" {
		t.Fatalf("expected failure_stage=workspace_sync in diagnostic, got %s", string(rawDiag))
	}
}

func TestPhase2521_DryRunAnticipatesWindowAndGrantBudgetExhaustion(t *testing.T) {
	promptBody := "[TRUSTED] Doc task\n"
	ctx, store, appPaths, supRoot, proj, claimed, ctxBundle, opts := setupPhase2521Env(
		t, "task-budget-dryrun", promptBody, nil, 1,
	)
	opts.DryRun = true
	opts.BackendOverride = &fakePhase2521Backend{agyVersion: "1.5.23"}

	// Simula 1 chamada já consumida na mesma janela sob OUTRA concessão (ex.: grant-old).
	schedCfg, _, _ := store.GetScheduleConfig(ctx)
	winKey := schedCfg.EvaluateWindow(opts.Now, 0).WindowKey
	if _, err := store.ReserveBudgetSlot(ctx, scheduler.BudgetReservation{
		GrantID:    "grant-old",
		WindowKey:  winKey,
		TaskID:     "prev-task",
		ProviderID: "antigravity-cli",
		ModelID:    "gemini-4-carbon-high",
		ReservedAt: opts.Now.Add(-5 * time.Minute),
	}, 1, 1); err != nil {
		t.Fatalf("seed window reservation: %v", err)
	}

	// 1. Concessão nova (grant-2521: 0/1), mas janela esgotada (1/1) -> dry-run DEVE antecipar o bloqueio!
	pre, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	if pre.GrantBudgetUsed != 0 || pre.GrantBudgetLimit != 1 || pre.WindowBudgetUsed != 1 || pre.WindowBudgetLimit != 1 {
		t.Fatalf("unexpected preflight budget counts: grant=%d/%d window=%d/%d",
			pre.GrantBudgetUsed, pre.GrantBudgetLimit, pre.WindowBudgetUsed, pre.WindowBudgetLimit)
	}
	if !strings.Contains(strings.Join(pre.BlockingReasons, ";"), "reached max_ai_calls (1/1)") {
		t.Fatalf("expected dry-run to anticipate window budget exhaustion, got blocking=%v", pre.BlockingReasons)
	}
	if pre.ReadyForExecution {
		t.Fatalf("dry-run must not report ReadyForExecution=true when window budget is exhausted")
	}
	if resList, _ := store.ListReservations(ctx, ""); len(resList) != 1 {
		t.Fatalf("dry-run must not create any new budget reservation, got %d", len(resList))
	}

	// 2. Aumentando o teto da janela para 2 (preservando a reserva anterior 1/2), o bloqueio da janela desaparece!
	schedCfg.MaxAICalls = 2
	if err := store.SaveScheduleConfig(ctx, schedCfg); err != nil {
		t.Fatalf("update schedule max_ai_calls: %v", err)
	}
	pre2, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	if strings.Contains(strings.Join(pre2.BlockingReasons, ";"), "orçamento esgotado") {
		t.Fatalf("expected no budget exhaustion with grant=0/1 and window=1/2, got %v", pre2.BlockingReasons)
	}
	if pre2.WindowBudgetUsed != 1 || pre2.WindowBudgetLimit != 2 || pre2.GrantBudgetUsed != 0 || pre2.GrantBudgetLimit != 1 {
		t.Fatalf("unexpected updated preflight budget counts: grant=%d/%d window=%d/%d",
			pre2.GrantBudgetUsed, pre2.GrantBudgetLimit, pre2.WindowBudgetUsed, pre2.WindowBudgetLimit)
	}

	// 3. Se a própria concessão atingir 1/1 (mesmo com janela 2/3), dry-run DEVE antecipar bloqueio da concessão!
	schedCfg.MaxAICalls = 3
	_ = store.SaveScheduleConfig(ctx, schedCfg)
	if _, err := store.ReserveBudgetSlot(ctx, scheduler.BudgetReservation{
		GrantID:    "grant-2521",
		WindowKey:  winKey,
		TaskID:     "prev-task-2",
		ProviderID: "antigravity-cli",
		ModelID:    "gemini-4-carbon-high",
		ReservedAt: opts.Now.Add(-2 * time.Minute),
	}, 1, 3); err != nil {
		t.Fatalf("seed grant reservation: %v", err)
	}
	pre3, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	if !strings.Contains(strings.Join(pre3.BlockingReasons, ";"), "reached max_real_ai_calls (1/1)") {
		t.Fatalf("expected dry-run to anticipate grant budget exhaustion, got blocking=%v", pre3.BlockingReasons)
	}
}
