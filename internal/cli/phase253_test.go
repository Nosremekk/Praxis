package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/config"
	"praxis/internal/isolation"
	"praxis/internal/planner"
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

// runApprovedDocCycle cria um repositório descartável + ciclo real validado (perfil documentation,
// determinístico sem bwrap) com veredito approved_technical e grava o plano/tarefa no SQLite.
func setupPhase253ApprovedCandidate(t *testing.T, profile validator.ValidationProfile, maxAuth task.AuthLevel, promoPolicy string) (
	context.Context, string, *storage.SQLiteStore, config.AppPaths, project.Project, selfcycle.CycleResult, string,
) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	supRoot, _ := filepath.Abs(filepath.Join("..", ".."))

	files := map[string][]byte{
		"go.mod":               []byte("module example.com/p253\n\ngo 1.24\n"),
		"docs/architecture.md": []byte("# Architecture\n\nInitial.\n"),
		"norm.go":              []byte("package p253\n\nfunc Normalize(s string) string {\n\treturn s\n}\n"),
		"norm_test.go":         []byte("package p253\n\nimport \"testing\"\n\nfunc TestNormalize(t *testing.T) {\n\tif Normalize(\"  a  \") != \"a\" {\n\t\tt.Fatal(\"want a\")\n\t}\n}\n"),
	}
	repo := initCLITestRepo(t, files)

	appPaths := config.AppPaths{
		DataDir:      filepath.Join(tmp, "data"),
		StateDir:     filepath.Join(tmp, "state"),
		WorktreesDir: filepath.Join(tmp, "data", "worktrees"),
		EvidenceDir:  filepath.Join(tmp, "data", "evidence"),
		ReportsDir:   filepath.Join(tmp, "data", "reports"),
		ProfilesDir:  filepath.Join(tmp, "data", "profiles"),
		DBPath:       filepath.Join(tmp, "data", "praxis.db"),
	}
	_ = appPaths.EnsureDirs()

	store, err := storage.Open(ctx, appPaths.DBPath, storage.Options{InstanceID: "p253-1"})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	scope := []string{"docs/architecture.md"}
	if profile == validator.ProfileGo {
		scope = []string{"norm.go"}
	}
	proj := project.Project{
		ID:                "exp-253",
		Name:              "Exp 253",
		RootPath:          repo,
		TargetBranch:      "main",
		Active:            true,
		MaxAuthLevel:      maxAuth,
		ValidationProfile: string(profile),
		AllowedScopes:     scope,
		AllowedTools:      []string{"git.repo.inventory", "git.diff.summary"},
		DefaultProvider:   "antigravity-cli",
		DefaultModel:      "gemini-4-carbon-high",
		PromotionPolicy:   promoPolicy,
		DefaultTimeout:    60 * time.Second,
		GitRepo:           true,
	}
	if err := store.CreateProject(ctx, proj); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	now := time.Now().UTC()
	p := planner.Plan{
		SchemaVersion:     planner.PlanSchemaVersion,
		ID:                "plan-253",
		ProjectID:         proj.ID,
		OriginalObjective: "Test phase 253",
		BaselineCommit:    gitHeadInDir(t, repo),
		State:             planner.PlanValidated,
		Limits:            planner.DefaultPlanLimits(),
		Strategy:          selector.ProfileBalanced,
		Provenance:        "test",
		Subtasks: []planner.Subtask{
			{
				ID: "st-1-work", Title: "Work", Objective: "Update file", NeedsAI: true, ModifiesCode: true,
				Category: selector.CategoryT1, AuthLevel: task.AuthLevelDevLocal, Scope: scope,
				ValidationProfile: string(profile), Priority: task.PriorityHigh, Timeout: 60 * time.Second,
				GeneratedPrompt: "[TRUSTED] update",
			},
		},
		CreatedAt: now, UpdatedAt: now,
	}
	_ = store.SavePlan(ctx, p)
	_, _ = store.ApprovePlan(ctx, p.ID, "vini", now)
	_, _, _, _ = store.MaterializePlanTransactional(ctx, p.ID, now)

	taskID := "plan-253--st-1-work"
	cycleDB := filepath.Join(appPaths.StateDir, "cycle-253.db")

	var impl selfcycle.ImplementerFunc
	if profile == validator.ProfileDocumentation {
		impl = func(_ context.Context, wt string) error {
			return os.WriteFile(filepath.Join(wt, "docs", "architecture.md"), []byte("# Architecture\n\nUpdated deterministically.\n"), 0o644)
		}
	} else {
		impl = func(_ context.Context, wt string) error {
			return os.WriteFile(filepath.Join(wt, "norm.go"), []byte("package p253\n\nimport \"strings\"\n\nfunc Normalize(s string) string {\n\treturn strings.TrimSpace(s)\n}\n"), 0o644)
		}
	}

	probe := &isolation.ProbeReport{
		SetpgidAvailable: true,
		BwrapFunctional:  false,
	}
	res, err := selfcycle.RunCycle(ctx, selfcycle.CycleRequest{
		SupervisorRoot:     supRoot,
		TargetRepoDir:      repo,
		ProjectID:          proj.ID,
		WorktreeBaseDir:    appPaths.WorktreesDir,
		EvidenceDir:        appPaths.EvidenceDir,
		DBPath:             cycleDB,
		TaskID:             taskID,
		TaskTitle:          "Work",
		TaskObjective:      "Update file",
		AllowedScope:       scope,
		AuthLevel:          task.AuthLevelDevLocal,
		Timeout:            60 * time.Second,
		ValidationTimeout:  60 * time.Second,
		ValidatorProfile:   profile,
		ProviderID:         "antigravity-cli",
		Implementer:        impl,
		RequiredIsolation:  isolation.LevelProcessGroup,
		IsolationProbe:     probe,
		AllowSimulatedRun:  false,
		CleanupWorktreeEnd: false,
	})
	if err != nil {
		t.Fatalf("RunCycle failed: %v", err)
	}
	if res.Report.Comparison.Verdict != validator.VerdictApprovedTechnical {
		t.Fatalf("expected approved_technical, got %s (reasons=%v)", res.Report.Comparison.Verdict, res.Report.Comparison.Reasons)
	}

	// Marca tarefa no SQLite da fila como awaiting_approval com a referência do manifesto.
	tRec, _ := store.Get(ctx, taskID)
	_ = task.Transition(&tRec, task.StateRunning, "", now)
	_ = task.Transition(&tRec, task.StateAwaitingApproval, "approved_technical", now)
	tRec.EvidenceRefs = append(tRec.EvidenceRefs, "manifest:"+res.Bundle.Manifest.ManifestHash, res.Bundle.RunDir)
	_ = store.Update(ctx, tRec)

	return ctx, repo, store, appPaths, proj, res, taskID
}

func gitHeadInDir(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse HEAD: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func TestPhase253_ManualPromoteSyncsSQLiteAndRestartPersistence(t *testing.T) {
	ctx, repo, store, appPaths, _, res, taskID := setupPhase253ApprovedCandidate(
		t, validator.ProfileDocumentation, task.AuthLevelDevLocal, string(scheduler.PromotionHumanApprovalRequired),
	)
	ledger := filepath.Join(appPaths.DataDir, "promotion-ledger.json")

	// Calcula diff_sha256 via dry-run.
	plan, err := selfcycle.InspectPromotionCandidate(ctx, selfcycle.PromotionRequest{
		TargetRepoDir:        repo,
		SourceEvidenceDir:    res.Bundle.RunDir,
		SourceWorktreeDir:    res.Workspace.WorktreePath,
		ExpectedManifestHash: res.Bundle.Manifest.ManifestHash,
		ApprovalLedgerPath:   ledger,
	})
	if err != nil {
		t.Fatalf("InspectPromotionCandidate: %v", err)
	}

	// Fecha o store do setup para liberar o flock antes de invocar o comando CLI self-promote.
	_ = store.Close()

	// 1. Promoção manual via CLI self-promote -> sincroniza SQLite (tarefa succeeded + plano completed)!
	var out, errBuf bytes.Buffer
	code := runSelfPromote([]string{
		"-repo", repo,
		"-source-evidence", res.Bundle.RunDir,
		"-source-worktree", res.Workspace.WorktreePath,
		"-manifest-hash", res.Bundle.Manifest.ManifestHash,
		"-candidate-hash", res.Bundle.Manifest.CandidateHash,
		"-diff-sha256", plan.DiffSHA256,
		"-approved-by", "vini",
		"-approval-ledger", ledger,
		"-authorize-promotion",
	}, appPaths, appPaths.DBPath, &out, &errBuf)
	if code != ExitOK {
		t.Fatalf("self-promote failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	var rep SelfPromoteReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if !rep.StateSynchronized || rep.PlanState != string(planner.PlanCompleted) || rep.ResultCommit == "" {
		t.Fatalf("expected StateSynchronized=true and PlanState=completed, got %+v", rep)
	}

	// 15. Reinicialização do supervisor após integração -> estado continua consistente!
	_ = store.Close()
	reopened, err := storage.Open(ctx, appPaths.DBPath, storage.Options{InstanceID: "p253-restarted"})
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()

	tAfter, err := reopened.Get(ctx, taskID)
	if err != nil || tAfter.State != task.StateSucceeded || tAfter.OperationalOutcome != "promoted_local" {
		t.Fatalf("expected task succeeded/promoted_local after restart, got %+v err=%v", tAfter, err)
	}
	pStatus, err := reopened.GetPlanStatus(ctx, "plan-253")
	if err != nil || pStatus.PlanState != planner.PlanCompleted {
		t.Fatalf("expected plan completed after restart, got %+v err=%v", pStatus, err)
	}
	lin, _ := reopened.ListPlanLineage(ctx, "plan-253")
	if len(lin) != 1 || lin[0].IntegratedCommit != rep.ResultCommit {
		t.Fatalf("expected 1 plan_lineage entry matching %s, got %+v", rep.ResultCommit, lin)
	}
}

func TestPhase253_ReconciliationRecoveryIdempotencyAndTamperGuards(t *testing.T) {
	ctx, repo, store, appPaths, _, res, taskID := setupPhase253ApprovedCandidate(
		t, validator.ProfileDocumentation, task.AuthLevelDevLocal, string(scheduler.PromotionHumanApprovalRequired),
	)
	ledger := filepath.Join(appPaths.DataDir, "promotion-ledger.json")

	// Simula interrupção APÓS commit Git + ledger, ANTES da atualização SQLite (exatamente o caso exp-b!):
	plan, _ := selfcycle.InspectPromotionCandidate(ctx, selfcycle.PromotionRequest{
		TargetRepoDir:        repo,
		SourceEvidenceDir:    res.Bundle.RunDir,
		SourceWorktreeDir:    res.Workspace.WorktreePath,
		ExpectedManifestHash: res.Bundle.Manifest.ManifestHash,
		ApprovalLedgerPath:   ledger,
	})
	promoRes, err := selfcycle.PromoteApprovedCandidate(ctx, selfcycle.PromotionRequest{
		TargetRepoDir:         repo,
		SourceEvidenceDir:     res.Bundle.RunDir,
		SourceWorktreeDir:     res.Workspace.WorktreePath,
		ExpectedManifestHash:  res.Bundle.Manifest.ManifestHash,
		ExpectedCandidateHash: res.Bundle.Manifest.CandidateHash,
		ExpectedDiffSHA256:    plan.DiffSHA256,
		Approver:              "vini",
		ApprovalLedgerPath:    ledger,
		AuthorizePromotion:    true,
	})
	if err != nil {
		t.Fatalf("PromoteApprovedCandidate: %v", err)
	}
	headBeforeReconcile := gitHeadInDir(t, repo)

	// Fecha o store do setup para liberar o flock antes de invocar o comando CLI self-promote -reconcile.
	_ = store.Close()

	// 2. Reconciliação dry-run (somente leitura)
	var out, errBuf bytes.Buffer
	code := runSelfPromote([]string{
		"-reconcile", "-dry-run",
		"-repo", repo,
		"-commit", promoRes.ResultCommit,
		"-source-evidence", res.Bundle.RunDir,
		"-source-worktree", res.Workspace.WorktreePath,
		"-manifest-hash", res.Bundle.Manifest.ManifestHash,
		"-candidate-hash", res.Bundle.Manifest.CandidateHash,
		"-diff-sha256", plan.DiffSHA256,
		"-approval-ledger", ledger,
	}, appPaths, appPaths.DBPath, &out, &errBuf)
	if code != ExitOK {
		t.Fatalf("reconcile dry-run failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	if checkStore, sErr := storage.Open(ctx, appPaths.DBPath, storage.Options{InstanceID: "p253-chk1"}); sErr == nil {
		if tMid, _ := checkStore.Get(ctx, taskID); tMid.State != task.StateAwaitingApproval {
			_ = checkStore.Close()
			t.Fatalf("reconcile dry-run must not mutate sqlite state, got %s", tMid.State)
		}
		_ = checkStore.Close()
	}

	// 2 & 4. Reconciliação real autorizada -> atualiza SQLite sem criar novo commit e sem chamar IA!
	out.Reset()
	errBuf.Reset()
	code = runSelfPromote([]string{
		"-reconcile", "-authorize-reconcile",
		"-repo", repo,
		"-commit", promoRes.ResultCommit,
		"-source-evidence", res.Bundle.RunDir,
		"-source-worktree", res.Workspace.WorktreePath,
		"-manifest-hash", res.Bundle.Manifest.ManifestHash,
		"-candidate-hash", res.Bundle.Manifest.CandidateHash,
		"-diff-sha256", plan.DiffSHA256,
		"-approval-ledger", ledger,
	}, appPaths, appPaths.DBPath, &out, &errBuf)
	if code != ExitOK {
		t.Fatalf("reconcile failed: code=%d out=%s err=%s", code, out.String(), errBuf.String())
	}
	if gitHeadInDir(t, repo) != headBeforeReconcile {
		t.Fatalf("reconcile must NEVER create a duplicate commit")
	}
	// 17. Zero reservas criadas durante reconciliação!
	checkStore2, sErr := storage.Open(ctx, appPaths.DBPath, storage.Options{InstanceID: "p253-chk2"})
	if sErr != nil {
		t.Fatalf("reopen store after reconcile: %v", sErr)
	}
	if resList, _ := checkStore2.ListReservations(ctx, ""); len(resList) != 0 {
		_ = checkStore2.Close()
		t.Fatalf("reconcile must not create budget reservations, got %d", len(resList))
	}
	if tDone, _ := checkStore2.Get(ctx, taskID); tDone.State != task.StateSucceeded {
		_ = checkStore2.Close()
		t.Fatalf("expected task succeeded after reconcile, got %s", tDone.State)
	}
	if pSt, _ := checkStore2.GetPlanStatus(ctx, "plan-253"); pSt.PlanState != planner.PlanCompleted {
		_ = checkStore2.Close()
		t.Fatalf("expected plan completed after reconcile, got %s", pSt.PlanState)
	}
	_ = checkStore2.Close()

	// 3. Reconciliação repetida é 100% idempotente (não duplica plan_lineage nem falha)!
	out.Reset()
	errBuf.Reset()
	code = runSelfPromote([]string{
		"-reconcile", "-authorize-reconcile",
		"-repo", repo,
		"-commit", promoRes.ResultCommit,
		"-source-evidence", res.Bundle.RunDir,
		"-source-worktree", res.Workspace.WorktreePath,
		"-manifest-hash", res.Bundle.Manifest.ManifestHash,
		"-approval-ledger", ledger,
	}, appPaths, appPaths.DBPath, &out, &errBuf)
	if code != ExitOK {
		t.Fatalf("repeated reconcile must be idempotent, got code=%d out=%s", code, out.String())
	}
	checkStore3, _ := storage.Open(ctx, appPaths.DBPath, storage.Options{InstanceID: "p253-chk3"})
	if lin, _ := checkStore3.ListPlanLineage(ctx, "plan-253"); len(lin) != 1 {
		_ = checkStore3.Close()
		t.Fatalf("repeated reconcile duplicated plan_lineage: len=%d", len(lin))
	}
	_ = checkStore3.Close()

	// 5. Commit incompatível com o manifesto -> bloqueado!
	if _, err := selfcycle.VerifyPromotedCommitForReconciliation(ctx, selfcycle.ReconcileRequest{
		TargetRepoDir:        repo,
		SourceEvidenceDir:    res.Bundle.RunDir,
		SourceWorktreeDir:    res.Workspace.WorktreePath,
		ExpectedManifestHash: res.Bundle.Manifest.ManifestHash,
		IntegratedCommit:     res.Bundle.Manifest.BaseCommit, // commit base (errado!)
		ApprovalLedgerPath:   ledger,
	}); err == nil {
		t.Fatalf("expected error for commit incompatible with manifest")
	}

	// 7. Ledger ausente -> bloqueado!
	if _, err := selfcycle.VerifyPromotedCommitForReconciliation(ctx, selfcycle.ReconcileRequest{
		TargetRepoDir:        repo,
		SourceEvidenceDir:    res.Bundle.RunDir,
		SourceWorktreeDir:    res.Workspace.WorktreePath,
		ExpectedManifestHash: res.Bundle.Manifest.ManifestHash,
		IntegratedCommit:     promoRes.ResultCommit,
		ApprovalLedgerPath:   filepath.Join(t.TempDir(), "missing-ledger.json"),
	}); err == nil {
		t.Fatalf("expected error for missing ledger")
	}

	// 6. Candidato adulterado após validação -> bloqueado!
	_ = os.WriteFile(filepath.Join(res.Workspace.WorktreePath, "docs", "architecture.md"), []byte("# TAMPERED\n"), 0o644)
	if _, err := selfcycle.VerifyPromotedCommitForReconciliation(ctx, selfcycle.ReconcileRequest{
		TargetRepoDir:        repo,
		SourceEvidenceDir:    res.Bundle.RunDir,
		SourceWorktreeDir:    res.Workspace.WorktreePath,
		ExpectedManifestHash: res.Bundle.Manifest.ManifestHash,
		IntegratedCommit:     promoRes.ResultCommit,
		ApprovalLedgerPath:   ledger,
	}); err == nil {
		t.Fatalf("expected error for tampered candidate worktree")
	}
}

func TestPhase253_AutoPromotionN4GuardsAndLineageUnblock(t *testing.T) {
	ctx, repo, store, appPaths, proj, res, taskID := setupPhase253ApprovedCandidate(
		t, validator.ProfileGo, task.AuthLevelMerge, string(scheduler.PromotionExplicitAutoLocal),
	)
	now := time.Now().UTC()

	// Adiciona tarefa dependente bloqueada em intermediate_candidate_not_integrated (Cenário 14).
	depTask := task.Task{
		ID:                 "plan-253--st-2-followup",
		ProjectID:          proj.ID,
		Title:              "Followup",
		Objective:          "Check diff",
		Kind:               task.KindDeterministic,
		AuthLevel:          task.AuthLevelObserve,
		ToolID:             "git.diff.summary",
		Dependencies:       []string{taskID},
		State:              task.StateBlocked,
		OperationalOutcome: "intermediate_candidate_not_integrated",
		MaxAttempts:        1,
		Timeout:            30 * time.Second,
		EvidenceRefs:       []string{"plan_id:plan-253", "expected_baseline:" + res.Bundle.Manifest.BaseCommit},
	}
	_ = store.Create(ctx, depTask)

	makeGrant := func(id string, auth task.AuthLevel, pol scheduler.PromotionPolicy, exp time.Time, revoked bool) scheduler.OperationalGrant {
		g := scheduler.OperationalGrant{
			ID: id, ProjectID: proj.ID, AuthorizedBy: "vini", MaxAuthLevel: auth,
			AllowedScopes: []string{"norm.go"}, AuthorizedProviders: []string{"antigravity-cli"},
			AuthorizedModels: []string{"gemini-4-carbon-high"}, SelectionPolicy: selector.ProfileBalanced,
			AllowedTaskKinds: []task.Kind{task.KindAgent}, ExpiresAt: exp,
			MaxRealAICalls: 1, MaxTasks: 2, MaxDuration: 2 * time.Hour, MaxContextBytes: 128 * 1024,
			FinancialMode: provider.FinancialModeSubscription, PaidFallbackAllowed: false,
			ContractualCompatibilityOK: true, PromotionPolicy: pol, CreatedAt: now, Revoked: revoked,
		}
		g.GrantHash = scheduler.ComputeGrantHash(g)
		_ = store.SaveGrant(ctx, g)
		return g
	}

	claimed, _ := store.Get(ctx, taskID)

	// 10. N2 impedido de promover automaticamente
	gN2 := makeGrant("g-n2", task.AuthLevelDevLocal, scheduler.PromotionHumanApprovalRequired, now.Add(time.Hour), false)
	if _, attempted, _ := tryAutoPromoteN4(ctx, store, appPaths, proj, &claimed, gN2.ID, validator.ProfileGo, res, now); attempted {
		t.Fatalf("N2 grant must NOT attempt auto-promotion")
	}

	// 9. Concessão revogada ou expirada antes da promoção -> bloqueada!
	gRevoked := makeGrant("g-rev", task.AuthLevelMerge, scheduler.PromotionExplicitAutoLocal, now.Add(time.Hour), true)
	if _, attempted, err := tryAutoPromoteN4(ctx, store, appPaths, proj, &claimed, gRevoked.ID, validator.ProfileGo, res, now); !attempted || err == nil {
		t.Fatalf("revoked N4 grant must block auto-promotion, attempted=%t err=%v", attempted, err)
	}
	gExpired := makeGrant("g-exp", task.AuthLevelMerge, scheduler.PromotionExplicitAutoLocal, now.Add(-time.Minute), false)
	if _, attempted, err := tryAutoPromoteN4(ctx, store, appPaths, proj, &claimed, gExpired.ID, validator.ProfileGo, res, now); !attempted || err == nil {
		t.Fatalf("expired N4 grant must block auto-promotion, attempted=%t err=%v", attempted, err)
	}

	// 11. Validação rejeitada impedindo promoção
	rejRes := res
	rejRes.Report.Comparison.Verdict = validator.VerdictRejected
	gN4 := makeGrant("g-n4-ok", task.AuthLevelMerge, scheduler.PromotionExplicitAutoLocal, now.Add(time.Hour), false)
	if _, attempted, _ := tryAutoPromoteN4(ctx, store, appPaths, proj, &claimed, gN4.ID, validator.ProfileGo, rejRes, now); attempted {
		t.Fatalf("rejected verdict must NOT attempt auto-promotion")
	}

	// 12. Resultado simulado impedindo promoção real
	simRes := res
	simRes.Bundle.Manifest.Simulated = true
	if _, attempted, _ := tryAutoPromoteN4(ctx, store, appPaths, proj, &claimed, gN4.ID, validator.ProfileGo, simRes, now); attempted {
		t.Fatalf("simulated manifest must NOT attempt auto-promotion")
	}

	// 8. Promoção automática N4 válida -> commit com proveniência da concessão + linhagem + desbloqueio!
	promoRes, attempted, err := tryAutoPromoteN4(ctx, store, appPaths, proj, &claimed, gN4.ID, validator.ProfileGo, res, now)
	if !attempted || err != nil || promoRes.ResultCommit == "" {
		t.Fatalf("valid N4 auto-promotion failed: attempted=%t err=%v res=%+v", attempted, err, promoRes)
	}
	if promoRes.Approval.ApprovedBy != "operational_grant:"+gN4.ID {
		t.Fatalf("N4 auto-promotion must not fabricate human approver; got %q", promoRes.Approval.ApprovedBy)
	}

	// 14. Sincronização atualiza expected_baseline e desbloqueia dependente!
	unblocked, err := store.AdvancePlanBaselineAfterIntegration(ctx, "plan-253", taskID, res.Bundle.Manifest.BaseCommit, promoRes.ResultCommit, promoRes.Approval.ApprovedBy, now)
	if err != nil || len(unblocked) != 1 || unblocked[0] != depTask.ID {
		t.Fatalf("expected dependent %s unblocked, got %v err=%v", depTask.ID, unblocked, err)
	}
	depAfter, _ := store.Get(ctx, depTask.ID)
	if depAfter.State != task.StateReady || extractEvidenceRefValue(depAfter.EvidenceRefs, "expected_baseline:") != promoRes.ResultCommit {
		t.Fatalf("dependent not updated properly: state=%s refs=%v", depAfter.State, depAfter.EvidenceRefs)
	}

	// 13. Baseline divergente impedindo nova promoção (HEAD já avançou para promoRes.ResultCommit != BaseCommit)
	if _, attempted2, err2 := tryAutoPromoteN4(ctx, store, appPaths, proj, &claimed, gN4.ID, validator.ProfileGo, res, now); !attempted2 || err2 == nil {
		t.Fatalf("divergent baseline must block promotion, attempted=%t err=%v", attempted2, err2)
	}
	_ = repo
}

func TestPhase253_UnattendedModeEnforcesGrantWindow(t *testing.T) {
	promptBody := "[TRUSTED] Go task\n"
	ctx, store, appPaths, supRoot, proj, claimed, ctxBundle, opts := setupPhase2521Env(
		t, "task-unattended-win", promptBody, []string{"planned_category:T1", "timeout_source:plan_override"}, 2,
	)
	// Fixa relógio às 14:00 UTC (11:00 America/Sao_Paulo), enquanto o scheduler permite 00:00-23:59
	// MAS a concessão restringe a janela para 23:00-07:00 America/Sao_Paulo!
	fixedNow := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	opts.Now = fixedNow
	opts.DryRun = true
	opts.ExecutionMode = "unattended"
	opts.BackendOverride = &fakePhase2521Backend{agyVersion: "1.5.23"}

	g, _, _ := store.GetGrant(ctx, opts.GrantID)
	g.WindowStart = "23:00"
	g.WindowEnd = "07:00"
	g.Timezone = "America/Sao_Paulo"
	g.ExpiresAt = fixedNow.Add(24 * time.Hour)
	g.GrantHash = scheduler.ComputeGrantHash(g)
	_ = store.SaveGrant(ctx, g)

	// 16. Modo unattended DEVE bloquear quando a janela da concessão está fechada!
	pre, _, _, _, _, _ := prepareRealQueueExecution(ctx, store, appPaths, supRoot, proj, &claimed, validator.ProfileDocumentation, ctxBundle, "gemini-4-carbon-high", opts)
	if !strings.Contains(strings.Join(pre.BlockingReasons, ";"), "janela da concessão") {
		t.Fatalf("expected unattended mode to enforce grant window, got blocking=%v", pre.BlockingReasons)
	}
	if pre.ReadyForExecution {
		t.Fatalf("expected ReadyForExecution=false when grant window is closed in unattended mode")
	}
	_ = tools.DefaultContextBudget()
}
