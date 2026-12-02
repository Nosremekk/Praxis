package selfcycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/selfguard"
	"praxis/internal/validator"
)

var (
	// ErrRecoveryBlocked indica que a política de recuperação determinística bloqueou
	// o candidato fail-closed (integridade, escopo, elegibilidade ou ausência de autorização).
	ErrRecoveryBlocked = errors.New("deterministic candidate recovery blocked fail-closed")

	// ErrRecoveryPatchConflict indica que o diff recuperado não aplica sem conflitos
	// na baseline atual (sem merge automático nem resolução por IA).
	ErrRecoveryPatchConflict = errors.New("recovered diff cannot be applied cleanly to current baseline")
)

// RecoveryProvenance preserva integralmente a rastreabilidade entre o candidato original
// produzido por um agente real e a nova tentativa de revalidação determinística (zero inferência).
type RecoveryProvenance struct {
	ImplementationOrigin     string                      `json:"implementation_origin"`
	OriginalProjectID        string                      `json:"original_project_id,omitempty"`
	OriginalProfile          validator.ValidationProfile `json:"original_profile,omitempty"`
	OriginalProviderID       string                      `json:"original_provider_id"`
	OriginalRequestedModel   string                      `json:"original_requested_model"`
	OriginalObservedModel    string                      `json:"original_observed_model"`
	OriginalTaskID           string                      `json:"original_task_id"`
	OriginalAttempt          string                      `json:"original_attempt"`
	OriginalBaselineCommit   string                      `json:"original_baseline_commit"`
	RevalidationBaseline     string                      `json:"revalidation_baseline"`
	OriginalManifestHash     string                      `json:"original_manifest_hash"`
	OriginalEvidenceDir      string                      `json:"original_evidence_dir"`
	OriginalVerdict          string                      `json:"original_verdict"`
	OriginalFailureClass     FailureClass                `json:"original_failure_class"`
	RecoveredDiffSHA256      string                      `json:"recovered_diff_sha256"`
	RecoveredFiles           []string                    `json:"recovered_files"`
	RevalidationTaskID       string                      `json:"revalidation_task_id"`
	RecoveryMode             string                      `json:"recovery_mode"`
	NewInferenceCalls        int                         `json:"new_inference_calls"`
	NewInferenceTokens       int                         `json:"new_inference_tokens"`
	Simulated                bool                        `json:"simulated"`
	HistoricalEvidenceIntact bool                        `json:"historical_evidence_intact"`
}

// RecoveryRequest define os parâmetros explícitos para inspecionar ou executar a
// recuperação determinística de um candidato existente sem invocar fornecedores de IA.
type RecoveryRequest struct {
	SupervisorRoot         string
	TargetRepoDir          string
	SourceEvidenceDir      string
	SourceWorktreeDir      string
	ExpectedManifestHash   string
	ExpectedDiffSHA256     string
	AllowedScope           []string
	ValidatorProfile       validator.ValidationProfile // se informado, deve coincidir com o perfil original
	PythonVenvDir          string
	PythonFramework        validator.PythonTestFramework
	OriginalRequestedModel string
	OriginalObservedModel  string
	WorktreeBaseDir        string
	EvidenceDir            string
	DBPath                 string
	RequiredIsolation      isolation.Level
	IsolationProbe         *isolation.ProbeReport
	RunRace                bool
	AllowSimulatedRun      bool
	CleanupWorktreeEnd     bool
	OwnerAuthorized        bool
}

// RecoveryPlan consolida o diagnóstico somente leitura da elegibilidade de recuperação.
type RecoveryPlan struct {
	Provenance          RecoveryProvenance `json:"provenance"`
	PatchAppliesCleanly bool               `json:"patch_applies_cleanly"`
	Eligible            bool               `json:"eligible"`
	BlockingReasons     []string           `json:"blocking_reasons,omitempty"`
	DiffBytes           []byte             `json:"-"`
	AllowedScope        []string           `json:"allowed_scope"`
}

// RecoveryResult consolida a proveniência e o resultado completo da nova validação independente.
type RecoveryResult struct {
	Plan  RecoveryPlan `json:"plan"`
	Cycle CycleResult  `json:"cycle"`
}

// InspectRecoveryCandidate realiza verificação integral somente leitura do candidato original:
// integridade do manifesto, política de elegibilidade, extração e hash SHA-256 do diff,
// aderência de escopo e aplicabilidade limpa (`git apply --check`) sobre a baseline atual.
// Jamais modifica o candidato original, as evidências originais ou o repositório alvo.
func InspectRecoveryCandidate(ctx context.Context, req RecoveryRequest) (RecoveryPlan, error) {
	plan := RecoveryPlan{
		Provenance: RecoveryProvenance{
			ImplementationOrigin:     "real_agent",
			OriginalObservedModel:    "unknown",
			OriginalEvidenceDir:      req.SourceEvidenceDir,
			RecoveryMode:             "deterministic",
			NewInferenceCalls:        0,
			NewInferenceTokens:       0,
			Simulated:                false,
			HistoricalEvidenceIntact: false,
		},
	}

	if strings.TrimSpace(req.OriginalRequestedModel) != "" {
		plan.Provenance.OriginalRequestedModel = strings.TrimSpace(req.OriginalRequestedModel)
	} else {
		plan.Provenance.OriginalRequestedModel = "unknown"
	}
	if strings.TrimSpace(req.OriginalObservedModel) != "" {
		plan.Provenance.OriginalObservedModel = strings.TrimSpace(req.OriginalObservedModel)
	}

	if strings.TrimSpace(req.SourceEvidenceDir) == "" || strings.TrimSpace(req.SourceWorktreeDir) == "" {
		plan.BlockingReasons = append(plan.BlockingReasons, "diretório de evidências e worktree de origem são obrigatórios")
		return plan, fmt.Errorf("%w: source evidence dir and worktree dir are required", ErrRecoveryBlocked)
	}

	// 1. Verifica integridade do manifesto original (exigindo correspondência se ExpectedManifestHash informado).
	var manifest validator.EvidenceManifest
	var err error
	if strings.TrimSpace(req.ExpectedManifestHash) != "" {
		manifest, err = validator.VerifyEvidenceBundleAgainst(req.SourceEvidenceDir, strings.TrimSpace(req.ExpectedManifestHash))
	} else {
		manifest, err = validator.VerifyEvidenceBundle(req.SourceEvidenceDir)
	}
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("falha de integridade do manifesto original: %v", err))
		return plan, fmt.Errorf("%w: %v", ErrRecoveryBlocked, err)
	}
	plan.Provenance.HistoricalEvidenceIntact = true
	plan.Provenance.OriginalManifestHash = manifest.ManifestHash
	plan.Provenance.OriginalTaskID = manifest.TaskID
	plan.Provenance.OriginalBaselineCommit = manifest.BaseCommit
	plan.Provenance.OriginalVerdict = string(manifest.Verdict)
	plan.Provenance.OriginalAttempt = filepath.Base(filepath.Clean(req.SourceWorktreeDir))
	plan.Provenance.RevalidationTaskID = manifest.TaskID + "-reval"

	// 2. Carrega report.json original para aplicar a política determinística de recuperação.
	rawRep, err := os.ReadFile(filepath.Join(req.SourceEvidenceDir, "report.json"))
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("report.json original inacessível: %v", err))
		return plan, fmt.Errorf("%w: read original report.json: %v", ErrRecoveryBlocked, err)
	}
	var origReport validator.ValidationReport
	if err := json.Unmarshal(rawRep, &origReport); err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("report.json original inválido: %v", err))
		return plan, fmt.Errorf("%w: parse original report.json: %v", ErrRecoveryBlocked, err)
	}

	plan.Provenance.OriginalProviderID = origReport.ProviderID
	origClass := ClassifyCycleFailure(nil, &origReport, nil)
	plan.Provenance.OriginalFailureClass = origClass

	// Preserva identidade do projeto e perfil de validação a partir da baseline/manifesto originais.
	origProfile := manifest.Profile
	if rawBase, bErr := os.ReadFile(filepath.Join(req.SourceEvidenceDir, "baseline.json")); bErr == nil {
		var origBase validator.Baseline
		if json.Unmarshal(rawBase, &origBase) == nil {
			if origBase.ProjectID != "" {
				plan.Provenance.OriginalProjectID = origBase.ProjectID
			}
			if origProfile == "" && origBase.Profile != "" {
				origProfile = origBase.Profile
			}
		}
	}
	if origProfile == "" {
		origProfile = validator.ProfileGo
	}
	plan.Provenance.OriginalProfile = origProfile
	if req.ValidatorProfile != "" {
		reqProf, pErr := validator.NormalizeProfile(req.ValidatorProfile)
		if pErr != nil {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("perfil de validação inválido: %v", pErr))
		} else if reqProf != origProfile {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("perfil de validação incompatível: candidato original usou %q, mas foi solicitado %q", origProfile, reqProf))
		}
	}

	// Política de recuperação: bloqueia escopo violado, arquivos protegidos, adulteração de testes,
	// evidências inconsistentes e falhas de implementação/autorização.
	if len(origReport.Comparison.ProtectedFilesTouched) > 0 {
		plan.BlockingReasons = append(plan.BlockingReasons, "candidato original tocou arquivos protegidos do supervisor")
	}
	if len(origReport.Comparison.ScopeViolations) > 0 {
		plan.BlockingReasons = append(plan.BlockingReasons, "candidato original apresentou violação de escopo")
	}
	if len(origReport.Audit.Findings) > 0 {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("candidato original possui %d violações/findings de auditoria", len(origReport.Audit.Findings)))
	}
	if len(origReport.Comparison.RemovedTests) > 0 || len(origReport.Comparison.SkippedTests) > 0 || origReport.Comparison.TestCountDropped {
		plan.BlockingReasons = append(plan.BlockingReasons, "candidato original apresenta indícios de remoção, skip ou redução de testes")
	}
	if origReport.Comparison.MissingEvidence {
		plan.BlockingReasons = append(plan.BlockingReasons, "candidato original possui evidências ausentes ou inconsistentes")
	}
	if origClass != FailureValidation && origClass != FailureInfrastructure {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("classificação original %q não é elegível para recuperação determinística (apenas validation_failure ou infrastructure_failure)", origClass))
	}

	// 3. Extrai diff exato da worktree original sem modificá-la e calcula SHA-256.
	diffBytes, err := runGitInDir(ctx, req.SourceWorktreeDir, "diff", "--binary", manifest.BaseCommit)
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("falha ao extrair diff da worktree original: %v", err))
		return plan, fmt.Errorf("%w: extract original diff: %v", ErrRecoveryBlocked, err)
	}
	if len(bytes.TrimSpace(diffBytes)) == 0 {
		plan.BlockingReasons = append(plan.BlockingReasons, "diff recuperado da worktree original está vazio")
		return plan, fmt.Errorf("%w: recovered diff is empty", ErrRecoveryBlocked)
	}
	sum := sha256.Sum256(diffBytes)
	diffSHA := hex.EncodeToString(sum[:])
	plan.Provenance.RecoveredDiffSHA256 = diffSHA
	plan.DiffBytes = diffBytes

	if strings.TrimSpace(req.ExpectedDiffSHA256) != "" && strings.TrimSpace(req.ExpectedDiffSHA256) != diffSHA {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("hash do diff recuperado (%s) diverge do autorizado (%s)", diffSHA, strings.TrimSpace(req.ExpectedDiffSHA256)))
	}

	// 4. Verifica arquivos tocados no diff contra o escopo permitido e contra o SelfGuard.
	nameOut, err := runGitInDir(ctx, req.SourceWorktreeDir, "diff", "--name-only", manifest.BaseCommit)
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("falha ao listar arquivos do diff original: %v", err))
		return plan, fmt.Errorf("%w: list original diff files: %v", ErrRecoveryBlocked, err)
	}
	var recoveredFiles []string
	for _, line := range strings.Split(strings.TrimSpace(string(nameOut)), "\n") {
		f := strings.TrimSpace(line)
		if f != "" {
			recoveredFiles = append(recoveredFiles, f)
		}
	}
	sort.Strings(recoveredFiles)
	plan.Provenance.RecoveredFiles = recoveredFiles

	allowedScope := req.AllowedScope
	if len(allowedScope) == 0 {
		allowedScope = append([]string(nil), origReport.Audit.AllChangedFiles...)
	}
	plan.AllowedScope = append([]string(nil), allowedScope...)
	scopeSet := make(map[string]bool, len(allowedScope))
	for _, s := range allowedScope {
		scopeSet[filepath.Clean(strings.TrimSpace(s))] = true
	}
	origSet := make(map[string]bool, len(origReport.Audit.AllChangedFiles))
	for _, s := range origReport.Audit.AllChangedFiles {
		origSet[filepath.Clean(strings.TrimSpace(s))] = true
	}

	for _, f := range recoveredFiles {
		clean := filepath.Clean(f)
		if !scopeSet[clean] {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("arquivo %q no diff recuperado está fora do escopo autorizado", clean))
		}
		if len(origSet) > 0 && !origSet[clean] {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("arquivo %q no diff recuperado diverge dos arquivos auditados originalmente", clean))
		}
		if selfguard.IsProtectedPath(clean) {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("arquivo %q no diff recuperado é protegido pelo SelfGuard", clean))
		}
	}

	// 5. Resolve HEAD atual da baseline de revalidação e testa aplicabilidade limpa sem modificar o repo.
	targetRepo := strings.TrimSpace(req.TargetRepoDir)
	if targetRepo == "" {
		targetRepo = "."
	}
	headBytes, err := runGitInDir(ctx, targetRepo, "rev-parse", "HEAD")
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("falha ao resolver baseline atual: %v", err))
		return plan, fmt.Errorf("%w: resolve target baseline: %v", ErrRecoveryBlocked, err)
	}
	plan.Provenance.RevalidationBaseline = strings.TrimSpace(string(headBytes))

	if err := checkPatchAppliesCleanly(ctx, targetRepo, diffBytes); err != nil {
		plan.PatchAppliesCleanly = false
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("diff incompatível com a baseline atual (%s); requer intervenção humana (sem merge automático): %v", plan.Provenance.RevalidationBaseline, err))
	} else {
		plan.PatchAppliesCleanly = true
	}

	plan.Eligible = len(plan.BlockingReasons) == 0
	if !plan.PatchAppliesCleanly && len(plan.BlockingReasons) == 1 {
		return plan, fmt.Errorf("%w: %s", ErrRecoveryPatchConflict, plan.BlockingReasons[0])
	}
	if !plan.Eligible {
		return plan, fmt.Errorf("%w: %s", ErrRecoveryBlocked, strings.Join(plan.BlockingReasons, "; "))
	}
	return plan, nil
}

// RunDeterministicRecovery executa a recuperação determinística autorizada pelo proprietário:
// cria uma nova worktree a partir da baseline atual, aplica exclusivamente o diff recuperado
// (sem chamadas ao fornecedor de IA, sem merge automático) e roda toda a validação independente.
func RunDeterministicRecovery(ctx context.Context, req RecoveryRequest) (RecoveryResult, error) {
	if !req.OwnerAuthorized {
		return RecoveryResult{}, fmt.Errorf("%w: recuperação determinística exige autorização explícita do proprietário", ErrRecoveryBlocked)
	}
	if strings.TrimSpace(req.ExpectedManifestHash) == "" || strings.TrimSpace(req.ExpectedDiffSHA256) == "" {
		return RecoveryResult{}, fmt.Errorf("%w: autorização de recuperação exige manifesto e SHA-256 do diff explicitamente vinculados", ErrRecoveryBlocked)
	}

	plan, err := InspectRecoveryCandidate(ctx, req)
	if err != nil {
		return RecoveryResult{Plan: plan}, err
	}

	// Implementer determinístico: aplica EXCLUSIVAMENTE o diff recuperado sem invocar IA.
	deterministicApply := func(applyCtx context.Context, worktreeDir string) error {
		return applyPatchStrict(applyCtx, worktreeDir, plan.DiffBytes)
	}

	supRoot := strings.TrimSpace(req.SupervisorRoot)
	if supRoot == "" {
		supRoot = req.TargetRepoDir
	}
	reqIso := req.RequiredIsolation
	if reqIso == "" {
		reqIso = isolation.LevelSandbox
	}

	cycleRes, cycleErr := RunCycle(ctx, CycleRequest{
		SupervisorRoot:     supRoot,
		TargetRepoDir:      req.TargetRepoDir,
		ProjectID:          plan.Provenance.OriginalProjectID,
		WorktreeBaseDir:    req.WorktreeBaseDir,
		EvidenceDir:        req.EvidenceDir,
		DBPath:             req.DBPath,
		TaskID:             plan.Provenance.RevalidationTaskID,
		TaskTitle:          fmt.Sprintf("Revalidação determinística de %s (%s)", plan.Provenance.OriginalTaskID, plan.Provenance.OriginalAttempt),
		TaskObjective:      fmt.Sprintf("Revalidação determinística sem nova inferência do diff %s (manifesto original %s).", plan.Provenance.RecoveredDiffSHA256, plan.Provenance.OriginalManifestHash),
		AllowedScope:       plan.AllowedScope,
		ValidatorProfile:   plan.Provenance.OriginalProfile,
		PythonVenvDir:      req.PythonVenvDir,
		PythonFramework:    req.PythonFramework,
		ProviderID:         plan.Provenance.OriginalProviderID,
		Implementer:        deterministicApply,
		RequiredIsolation:  reqIso,
		IsolationProbe:     req.IsolationProbe,
		RunRace:            req.RunRace && plan.Provenance.OriginalProfile == validator.ProfileGo,
		AllowSimulatedRun:  req.AllowSimulatedRun,
		CleanupWorktreeEnd: req.CleanupWorktreeEnd,
	})

	// Confirma ao final que o manifesto original permanece 100% intacto.
	if _, verifyErr := validator.VerifyEvidenceBundleAgainst(req.SourceEvidenceDir, plan.Provenance.OriginalManifestHash); verifyErr != nil {
		plan.Provenance.HistoricalEvidenceIntact = false
	} else {
		plan.Provenance.HistoricalEvidenceIntact = true
	}

	return RecoveryResult{
		Plan:  plan,
		Cycle: cycleRes,
	}, cycleErr
}

func runGitInDir(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func checkPatchAppliesCleanly(ctx context.Context, repoDir string, diffBytes []byte) error {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", "apply", "--check", "--whitespace=nowarn", "-")
	cmd.Dir = repoDir
	cmd.Stdin = bytes.NewReader(diffBytes)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func applyPatchStrict(ctx context.Context, worktreeDir string, diffBytes []byte) error {
	if err := checkPatchAppliesCleanly(ctx, worktreeDir, diffBytes); err != nil {
		return fmt.Errorf("%w: %v", ErrRecoveryPatchConflict, err)
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, "git", "apply", "--whitespace=nowarn", "-")
	cmd.Dir = worktreeDir
	cmd.Stdin = bytes.NewReader(diffBytes)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%w: %s", ErrRecoveryPatchConflict, strings.TrimSpace(stderr.String()))
	}
	return nil
}
