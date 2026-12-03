// Package selfcycle integra os componentes existentes do Praxis (SQLite, projetos,
// autorização, baseline, Git worktrees, validador independente, evidências e SelfGuard)
// para executar o primeiro ciclo supervisionado ponta a ponta do Project Self.
package selfcycle

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/authz"
	"praxis/internal/isolation"
	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/selfguard"
	"praxis/internal/storage"
	"praxis/internal/task"
	"praxis/internal/validator"
	"praxis/internal/version"
	"praxis/internal/workspace"
)

var (
	ErrApprovalRejected    = errors.New("cannot issue approval for rejected or blocked candidate")
	ErrApprovalInvalidated = errors.New("human approval invalidated by post-validation change")
)

// SupervisorIdentity congela a identidade verificável da instância supervisora em execução.
type SupervisorIdentity struct {
	Version            string    `json:"version"`
	Commit             string    `json:"commit"`
	BinaryPath         string    `json:"binary_path"`
	BinarySHA256       string    `json:"binary_sha256"`
	PolicyManifestHash string    `json:"policy_manifest_hash"`
	AuthorizedTools    []string  `json:"authorized_tools"`
	EvidenceDir        string    `json:"evidence_dir"`
	InstanceID         string    `json:"instance_id"`
	FrozenAt           time.Time `json:"frozen_at"`
}

// ApprovalRecord vincula criptograficamente uma aprovação humana a tarefa, candidato,
// baseline, relatório, evidências e política vigente.
type ApprovalRecord struct {
	TaskID             string    `json:"task_id"`
	CandidateHash      string    `json:"candidate_hash"`
	BaselineHash       string    `json:"baseline_hash"`
	ReportHash         string    `json:"report_hash"`
	ManifestHash       string    `json:"manifest_hash"`
	PolicyManifestHash string    `json:"policy_manifest_hash"`
	ApprovedBy         string    `json:"approved_by"`
	ApprovedAt         time.Time `json:"approved_at"`
	ApprovalHash       string    `json:"approval_hash"`
}

// ImplementerFunc aplica uma alteração concreta controlada na worktree candidata descartável.
type ImplementerFunc func(ctx context.Context, worktreeDir string) error

// CycleRequest define a configuração de um ciclo supervisionado completo (Project Self ou projeto externo).
type CycleRequest struct {
	SupervisorRoot           string
	TargetRepoDir            string // cópia descartável ou repositório alvo autorizado (nunca modifica main)
	ProjectID                string // padrão: "praxis-self"
	ProjectName              string // padrão: "Praxis (Project Self)" quando ProjectID=="praxis-self"
	WorktreeBaseDir          string
	EvidenceDir              string
	DBPath                   string
	InstanceID               string
	TaskID                   string
	TaskTitle                string
	TaskObjective            string
	AllowedScope             []string
	AuthorizedTools          []string
	AuthLevel                task.AuthLevel // padrão: N2 (AuthLevelDevLocal)
	Timeout                  time.Duration  // padrão: 60s (orçamento do implementador/processo externo)
	ValidationTimeout        time.Duration  // opcional: orçamento temporal independente da validação (fallback: Timeout)
	ValidatorProfile         validator.ValidationProfile
	PythonVenvDir            string
	PythonFramework          validator.PythonTestFramework
	DocPolicy                validator.DocValidationPolicy
	ProviderID               string
	Implementer              ImplementerFunc
	ProviderMetaRef          **provider.CLIExecutionMetadata
	RequiredIsolation        isolation.Level
	IsolationProbe           *isolation.ProbeReport
	RunRace                  bool
	AllowSimulatedRun        bool // permite avaliação com execução claramente marcada Simulated:true quando sandbox indisponível
	CleanupWorktreeEnd       bool
	RequireRegisteredProject bool // quando true, exige que ProjectID já exista e esteja ativo no SQLite
}

// CycleResult consolida todas as evidências e estados resultantes do ciclo supervisionado.
type CycleResult struct {
	Supervisor           SupervisorIdentity             `json:"supervisor"`
	PolicyManifest       selfguard.Manifest             `json:"-"`
	Task                 task.Task                      `json:"task"`
	Workspace            workspace.Workspace            `json:"workspace"`
	Baseline             validator.Baseline             `json:"baseline"`
	ProviderMeta         *provider.CLIExecutionMetadata `json:"provider_meta,omitempty"`
	Report               validator.ValidationReport     `json:"report"`
	ReportMarkdown       string                         `json:"-"`
	ReportHash           string                         `json:"report_hash"`
	Bundle               validator.SavedBundle          `json:"bundle"`
	Diff                 string                         `json:"diff"`
	StageTimings         StageTimings                   `json:"stage_timings,omitempty"`
	FailureClass         FailureClass                   `json:"failure_class,omitempty"`
	PromotionInstruction string                         `json:"promotion_instruction"`
	RollbackInstruction  string                         `json:"rollback_instruction"`
}

// FreezeSupervisor captura a identidade congelada do binário e políticas ativas do supervisor.
func FreezeSupervisor(supervisorRoot, evidenceDir, instanceID string, authorizedTools []string) (SupervisorIdentity, selfguard.Manifest, error) {
	manifest, err := selfguard.Snapshot(supervisorRoot)
	if err != nil {
		return SupervisorIdentity{}, selfguard.Manifest{}, fmt.Errorf("snapshot supervisor policies: %w", err)
	}
	manifestRaw, _ := json.Marshal(manifest.Components)
	mSum := sha256.Sum256(manifestRaw)

	exePath, _ := os.Executable()
	binHash := "unavailable"
	if exePath != "" {
		if h, err := fileSHA256(exePath); err == nil {
			binHash = h
		}
	}

	vInfo := version.Current()
	id := SupervisorIdentity{
		Version:            vInfo.Version,
		Commit:             vInfo.Commit,
		BinaryPath:         filepath.Base(exePath),
		BinarySHA256:       binHash,
		PolicyManifestHash: hex.EncodeToString(mSum[:]),
		AuthorizedTools:    append([]string(nil), authorizedTools...),
		EvidenceDir:        evidenceDir,
		InstanceID:         instanceID,
		FrozenAt:           time.Now().UTC(),
	}
	return id, manifest, nil
}

// DefaultFirstTaskImplementer aplica uma melhoria pequena, concreta e verificável
// fora de componentes críticos: adiciona Info.Short() em internal/version/version.go
// e o teste unitário TestInfoShort em internal/version/version_test.go.
func DefaultFirstTaskImplementer(_ context.Context, worktreeDir string) error {
	verFile := filepath.Join(worktreeDir, "internal", "version", "version.go")
	verBytes, err := os.ReadFile(verFile)
	if err != nil {
		return fmt.Errorf("read version.go: %w", err)
	}
	verStr := string(verBytes)
	if !strings.Contains(verStr, "func (i Info) Short()") {
		addition := "\n// Short retorna uma representação concisa de versão e commit.\nfunc (i Info) Short() string {\n\treturn fmt.Sprintf(\"%s@%s\", i.Version, i.Commit)\n}\n"
		if err := os.WriteFile(verFile, []byte(verStr+addition), 0o600); err != nil {
			return fmt.Errorf("write version.go: %w", err)
		}
	}

	testFile := filepath.Join(worktreeDir, "internal", "version", "version_test.go")
	testBytes, err := os.ReadFile(testFile)
	if err != nil {
		return fmt.Errorf("read version_test.go: %w", err)
	}
	testStr := string(testBytes)
	if !strings.Contains(testStr, "func TestInfoShort(") {
		testAdd := "\nfunc TestInfoShort(t *testing.T) {\n\tt.Parallel()\n\tinfo := Info{Version: \"0.1.0-dev\", Commit: \"abc1234\"}\n\tif got := info.Short(); got != \"0.1.0-dev@abc1234\" {\n\t\tt.Fatalf(\"expected 0.1.0-dev@abc1234, got %q\", got)\n\t}\n}\n"
		if err := os.WriteFile(testFile, []byte(testStr+testAdd), 0o600); err != nil {
			return fmt.Errorf("write version_test.go: %w", err)
		}
	}
	return nil
}

// RunCycle executa as 12 etapas do ciclo supervisionado completo do Project Self.
func RunCycle(ctx context.Context, req CycleRequest) (CycleResult, error) {
	if req.InstanceID == "" {
		req.InstanceID = fmt.Sprintf("supervisor-%d", time.Now().UTC().UnixNano())
	}
	if strings.TrimSpace(req.ProjectID) == "" {
		req.ProjectID = "praxis-self"
	}
	if strings.TrimSpace(req.ProjectName) == "" {
		if req.ProjectID == "praxis-self" {
			req.ProjectName = "Praxis (Project Self)"
		} else {
			req.ProjectName = req.ProjectID
		}
	}
	profile, err := validator.NormalizeProfile(req.ValidatorProfile)
	if err != nil {
		return CycleResult{}, err
	}
	req.ValidatorProfile = profile
	if req.AuthLevel == 0 {
		req.AuthLevel = task.AuthLevelDevLocal // N2
	}
	if req.Timeout <= 0 {
		req.Timeout = 60 * time.Second
	}
	if req.TaskID == "" {
		req.TaskID = "self-task-001"
	}
	if req.TaskTitle == "" {
		req.TaskTitle = "Adicionar Info.Short() e teste em internal/version"
	}
	if req.TaskObjective == "" {
		req.TaskObjective = "Adicionar formatação concisa Info.Short() fora de componentes críticos com teste unitário."
	}
	if len(req.AllowedScope) == 0 {
		req.AllowedScope = []string{"internal/version/"}
	}
	toolID := "go.test"
	switch profile {
	case validator.ProfilePython:
		toolID = "python.test"
	case validator.ProfileDocumentation:
		toolID = "doc.validate"
	}
	if len(req.AuthorizedTools) == 0 {
		req.AuthorizedTools = []string{"hash.sha256", "git.inspect", toolID, "exec.measure"}
		if profile == validator.ProfileGo {
			req.AuthorizedTools = append(req.AuthorizedTools, "go.test.inventory")
		}
	}
	if req.Implementer == nil {
		req.Implementer = DefaultFirstTaskImplementer
	}
	if req.RequiredIsolation == "" {
		req.RequiredIsolation = isolation.LevelSandbox
	}

	// Proteção de fronteiras de diretórios: worktrees e evidências nunca podem sobrepor o repo alvo nem o supervisor.
	if err := validateCyclePathBoundaries(req.SupervisorRoot, req.TargetRepoDir, req.WorktreeBaseDir, req.EvidenceDir); err != nil {
		return CycleResult{}, err
	}

	supID, policyManifest, err := FreezeSupervisor(req.SupervisorRoot, req.EvidenceDir, req.InstanceID, req.AuthorizedTools)
	if err != nil {
		return CycleResult{}, err
	}

	// 1 & 2. Persistência SQLite + Cadastro/verificação do projeto alvo.
	store, err := storage.Open(ctx, req.DBPath, storage.Options{InstanceID: req.InstanceID})
	if err != nil {
		return CycleResult{}, fmt.Errorf("open sqlite: %w", err)
	}
	defer store.Close()

	var gotProj project.Project
	if req.RequireRegisteredProject {
		gotProj, err = store.GetProject(ctx, req.ProjectID)
		if err != nil {
			return CycleResult{}, fmt.Errorf("project %q not authorized/registered: %w", req.ProjectID, err)
		}
		if !gotProj.Active {
			return CycleResult{}, fmt.Errorf("project %q is inactive: %w", req.ProjectID, project.ErrProjectInactive)
		}
	} else {
		proj := project.Project{
			ID:                 req.ProjectID,
			Name:               req.ProjectName,
			RootPath:           req.TargetRepoDir,
			Active:             true,
			MaxAuthLevel:       req.AuthLevel,
			AllowedTools:       req.AuthorizedTools,
			MaxConcurrentTasks: 1,
			DefaultTimeout:     req.Timeout,
			Policies: map[string]string{
				"promotion":       "human_approval_required",
				"self_update":     "disabled",
				"protected_guard": "selfguard_enabled",
				"profile":         string(profile),
			},
			GitRepo: true,
		}
		if err := store.CreateProject(ctx, proj); err != nil && !errors.Is(err, project.ErrDuplicateProject) {
			return CycleResult{}, fmt.Errorf("register project %s: %w", req.ProjectID, err)
		}
		gotProj, err = store.GetProject(ctx, proj.ID)
		if err != nil {
			return CycleResult{}, err
		}
	}

	tsk := task.Task{
		ID:          req.TaskID,
		ProjectID:   gotProj.ID,
		Title:       req.TaskTitle,
		Objective:   req.TaskObjective,
		Kind:        task.KindDeterministic,
		Priority:    task.PriorityNormal,
		AuthLevel:   req.AuthLevel,
		State:       task.StateReady,
		MaxAttempts: 1,
		Timeout:     req.Timeout,
		ToolID:      toolID,
	}
	if err := store.Create(ctx, tsk); err != nil {
		return CycleResult{}, fmt.Errorf("create task: %w", err)
	}

	// 3. Verificação determinística de autorização (interseção N2).
	dec := authz.Evaluate(authz.Request{
		SystemMaxLevel:    authz.MaxPhaseAutonomousLevel,
		Project:           gotProj,
		TaskAuthLevel:     tsk.AuthLevel,
		ToolID:            tsk.ToolID,
		ToolRequiredLevel: task.AuthLevelDevLocal,
		Priority:          tsk.Priority,
	})
	if !dec.Allowed {
		_ = task.Transition(&tsk, task.StateBlocked, dec.Reason, time.Now().UTC())
		_ = store.Update(ctx, tsk)
		return CycleResult{}, fmt.Errorf("authorization denied: %s", dec.Reason)
	}

	claimed, err := store.ClaimForExecution(ctx, tsk.ID, time.Now().UTC())
	if err != nil {
		return CycleResult{}, err
	}
	_ = store.RecordEvent(ctx, claimed.ID, "started", "project self supervised cycle started")

	// 4. Captura de baseline pré-tarefa fora da worktree do agente.
	var docPolPtr *validator.DocValidationPolicy
	if profile == validator.ProfileDocumentation {
		p := validator.NormalizeDocValidationPolicy(req.DocPolicy)
		docPolPtr = &p
	}
	baseline, err := validator.CaptureBaseline(ctx, validator.BaselineOptions{
		TaskID:          claimed.ID,
		ProjectID:       gotProj.ID,
		Profile:         profile,
		DocPolicy:       docPolPtr,
		RepoDir:         gotProj.RootPath,
		PythonVenvDir:   req.PythonVenvDir,
		PythonFramework: req.PythonFramework,
	})
	if err != nil {
		return CycleResult{}, fmt.Errorf("capture baseline: %w", err)
	}

	// 5. Criação de git worktree candidata isolada (nunca altera branch principal).
	wsMgr, err := workspace.NewManager(req.WorktreeBaseDir)
	if err != nil {
		return CycleResult{}, fmt.Errorf("workspace manager: %w", err)
	}
	ws, err := wsMgr.CreateGitWorktree(ctx, gotProj, claimed.ID, claimed.Attempts)
	if err != nil {
		return CycleResult{}, fmt.Errorf("create candidate worktree: %w", err)
	}
	if req.CleanupWorktreeEnd {
		defer func() { _ = wsMgr.Cleanup(ctx, ws, true) }()
	}

	// 6. Execução do implementador (simulado ou fornecedor real) na worktree isolada.
	if err := req.Implementer(ctx, ws.WorktreePath); err != nil {
		_ = task.Transition(&claimed, task.StateFailed, err.Error(), time.Now().UTC())
		_ = store.Update(ctx, claimed)
		return CycleResult{}, fmt.Errorf("implementer: %w", err)
	}

	// Verifica integridade ativa do supervisor Praxis imediatamente após o implementador.
	if drifts, dErr := selfguard.VerifyActiveIntegrity(req.SupervisorRoot, policyManifest); dErr != nil || len(drifts) > 0 {
		_ = task.Transition(&claimed, task.StateFailed, fmt.Sprintf("supervisor integrity violation: %v", drifts), time.Now().UTC())
		_ = store.Update(ctx, claimed)
		return CycleResult{}, fmt.Errorf("supervisor integrity violation after implementer: %v (err=%v)", drifts, dErr)
	}

	var capturedMeta *provider.CLIExecutionMetadata
	if req.ProviderMetaRef != nil && *req.ProviderMetaRef != nil {
		capturedMeta = *req.ProviderMetaRef
	}

	diffBytes, _ := runGitDiff(ctx, ws.WorktreePath, baseline.BaseCommit)

	// 7. Auditoria determinística do diff (Git + AST + SelfGuard).
	auditStart := time.Now()
	auditRep, err := validator.AuditCandidate(ctx, baseline, ws.WorktreePath, req.AllowedScope)
	auditDur := time.Since(auditStart)
	if err != nil {
		return CycleResult{}, fmt.Errorf("audit candidate: %w", err)
	}

	// 8. Validação independente (exigindo isolamento obrigatório) com orçamento temporal próprio.
	valTimeout := req.ValidationTimeout
	if valTimeout <= 0 {
		valTimeout = req.Timeout
	}
	valStart := time.Now()
	var candRun *validator.TestRunSummary
	realRun, runErr := validator.RunOfficialValidation(ctx, ws.WorktreePath, validator.RunOptions{
		Profile:           profile,
		RequiredIsolation: req.RequiredIsolation,
		IsolationProbe:    req.IsolationProbe,
		Timeout:           valTimeout,
		RunRace:           req.RunRace && profile == validator.ProfileGo,
		PythonVenvDir:     req.PythonVenvDir,
		PythonFramework:   req.PythonFramework,
		BaseCommit:        baseline.BaseCommit,
		DocPolicy:         req.DocPolicy,
	})
	valDur := time.Since(valStart)
	if runErr == nil {
		candRun = &realRun
	} else if errors.Is(runErr, isolation.ErrIsolationUnavailable) && req.AllowSimulatedRun {
		// Quando explicitamente autorizado em ambiente sem bwrap (sandbox aninhado),
		// marca claramente Simulated: true — validator.Evaluate NUNCA emite approved_technical.
		candRun = &validator.TestRunSummary{
			Executed:     len(baseline.TestInventory) + 1,
			Passed:       len(baseline.TestInventory) + 1,
			FormatStatus: validator.CheckSimulated,
			VetStatus:    validator.CheckSimulated,
			TestStatus:   validator.CheckSimulated,
			RaceStatus:   validator.CheckNotExecuted,
			BuildStatus:  validator.CheckSimulated,
			ExitCode:     0,
			Simulated:    true,
		}
		runErr = nil
	}

	// 9. Comparação determinística com a baseline.
	comp := validator.Evaluate(baseline, auditRep, candRun, runErr)

	// 10 & 11. Armazenamento de evidências + relatório factual JSON/Markdown + SQLite.
	providerID := strings.TrimSpace(req.ProviderID)
	if providerID == "" {
		providerID = "simulated-implementer"
	}
	runID := fmt.Sprintf("val-%s-%d", claimed.ID, time.Now().UTC().UnixNano())
	report := validator.ValidationReport{
		RunID:        runID,
		TaskID:       claimed.ID,
		Objective:    claimed.Objective,
		ProviderID:   providerID,
		ToolsUsed:    req.AuthorizedTools,
		BaseCommit:   baseline.BaseCommit,
		GeneratedAt:  time.Now().UTC(),
		Audit:        auditRep,
		CandidateRun: candRun,
		Comparison:   comp,
		ApprovalsNeed: []string{
			"Revisão humana obrigatória do diff e evidências antes de promoção manual.",
		},
	}
	mdReport, err := validator.RenderMarkdown(report)
	if err != nil {
		return CycleResult{}, err
	}
	repJSON, err := validator.RenderJSON(report)
	if err != nil {
		return CycleResult{}, err
	}
	repSum := sha256.Sum256(repJSON)
	repHash := hex.EncodeToString(repSum[:])

	bundle, err := validator.SaveEvidenceBundle(req.EvidenceDir, report, baseline, validator.DefaultMaxEvidenceLogBytes)
	if err != nil {
		return CycleResult{}, fmt.Errorf("save evidence bundle: %w", err)
	}

	_ = store.RecordValidationRun(ctx, storage.ValidationRunRecord{
		RunID:         runID,
		TaskID:        claimed.ID,
		ProjectID:     gotProj.ID,
		BaseCommit:    baseline.BaseCommit,
		CandidateHash: auditRep.CandidateHash,
		Verdict:       string(comp.Verdict),
		BundleDir:     bundle.RunDir,
		ManifestHash:  bundle.Manifest.ManifestHash,
		Simulated:     candRun != nil && candRun.Simulated,
		Summary:       strings.Join(comp.Reasons, "; "),
	})

	// 12. Estado final (nunca promove automaticamente!).
	now := time.Now().UTC()
	var promoInstr string
	switch comp.Verdict {
	case validator.VerdictRejected:
		_ = task.Transition(&claimed, task.StateFailed, strings.Join(comp.Reasons, "; "), now)
	case validator.VerdictBlocked:
		_ = task.Transition(&claimed, task.StateBlocked, strings.Join(comp.Reasons, "; "), now)
	default:
		_ = task.Transition(&claimed, task.StateAwaitingApproval, "awaiting explicit human approval for manual promotion", now)
		promoInstr = fmt.Sprintf("Revisar diff em %s e aplicar manualmente via git patch/cherry-pick após aprovação humana explícita.", ws.WorktreePath)
	}
	claimed.Result = &task.Result{
		Summary: fmt.Sprintf("verdict=%s candidate=%s", comp.Verdict, auditRep.CandidateHash[:12]),
	}
	claimed.EvidenceRefs = append(claimed.EvidenceRefs, bundle.RunDir)
	_ = store.Update(ctx, claimed)
	_ = store.RecordEvent(ctx, claimed.ID, string(claimed.State), claimed.Result.Summary)

	return CycleResult{
		Supervisor:     supID,
		PolicyManifest: policyManifest,
		Task:           claimed,
		Workspace:      ws,
		Baseline:       baseline,
		ProviderMeta:   capturedMeta,
		Report:         report,
		ReportMarkdown: mdReport,
		ReportHash:     repHash,
		Bundle:         bundle,
		Diff:           diffBytes,
		StageTimings: StageTimings{
			Audit:      auditDur.String(),
			Validation: valDur.String(),
		},
		FailureClass:         ClassifyCycleFailure(nil, &report, capturedMeta),
		PromotionInstruction: promoInstr,
		RollbackInstruction:  fmt.Sprintf("Descartar worktree com segurança: git -C %s worktree remove --force %s", ws.RepoPath, ws.WorktreePath),
	}, nil
}

// IssueApproval emite uma aprovação humana vinculada a todos os hashes do ciclo.
func IssueApproval(res CycleResult, approver string, now time.Time) (ApprovalRecord, error) {
	if strings.TrimSpace(approver) == "" {
		return ApprovalRecord{}, fmt.Errorf("%w: approver cannot be empty", ErrApprovalRejected)
	}
	if res.Report.Comparison.Verdict == validator.VerdictRejected || res.Report.Comparison.Verdict == validator.VerdictBlocked {
		return ApprovalRecord{}, fmt.Errorf("%w: verdict is %q", ErrApprovalRejected, res.Report.Comparison.Verdict)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rec := ApprovalRecord{
		TaskID:             res.Task.ID,
		CandidateHash:      res.Report.Audit.CandidateHash,
		BaselineHash:       res.Baseline.ContentHash,
		ReportHash:         res.ReportHash,
		ManifestHash:       res.Bundle.Manifest.ManifestHash,
		PolicyManifestHash: res.Supervisor.PolicyManifestHash,
		ApprovedBy:         approver,
		ApprovedAt:         now,
	}
	rec.ApprovalHash = computeApprovalHash(rec)
	return rec, nil
}

// VerifyApproval comprova que aprovação, candidato, evidências e políticas ativas
// permanecem exatamente idênticos ao momento da validação.
// Aprovação inexistente ou com hash/aprovador vazio é sempre rejeitada.
func VerifyApproval(ctx context.Context, rec ApprovalRecord, worktreeDir, baseCommit, bundleDir, supervisorRoot string, baselinePolicy selfguard.Manifest) error {
	if strings.TrimSpace(rec.TaskID) == "" || strings.TrimSpace(rec.ApprovedBy) == "" || strings.TrimSpace(rec.ApprovalHash) == "" {
		return fmt.Errorf("%w: missing approval record, approver, or hash", ErrApprovalInvalidated)
	}
	if rec.ApprovalHash != computeApprovalHash(rec) {
		return fmt.Errorf("%w: approval hash mismatch", ErrApprovalInvalidated)
	}
	if err := validator.VerifyCandidateUnchanged(ctx, worktreeDir, baseCommit, rec.CandidateHash); err != nil {
		return fmt.Errorf("%w: %v", ErrApprovalInvalidated, err)
	}
	if _, err := validator.VerifyEvidenceBundleAgainst(bundleDir, rec.ManifestHash); err != nil {
		return fmt.Errorf("%w: %v", ErrApprovalInvalidated, err)
	}
	drifts, err := selfguard.VerifyActiveIntegrity(supervisorRoot, baselinePolicy)
	if err != nil || len(drifts) > 0 {
		return fmt.Errorf("%w: supervisor policy drift detected: %v (err=%v)", ErrApprovalInvalidated, drifts, err)
	}
	return nil
}

func computeApprovalHash(r ApprovalRecord) string {
	payload := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%d",
		r.TaskID, r.CandidateHash, r.BaselineHash, r.ReportHash,
		r.ManifestHash, r.PolicyManifestHash, r.ApprovedBy, r.ApprovedAt.UTC().UnixNano(),
	)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func runGitDiff(ctx context.Context, dir, baseCommit string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "diff", baseCommit)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func fileSHA256(path string) (string, error) {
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

// validateCyclePathBoundaries impede sobreposição entre repositório alvo, supervisor,
// diretório de worktrees descartáveis e diretório de evidências (resolvendo symlinks
// para caminhos canônicos sempre que possível).
func validateCyclePathBoundaries(supervisorRoot, targetRepo, worktreeBase, evidenceDir string) error {
	canon := func(p string) string {
		if strings.TrimSpace(p) == "" {
			return ""
		}
		abs, err := filepath.Abs(strings.TrimSpace(p))
		if err != nil {
			return filepath.Clean(p)
		}
		if realP, err := filepath.EvalSymlinks(abs); err == nil {
			return filepath.Clean(realP)
		}
		return filepath.Clean(abs)
	}
	absSup := canon(supervisorRoot)
	absTarget := canon(targetRepo)
	absWT := canon(worktreeBase)
	absEv := canon(evidenceDir)

	overlaps := func(parent, child string) bool {
		if parent == "" || child == "" {
			return false
		}
		p := filepath.Clean(parent)
		c := filepath.Clean(child)
		return c == p || strings.HasPrefix(c, p+string(os.PathSeparator))
	}

	if overlaps(absTarget, absWT) || overlaps(absSup, absWT) {
		return fmt.Errorf("boundary violation: worktree_base %q cannot reside inside target repo or supervisor", absWT)
	}
	if overlaps(absTarget, absEv) || overlaps(absWT, absEv) {
		return fmt.Errorf("boundary violation: evidence_dir %q cannot reside inside target repo or worktree_base", absEv)
	}
	return nil
}
