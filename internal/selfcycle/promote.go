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
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/selfguard"
	"praxis/internal/validator"
)

var (
	// ErrPromotionBlocked indica que a promoção supervisionada foi bloqueada fail-closed
	// por integridade, aprovação, escopo, baseline, working tree sujo ou reutilização.
	ErrPromotionBlocked = errors.New("supervised candidate promotion blocked fail-closed")
)

// GrantPromotionAuth vincula uma promoção local automática controlada a uma concessão
// operacional persistente N4 explicitamente autorizada (sem inventar aprovação humana individual).
type GrantPromotionAuth struct {
	GrantID           string `json:"grant_id"`
	GrantHash         string `json:"grant_hash"`
	AuthorizedBy      string `json:"authorized_by"`
	Policy            string `json:"policy"` // deve ser "explicitly_authorized_auto_integration"
	GrantMaxAuthLevel int    `json:"grant_max_auth_level"`
}

// PromotionRequest define todos os vínculos obrigatórios para inspecionar ou promover
// um candidato previamente aprovado tecnicamente mediante aprovação humana explícita
// ou concessão operacional N4 explicitamente autorizada.
type PromotionRequest struct {
	TargetRepoDir         string
	SourceEvidenceDir     string
	SourceWorktreeDir     string
	ExpectedManifestHash  string
	ExpectedCandidateHash string
	ExpectedDiffSHA256    string
	AllowedScope          []string
	Approver              string
	GrantAuth             *GrantPromotionAuth
	ApprovalLedgerPath    string
	CommitTitle           string
	CommitAuthorName      string // opcional: override explícito (fallback: PRAXIS_GIT_AUTHOR_NAME -> git config --local)
	CommitAuthorEmail     string // opcional: override explícito (fallback: PRAXIS_GIT_AUTHOR_EMAIL -> git config --local)
	AuthorizePromotion    bool
	Now                   func() time.Time
}

// PromotionPlan consolida o resultado somente leitura da verificação pré-promoção.
type PromotionPlan struct {
	ProjectID           string                      `json:"project_id,omitempty"`
	Profile             validator.ValidationProfile `json:"profile,omitempty"`
	TaskID              string                      `json:"task_id"`
	BaseCommit          string                      `json:"base_commit"`
	TargetRepoHead      string                      `json:"target_repo_head"`
	ManifestHash        string                      `json:"manifest_hash"`
	CandidateHash       string                      `json:"candidate_hash"`
	ReportHash          string                      `json:"report_hash"`
	BaselineHash        string                      `json:"baseline_hash"`
	DiffSHA256          string                      `json:"diff_sha256"`
	Verdict             string                      `json:"verdict"`
	Simulated           bool                        `json:"simulated"`
	Files               []string                    `json:"files"`
	WorkingTreeClean    bool                        `json:"working_tree_clean"`
	BaselineMatched     bool                        `json:"baseline_matched"`
	PatchAppliesCleanly bool                        `json:"patch_applies_cleanly"`
	Eligible            bool                        `json:"eligible"`
	BlockingReasons     []string                    `json:"blocking_reasons,omitempty"`
	DiffBytes           []byte                      `json:"-"`
	OriginalProviderID  string                      `json:"original_provider_id,omitempty"`
	OriginalObjective   string                      `json:"original_objective,omitempty"`
	PolicyManifestHash  string                      `json:"policy_manifest_hash,omitempty"`
}

// PromotionLedgerEntry registra uma aprovação já consumida para impedir reutilização indevida.
type PromotionLedgerEntry struct {
	ManifestHash  string    `json:"manifest_hash"`
	CandidateHash string    `json:"candidate_hash"`
	DiffSHA256    string    `json:"diff_sha256"`
	ApprovalHash  string    `json:"approval_hash"`
	ApprovedBy    string    `json:"approved_by"`
	ResultCommit  string    `json:"result_commit"`
	PromotedAt    time.Time `json:"promoted_at"`
}

// PromotionResult consolida o registro de aprovação humana e o commit local gerado.
type PromotionResult struct {
	Plan         PromotionPlan  `json:"plan"`
	Approval     ApprovalRecord `json:"approval"`
	ResultCommit string         `json:"result_commit"`
	PromotedAt   time.Time      `json:"promoted_at"`
}

// InspectPromotionCandidate executa verificação integral somente leitura pré-promoção:
// integridade do manifesto, veredito approved_technical, candidato inalterado, hash do diff,
// escopo/SelfGuard, correspondência exata da baseline, working tree limpo, aplicabilidade limpa
// e proteção contra reutilização de aprovação.
func InspectPromotionCandidate(ctx context.Context, req PromotionRequest) (PromotionPlan, error) {
	plan := PromotionPlan{}

	if strings.TrimSpace(req.SourceEvidenceDir) == "" || strings.TrimSpace(req.SourceWorktreeDir) == "" {
		plan.BlockingReasons = append(plan.BlockingReasons, "diretório de evidências e worktree do candidato são obrigatórios")
		return plan, fmt.Errorf("%w: source evidence and worktree are required", ErrPromotionBlocked)
	}
	if strings.TrimSpace(req.ExpectedManifestHash) == "" {
		plan.BlockingReasons = append(plan.BlockingReasons, "hash do manifesto aprovado (-manifest-hash) é obrigatório")
		return plan, fmt.Errorf("%w: expected manifest hash is required", ErrPromotionBlocked)
	}

	// 1. Verifica integridade do manifesto e de todos os artefatos do bundle.
	manifest, err := validator.VerifyEvidenceBundleAgainst(req.SourceEvidenceDir, strings.TrimSpace(req.ExpectedManifestHash))
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("manifesto ou evidências corrompidos/divergentes: %v", err))
		return plan, fmt.Errorf("%w: %v", ErrPromotionBlocked, err)
	}
	plan.TaskID = manifest.TaskID
	plan.BaseCommit = manifest.BaseCommit
	plan.ManifestHash = manifest.ManifestHash
	plan.CandidateHash = manifest.CandidateHash
	plan.Verdict = string(manifest.Verdict)
	plan.Simulated = manifest.Simulated

	if manifest.Simulated {
		plan.BlockingReasons = append(plan.BlockingReasons, "candidato com validação simulada não pode ser promovido")
	}
	if manifest.Verdict != validator.VerdictApprovedTechnical {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("candidato não aprovado tecnicamente (verdict=%s)", manifest.Verdict))
	}
	if strings.TrimSpace(req.ExpectedCandidateHash) != "" && strings.TrimSpace(req.ExpectedCandidateHash) != manifest.CandidateHash {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("candidate_hash (%s) diverge do esperado (%s)", manifest.CandidateHash, strings.TrimSpace(req.ExpectedCandidateHash)))
	}

	// 2. Carrega report.json e baseline.json do bundle.
	repBytes, err := os.ReadFile(filepath.Join(req.SourceEvidenceDir, "report.json"))
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("report.json inacessível: %v", err))
		return plan, fmt.Errorf("%w: read report.json: %v", ErrPromotionBlocked, err)
	}
	repSum := sha256.Sum256(repBytes)
	plan.ReportHash = hex.EncodeToString(repSum[:])

	var valRep validator.ValidationReport
	if err := json.Unmarshal(repBytes, &valRep); err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("report.json inválido: %v", err))
		return plan, fmt.Errorf("%w: parse report.json: %v", ErrPromotionBlocked, err)
	}
	plan.OriginalProviderID = valRep.ProviderID
	plan.OriginalObjective = valRep.Objective
	if valRep.Comparison.Verdict != validator.VerdictApprovedTechnical {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("report.json não possui veredito approved_technical (verdict=%s)", valRep.Comparison.Verdict))
	}
	if len(valRep.Comparison.ProtectedFilesTouched) > 0 || len(valRep.Comparison.ScopeViolations) > 0 || len(valRep.Audit.Findings) > 0 {
		plan.BlockingReasons = append(plan.BlockingReasons, "report.json contém violações de escopo, arquivos protegidos ou findings")
	}

	baseBytes, err := os.ReadFile(filepath.Join(req.SourceEvidenceDir, "baseline.json"))
	if err == nil {
		var base validator.Baseline
		if json.Unmarshal(baseBytes, &base) == nil {
			plan.BaselineHash = base.ContentHash
			plan.ProjectID = base.ProjectID
			plan.Profile = base.Profile
		}
	}
	if plan.Profile == "" {
		plan.Profile = manifest.Profile
	}
	if plan.Profile == "" {
		plan.Profile = validator.ProfileGo
	}

	// 3. Verifica que o worktree candidato não sofreu nenhuma alteração após a validação.
	if err := validator.VerifyCandidateUnchanged(ctx, req.SourceWorktreeDir, manifest.BaseCommit, manifest.CandidateHash); err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("candidato modificado após a validação: %v", err))
	}

	// 4. Extrai diff exato (rastreados + novos arquivos não rastreados) e verifica SHA-256 + escopo + SelfGuard.
	diffBytes, files, err := extractWorktreeFullDiff(ctx, req.SourceWorktreeDir, manifest.BaseCommit)
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("falha ao extrair diff do candidato: %v", err))
		return plan, fmt.Errorf("%w: extract candidate diff: %v", ErrPromotionBlocked, err)
	}
	if len(bytes.TrimSpace(diffBytes)) == 0 {
		plan.BlockingReasons = append(plan.BlockingReasons, "diff do candidato está vazio")
		return plan, fmt.Errorf("%w: empty candidate diff", ErrPromotionBlocked)
	}
	diffSum := sha256.Sum256(diffBytes)
	plan.DiffSHA256 = hex.EncodeToString(diffSum[:])
	plan.DiffBytes = diffBytes

	if strings.TrimSpace(req.ExpectedDiffSHA256) != "" && strings.TrimSpace(req.ExpectedDiffSHA256) != plan.DiffSHA256 {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("hash do diff (%s) diverge do autorizado (%s)", plan.DiffSHA256, strings.TrimSpace(req.ExpectedDiffSHA256)))
	}

	plan.Files = files

	allowedScope := req.AllowedScope
	if len(allowedScope) == 0 {
		allowedScope = append([]string(nil), valRep.Audit.AllChangedFiles...)
	}
	scopeSet := make(map[string]bool, len(allowedScope))
	for _, s := range allowedScope {
		scopeSet[filepath.Clean(strings.TrimSpace(s))] = true
	}
	origSet := make(map[string]bool, len(valRep.Audit.AllChangedFiles))
	for _, s := range valRep.Audit.AllChangedFiles {
		origSet[filepath.Clean(strings.TrimSpace(s))] = true
	}
	for _, f := range files {
		clean := filepath.Clean(f)
		if !scopeSet[clean] {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("arquivo %q está fora do escopo autorizado", clean))
		}
		if len(origSet) > 0 && !origSet[clean] {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("arquivo %q diverge do conjunto auditado na validação", clean))
		}
		if selfguard.IsProtectedPath(clean) {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("arquivo %q é protegido pelo SelfGuard", clean))
		}
	}

	// 5. Verifica estado do repositório principal alvo (HEAD == BaseCommit, working tree limpo, patch aplica limpo).
	targetRepo := strings.TrimSpace(req.TargetRepoDir)
	if targetRepo == "" {
		targetRepo = "."
	}
	headBytes, err := runGitInDir(ctx, targetRepo, "rev-parse", "HEAD")
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("falha ao obter HEAD do repositório alvo: %v", err))
		return plan, fmt.Errorf("%w: rev-parse target HEAD: %v", ErrPromotionBlocked, err)
	}
	plan.TargetRepoHead = strings.TrimSpace(string(headBytes))
	plan.BaselineMatched = plan.TargetRepoHead == manifest.BaseCommit
	if !plan.BaselineMatched {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("baseline incompatível: repositório alvo está em %s, mas o candidato foi validado em %s (execute nova revalidação determinística)", plan.TargetRepoHead, manifest.BaseCommit))
	}

	porcelain, err := runGitInDir(ctx, targetRepo, "status", "--porcelain")
	if err != nil {
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("falha ao inspecionar working tree alvo: %v", err))
		return plan, fmt.Errorf("%w: git status target: %v", ErrPromotionBlocked, err)
	}
	plan.WorkingTreeClean = len(bytes.TrimSpace(porcelain)) == 0
	if !plan.WorkingTreeClean {
		plan.BlockingReasons = append(plan.BlockingReasons, "working tree do repositório principal não está limpo")
	}

	if err := checkPatchAppliesCleanly(ctx, targetRepo, diffBytes); err != nil {
		plan.PatchAppliesCleanly = false
		plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("diff não aplica sem conflitos no repositório alvo: %v", err))
	} else {
		plan.PatchAppliesCleanly = true
	}

	// Snapshot da política ativa do supervisor para vincular ao ApprovalRecord.
	if polMan, polErr := selfguard.Snapshot(targetRepo); polErr == nil {
		rawPol, _ := json.Marshal(polMan.Components)
		polSum := sha256.Sum256(rawPol)
		plan.PolicyManifestHash = hex.EncodeToString(polSum[:])
	}

	// 6. Verifica se esta aprovação/manifesto já foi consumida anteriormente no ledger.
	if strings.TrimSpace(req.ApprovalLedgerPath) != "" {
		if used, err := isManifestAlreadyPromoted(req.ApprovalLedgerPath, manifest.ManifestHash); err != nil {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("falha ao ler ledger de promoções: %v", err))
		} else if used {
			plan.BlockingReasons = append(plan.BlockingReasons, fmt.Sprintf("aprovação/manifesto %s já foi consumido anteriormente (reutilização proibida)", manifest.ManifestHash))
		}
	}

	plan.Eligible = len(plan.BlockingReasons) == 0
	if !plan.Eligible {
		return plan, fmt.Errorf("%w: %s", ErrPromotionBlocked, strings.Join(plan.BlockingReasons, "; "))
	}
	return plan, nil
}

// PromoteApprovedCandidate registra a aprovação humana explícita vinculada a manifesto,
// candidato, diff e baseline, re-verifica a integridade imediatamente antes da aplicação,
// aplica exclusivamente o diff aprovado (sem merge automático nem operações destrutivas)
// e cria o commit local com trailers completos de proveniência.
func PromoteApprovedCandidate(ctx context.Context, req PromotionRequest) (PromotionResult, error) {
	if !req.AuthorizePromotion {
		return PromotionResult{}, fmt.Errorf("%w: promoção exige autorização explícita", ErrPromotionBlocked)
	}
	approver := strings.TrimSpace(req.Approver)
	isGrantAuto := req.GrantAuth != nil
	if isGrantAuto {
		ga := req.GrantAuth
		if ga.Policy != "explicitly_authorized_auto_integration" || ga.GrantMaxAuthLevel < 4 ||
			strings.TrimSpace(ga.GrantID) == "" || strings.TrimSpace(ga.GrantHash) == "" || strings.TrimSpace(ga.AuthorizedBy) == "" {
			return PromotionResult{}, fmt.Errorf("%w: concessão operacional inválida ou insuficiente para integração automática controlada (requer N4 + explicitly_authorized_auto_integration)", ErrPromotionBlocked)
		}
		approver = "operational_grant:" + strings.TrimSpace(ga.GrantID)
	} else if approver == "" {
		return PromotionResult{}, fmt.Errorf("%w: identidade do aprovador humano é obrigatória", ErrPromotionBlocked)
	}
	if strings.TrimSpace(req.ExpectedManifestHash) == "" || strings.TrimSpace(req.ExpectedDiffSHA256) == "" {
		return PromotionResult{}, fmt.Errorf("%w: manifest_hash e diff_sha256 são obrigatórios para promoção", ErrPromotionBlocked)
	}

	plan, err := InspectPromotionCandidate(ctx, req)
	if err != nil {
		return PromotionResult{Plan: plan}, err
	}
	if isGrantAuto && plan.Profile == validator.ProfileDocumentation {
		return PromotionResult{Plan: plan}, fmt.Errorf("%w: perfil %q exige revisão semântica humana e não permite integração automática N4", ErrPromotionBlocked, plan.Profile)
	}

	nowFn := req.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn()

	approval := ApprovalRecord{
		TaskID:             plan.TaskID,
		CandidateHash:      plan.CandidateHash,
		BaselineHash:       plan.BaselineHash,
		ReportHash:         plan.ReportHash,
		ManifestHash:       plan.ManifestHash,
		PolicyManifestHash: plan.PolicyManifestHash,
		ApprovedBy:         approver,
		ApprovedAt:         now,
	}
	approval.ApprovalHash = computeApprovalHash(approval)

	// Re-verificação imediata anti-TOCTOU antes de tocar o repositório alvo.
	if _, err := validator.VerifyEvidenceBundleAgainst(req.SourceEvidenceDir, approval.ManifestHash); err != nil {
		return PromotionResult{Plan: plan, Approval: approval}, fmt.Errorf("%w: pre-apply evidence check failed: %v", ErrPromotionBlocked, err)
	}
	if err := validator.VerifyCandidateUnchanged(ctx, req.SourceWorktreeDir, plan.BaseCommit, approval.CandidateHash); err != nil {
		return PromotionResult{Plan: plan, Approval: approval}, fmt.Errorf("%w: pre-apply candidate check failed: %v", ErrPromotionBlocked, err)
	}

	targetRepo := strings.TrimSpace(req.TargetRepoDir)
	if targetRepo == "" {
		targetRepo = "."
	}

	// Resolve e valida identidade Git dedicada ANTES de aplicar qualquer patch (fail-closed).
	// Nunca depende de ~/.gitconfig global nem usa automaticamente a identidade pessoal do operador.
	authorName, authorEmail, idErr := resolvePromotionGitIdentity(ctx, targetRepo, req)
	if idErr != nil {
		return PromotionResult{Plan: plan, Approval: approval}, fmt.Errorf("%w: %v", ErrPromotionBlocked, idErr)
	}

	if err := applyPatchStrict(ctx, targetRepo, plan.DiffBytes); err != nil {
		return PromotionResult{Plan: plan, Approval: approval}, fmt.Errorf("%w: %v", ErrPromotionBlocked, err)
	}

	addArgs := append([]string{"add", "--"}, plan.Files...)
	if _, err := runGitInDir(ctx, targetRepo, addArgs...); err != nil {
		rollbackAppliedPromotionFiles(ctx, targetRepo, plan.Files)
		return PromotionResult{Plan: plan, Approval: approval}, fmt.Errorf("stage promoted files (rolled back cleanly): %w", err)
	}

	title := strings.TrimSpace(req.CommitTitle)
	if title == "" {
		title = fmt.Sprintf("feat(self): promote approved candidate %s", plan.TaskID)
	}
	var msg string
	if isGrantAuto {
		msg = fmt.Sprintf("%s\n\nPraxis-Project: %s\nPraxis-Profile: %s\nPraxis-Task: %s\nPraxis-Base-Commit: %s\nPraxis-Manifest-Hash: %s\nPraxis-Candidate-Hash: %s\nPraxis-Diff-SHA256: %s\nPraxis-Authorization-Origin: operational_grant:%s\nPraxis-Grant-Hash: %s\nPraxis-Grant-Authorized-By: %s\nPraxis-Approval-Hash: %s\nPraxis-Origin: real_agent/%s\n",
			title, plan.ProjectID, plan.Profile, plan.TaskID, plan.BaseCommit, plan.ManifestHash, plan.CandidateHash, plan.DiffSHA256,
			req.GrantAuth.GrantID, req.GrantAuth.GrantHash, req.GrantAuth.AuthorizedBy, approval.ApprovalHash, plan.OriginalProviderID)
	} else {
		msg = fmt.Sprintf("%s\n\nPraxis-Project: %s\nPraxis-Profile: %s\nPraxis-Task: %s\nPraxis-Base-Commit: %s\nPraxis-Manifest-Hash: %s\nPraxis-Candidate-Hash: %s\nPraxis-Diff-SHA256: %s\nPraxis-Approved-By: %s\nPraxis-Approval-Hash: %s\nPraxis-Origin: real_agent/%s\n",
			title, plan.ProjectID, plan.Profile, plan.TaskID, plan.BaseCommit, plan.ManifestHash, plan.CandidateHash, plan.DiffSHA256, approval.ApprovedBy, approval.ApprovalHash, plan.OriginalProviderID)
	}

	if _, err := runGitInDir(ctx, targetRepo, "-c", "user.name="+authorName, "-c", "user.email="+authorEmail, "commit", "-m", msg); err != nil {
		rollbackAppliedPromotionFiles(ctx, targetRepo, plan.Files)
		return PromotionResult{Plan: plan, Approval: approval}, fmt.Errorf("commit promoted candidate (rolled back cleanly): %w", err)
	}

	newHead, err := runGitInDir(ctx, targetRepo, "rev-parse", "HEAD")
	if err != nil {
		return PromotionResult{Plan: plan, Approval: approval}, fmt.Errorf("read promoted commit hash: %w", err)
	}
	resCommit := strings.TrimSpace(string(newHead))

	if strings.TrimSpace(req.ApprovalLedgerPath) != "" {
		if err := appendPromotionLedger(req.ApprovalLedgerPath, PromotionLedgerEntry{
			ManifestHash:  plan.ManifestHash,
			CandidateHash: plan.CandidateHash,
			DiffSHA256:    plan.DiffSHA256,
			ApprovalHash:  approval.ApprovalHash,
			ApprovedBy:    approval.ApprovedBy,
			ResultCommit:  resCommit,
			PromotedAt:    now,
		}); err != nil {
			return PromotionResult{Plan: plan, Approval: approval, ResultCommit: resCommit, PromotedAt: now}, fmt.Errorf("record promotion ledger: %w", err)
		}
	}

	return PromotionResult{
		Plan:         plan,
		Approval:     approval,
		ResultCommit: resCommit,
		PromotedAt:   now,
	}, nil
}

func isManifestAlreadyPromoted(ledgerPath, manifestHash string) (bool, error) {
	raw, err := os.ReadFile(ledgerPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return false, nil
	}
	var entries []PromotionLedgerEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return false, err
	}
	for _, e := range entries {
		if e.ManifestHash == manifestHash {
			return true, nil
		}
	}
	return false, nil
}

func appendPromotionLedger(ledgerPath string, entry PromotionLedgerEntry) error {
	var entries []PromotionLedgerEntry
	if raw, err := os.ReadFile(ledgerPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return err
		}
	}
	entries = append(entries, entry)
	if err := os.MkdirAll(filepath.Dir(ledgerPath), 0o700); err != nil {
		return err
	}
	out, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ledgerPath, append(out, '\n'), 0o600)
}

// resolvePromotionGitIdentity resolve a identidade Git dedicada para commits locais do Praxis
// seguindo precedência explícita: PromotionRequest -> PRAXIS_GIT_AUTHOR_NAME/EMAIL ->
// git config --local do repositório alvo. Nunca depende de ~/.gitconfig global do operador.
func resolvePromotionGitIdentity(ctx context.Context, targetRepo string, req PromotionRequest) (string, string, error) {
	name := strings.TrimSpace(req.CommitAuthorName)
	email := strings.TrimSpace(req.CommitAuthorEmail)
	if name == "" {
		name = strings.TrimSpace(os.Getenv("PRAXIS_GIT_AUTHOR_NAME"))
	}
	if email == "" {
		email = strings.TrimSpace(os.Getenv("PRAXIS_GIT_AUTHOR_EMAIL"))
	}
	if name == "" {
		if out, err := runGitInDir(ctx, targetRepo, "config", "--local", "--get", "user.name"); err == nil {
			name = strings.TrimSpace(string(out))
		}
	}
	if email == "" {
		if out, err := runGitInDir(ctx, targetRepo, "config", "--local", "--get", "user.email"); err == nil {
			email = strings.TrimSpace(string(out))
		}
	}
	if name == "" || email == "" {
		return "", "", fmt.Errorf("identidade Git dedicada não configurada (informe -git-author-name/-git-author-email, PRAXIS_GIT_AUTHOR_NAME/PRAXIS_GIT_AUTHOR_EMAIL ou git config --local user.name/user.email no repositório alvo)")
	}
	return name, email, nil
}

// rollbackAppliedPromotionFiles reverte cirurgicamente alterações aplicadas e staged caso git add
// ou git commit falhem, preservando o repositório alvo limpo sem usar git reset --hard.
func rollbackAppliedPromotionFiles(ctx context.Context, targetRepo string, files []string) {
	if len(files) == 0 {
		return
	}
	resetArgs := append([]string{"reset", "-q", "HEAD", "--"}, files...)
	_, _ = runGitInDir(ctx, targetRepo, resetArgs...)
	for _, rel := range files {
		clean := filepath.ToSlash(filepath.Clean(rel))
		if _, err := runGitInDir(ctx, targetRepo, "ls-files", "--error-unmatch", "--", clean); err == nil {
			_, _ = runGitInDir(ctx, targetRepo, "checkout", "--", clean)
		} else {
			_ = os.Remove(filepath.Join(targetRepo, filepath.FromSlash(clean)))
		}
	}
}
