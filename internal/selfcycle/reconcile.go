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

	"praxis/internal/validator"
)

// ErrReconciliationBlocked indica divergência ou ausência de prova criptográfica suficiente
// para reconciliar uma promoção Git já realizada com o estado persistente do SQLite.
var ErrReconciliationBlocked = errors.New("promotion reconciliation blocked")

// ReconcileRequest reúne as provas exigidas para reconciliar uma promoção Git já efetuada.
type ReconcileRequest struct {
	TargetRepoDir         string
	SourceEvidenceDir     string
	SourceWorktreeDir     string
	ExpectedManifestHash  string
	ExpectedCandidateHash string
	ExpectedDiffSHA256    string
	IntegratedCommit      string
	ApprovalLedgerPath    string
}

// ReconcileVerification consolida todas as verificações criptográficas da reconciliação.
type ReconcileVerification struct {
	Eligible            bool              `json:"eligible"`
	ProjectID           string            `json:"project_id"`
	TaskID              string            `json:"task_id"`
	Profile             string            `json:"profile"`
	BaseCommit          string            `json:"base_commit"`
	IntegratedCommit    string            `json:"integrated_commit"`
	ManifestHash        string            `json:"manifest_hash"`
	CandidateHash       string            `json:"candidate_hash"`
	DiffSHA256          string            `json:"diff_sha256"`
	ApprovalHash        string            `json:"approval_hash"`
	AuthorizationOrigin string            `json:"authorization_origin"`
	Files               []string          `json:"files,omitempty"`
	VerifiedFileSHA256  map[string]string `json:"verified_file_sha256,omitempty"`
	LedgerMatched       bool              `json:"ledger_matched"`
	TrailersMatched     bool              `json:"trailers_matched"`
	ContentMatched      bool              `json:"content_matched"`
	BlockingReasons     []string          `json:"blocking_reasons,omitempty"`
}

// VerifyPromotedCommitForReconciliation comprova criptograficamente que um commit já integrado
// no repositório Git alvo corresponde exatamente às evidências originais, ao candidato aprovado,
// ao hash do diff, aos trailers de proveniência, ao ledger de aprovações e ao conteúdo efetivo
// dos arquivos integrados. Nunca confia apenas na existência ou mensagem do commit.
func VerifyPromotedCommitForReconciliation(ctx context.Context, req ReconcileRequest) (ReconcileVerification, error) {
	v := ReconcileVerification{
		IntegratedCommit:   strings.TrimSpace(req.IntegratedCommit),
		ManifestHash:       strings.TrimSpace(req.ExpectedManifestHash),
		VerifiedFileSHA256: make(map[string]string),
	}

	if strings.TrimSpace(req.SourceEvidenceDir) == "" || v.ManifestHash == "" || v.IntegratedCommit == "" {
		v.BlockingReasons = append(v.BlockingReasons, "source-evidence, manifest-hash e commit integrado são obrigatórios")
		return v, fmt.Errorf("%w: missing required parameters", ErrReconciliationBlocked)
	}

	// 1. Verifica integridade do bundle de evidências original contra ExpectedManifestHash.
	manifest, err := validator.VerifyEvidenceBundleAgainst(req.SourceEvidenceDir, v.ManifestHash)
	if err != nil {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("bundle de evidências inválido: %v", err))
		return v, fmt.Errorf("%w: verify evidence bundle: %v", ErrReconciliationBlocked, err)
	}
	v.TaskID = manifest.TaskID
	v.BaseCommit = manifest.BaseCommit
	v.CandidateHash = manifest.CandidateHash
	v.Profile = string(manifest.Profile)
	if manifest.Simulated {
		v.BlockingReasons = append(v.BlockingReasons, "candidato simulado não pode ser reconciliado como integração real")
	}
	if manifest.Verdict != validator.VerdictApprovedTechnical {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("manifesto não possui veredito approved_technical (verdict=%s)", manifest.Verdict))
	}
	if strings.TrimSpace(req.ExpectedCandidateHash) != "" && strings.TrimSpace(req.ExpectedCandidateHash) != manifest.CandidateHash {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("candidate_hash divergente: esperado %s, manifesto=%s", strings.TrimSpace(req.ExpectedCandidateHash), manifest.CandidateHash))
	}

	// 2. Carrega report.json e baseline.json originais.
	repBytes, err := os.ReadFile(filepath.Join(req.SourceEvidenceDir, "report.json"))
	if err != nil {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("report.json inacessível: %v", err))
		return v, fmt.Errorf("%w: read report.json: %v", ErrReconciliationBlocked, err)
	}
	var valRep validator.ValidationReport
	if err := json.Unmarshal(repBytes, &valRep); err != nil {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("report.json inválido: %v", err))
		return v, fmt.Errorf("%w: parse report.json: %v", ErrReconciliationBlocked, err)
	}
	if valRep.Comparison.Verdict != validator.VerdictApprovedTechnical {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("report.json verdict=%s (exigido approved_technical)", valRep.Comparison.Verdict))
	}
	if baseBytes, bErr := os.ReadFile(filepath.Join(req.SourceEvidenceDir, "baseline.json")); bErr == nil {
		var base validator.Baseline
		if json.Unmarshal(baseBytes, &base) == nil {
			v.ProjectID = base.ProjectID
			if v.Profile == "" {
				v.Profile = string(base.Profile)
			}
		}
	}

	// 3. Verifica integridade do candidato no worktree (se fornecido; obrigatório quando existir).
	if strings.TrimSpace(req.SourceWorktreeDir) == "" {
		v.BlockingReasons = append(v.BlockingReasons, "source-worktree é obrigatório para comprovação do candidato e diff")
		return v, fmt.Errorf("%w: source-worktree required", ErrReconciliationBlocked)
	}
	if err := validator.VerifyCandidateUnchanged(ctx, req.SourceWorktreeDir, manifest.BaseCommit, manifest.CandidateHash); err != nil {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("candidato adulterado ou incompatível: %v", err))
	}
	diffBytes, files, err := extractWorktreeFullDiff(ctx, req.SourceWorktreeDir, manifest.BaseCommit)
	if err != nil || len(bytes.TrimSpace(diffBytes)) == 0 {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("falha ao extrair diff do candidato: %v", err))
		return v, fmt.Errorf("%w: extract diff: %v", ErrReconciliationBlocked, err)
	}
	diffSum := sha256.Sum256(diffBytes)
	v.DiffSHA256 = hex.EncodeToString(diffSum[:])
	v.Files = files
	if strings.TrimSpace(req.ExpectedDiffSHA256) != "" && strings.TrimSpace(req.ExpectedDiffSHA256) != v.DiffSHA256 {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("diff_sha256 divergente: esperado %s, calculado=%s", strings.TrimSpace(req.ExpectedDiffSHA256), v.DiffSHA256))
	}

	// 4. Verifica registro correspondente no ledger de aprovações (obrigatório para reconciliação).
	if strings.TrimSpace(req.ApprovalLedgerPath) == "" {
		v.BlockingReasons = append(v.BlockingReasons, "approval-ledger é obrigatório para reconciliação")
	} else {
		entry, ok, lErr := findPromotionLedgerEntry(req.ApprovalLedgerPath, v.ManifestHash)
		if lErr != nil || !ok {
			v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("entrada ausente ou ilegível no ledger para manifesto %s (err=%v)", v.ManifestHash, lErr))
		} else {
			ledgerOK := true
			if entry.CandidateHash != v.CandidateHash {
				ledgerOK = false
				v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("ledger candidate_hash (%s) diverge do manifesto (%s)", entry.CandidateHash, v.CandidateHash))
			}
			if entry.DiffSHA256 != v.DiffSHA256 {
				ledgerOK = false
				v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("ledger diff_sha256 (%s) diverge do candidato (%s)", entry.DiffSHA256, v.DiffSHA256))
			}
			if entry.ResultCommit != v.IntegratedCommit {
				ledgerOK = false
				v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("ledger result_commit (%s) diverge do commit informado (%s)", entry.ResultCommit, v.IntegratedCommit))
			}
			if strings.TrimSpace(entry.ApprovalHash) == "" || strings.TrimSpace(entry.ApprovedBy) == "" {
				ledgerOK = false
				v.BlockingReasons = append(v.BlockingReasons, "entrada do ledger incompleta (approval_hash ou approved_by vazio)")
			}
			if ledgerOK {
				v.LedgerMatched = true
				v.ApprovalHash = entry.ApprovalHash
				v.AuthorizationOrigin = entry.ApprovedBy
			}
		}
	}

	// 5. Verifica commit real no repositório Git alvo, commit pai (baseline), trailers e conteúdo efetivo.
	targetRepo := strings.TrimSpace(req.TargetRepoDir)
	if targetRepo == "" {
		targetRepo = "."
	}
	resolvedCommitBytes, err := runGitInDir(ctx, targetRepo, "rev-parse", "--verify", v.IntegratedCommit+"^{commit}")
	if err != nil {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("commit integrado %q não existe no repositório alvo: %v", v.IntegratedCommit, err))
		return v, fmt.Errorf("%w: commit not found: %v", ErrReconciliationBlocked, err)
	}
	v.IntegratedCommit = strings.TrimSpace(string(resolvedCommitBytes))

	parentsRaw, err := runGitInDir(ctx, targetRepo, "rev-list", "--parents", "-n", "1", v.IntegratedCommit)
	if err != nil {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("falha ao inspecionar parent do commit %s: %v", v.IntegratedCommit, err))
	} else {
		parts := strings.Fields(string(parentsRaw))
		if len(parts) < 2 || parts[1] != v.BaseCommit {
			v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("commit pai de %s (%v) não corresponde à baseline aprovada %s", v.IntegratedCommit, parts[1:], v.BaseCommit))
		}
	}

	msgBytes, err := runGitInDir(ctx, targetRepo, "log", "-1", "--format=%B", v.IntegratedCommit)
	if err != nil {
		v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("falha ao ler mensagem do commit %s: %v", v.IntegratedCommit, err))
	} else {
		trailers := parseCommitTrailers(string(msgBytes))
		tOK := true
		checkTrailer := func(k, expected string) {
			if expected == "" {
				return
			}
			if got := trailers[k]; got != expected {
				tOK = false
				v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("trailer %s divergente: commit=%q esperado=%q", k, got, expected))
			}
		}
		checkTrailer("Praxis-Project", v.ProjectID)
		checkTrailer("Praxis-Task", v.TaskID)
		checkTrailer("Praxis-Base-Commit", v.BaseCommit)
		checkTrailer("Praxis-Manifest-Hash", v.ManifestHash)
		checkTrailer("Praxis-Candidate-Hash", v.CandidateHash)
		checkTrailer("Praxis-Diff-SHA256", v.DiffSHA256)
		if v.ApprovalHash != "" {
			checkTrailer("Praxis-Approval-Hash", v.ApprovalHash)
		}
		authTrailer := trailers["Praxis-Approved-By"]
		if authTrailer == "" {
			authTrailer = trailers["Praxis-Authorization-Origin"]
		}
		if authTrailer == "" {
			tOK = false
			v.BlockingReasons = append(v.BlockingReasons, "commit sem trailer de autorização (Praxis-Approved-By ou Praxis-Authorization-Origin)")
		} else if v.AuthorizationOrigin != "" && authTrailer != v.AuthorizationOrigin {
			tOK = false
			v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("trailer de autorização (%q) diverge do ledger (%q)", authTrailer, v.AuthorizationOrigin))
		}
		v.TrailersMatched = tOK
	}

	// 6. Comprova o conteúdo efetivamente integrado no commit (SHA-256 arquivo por arquivo contra o candidato).
	contentOK := len(files) > 0
	for _, rel := range files {
		gitPath := filepath.ToSlash(filepath.Clean(rel))
		committedBytes, showErr := runGitInDir(ctx, targetRepo, "show", v.IntegratedCommit+":"+gitPath)
		candPath := filepath.Join(req.SourceWorktreeDir, filepath.FromSlash(gitPath))
		candBytes, readErr := os.ReadFile(candPath)
		if os.IsNotExist(readErr) {
			// Arquivo removido pelo candidato: também deve estar ausente no commit integrado.
			if showErr == nil {
				contentOK = false
				v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("arquivo removido %q ainda existe no commit integrado %s", gitPath, v.IntegratedCommit))
			}
			continue
		}
		if readErr != nil || showErr != nil {
			contentOK = false
			v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("falha ao comparar arquivo integrado %q (showErr=%v readErr=%v)", gitPath, showErr, readErr))
			continue
		}
		cSum := sha256.Sum256(committedBytes)
		wSum := sha256.Sum256(candBytes)
		cHex := hex.EncodeToString(cSum[:])
		wHex := hex.EncodeToString(wSum[:])
		if cHex != wHex {
			contentOK = false
			v.BlockingReasons = append(v.BlockingReasons, fmt.Sprintf("conteúdo integrado de %q (%s) diverge do candidato aprovado (%s)", gitPath, cHex, wHex))
			continue
		}
		v.VerifiedFileSHA256[gitPath] = cHex
	}
	v.ContentMatched = contentOK

	v.Eligible = len(v.BlockingReasons) == 0 && v.LedgerMatched && v.TrailersMatched && v.ContentMatched
	if !v.Eligible {
		return v, fmt.Errorf("%w: %s", ErrReconciliationBlocked, strings.Join(v.BlockingReasons, "; "))
	}
	return v, nil
}

func findPromotionLedgerEntry(ledgerPath, manifestHash string) (PromotionLedgerEntry, bool, error) {
	raw, err := os.ReadFile(ledgerPath)
	if err != nil {
		return PromotionLedgerEntry{}, false, err
	}
	var entries []PromotionLedgerEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return PromotionLedgerEntry{}, false, err
	}
	for _, e := range entries {
		if e.ManifestHash == manifestHash {
			return e, true, nil
		}
	}
	return PromotionLedgerEntry{}, false, nil
}

func parseCommitTrailers(msg string) map[string]string {
	out := make(map[string]string)
	for _, line := range strings.Split(msg, "\n") {
		line = strings.TrimSpace(line)
		idx := strings.Index(line, ":")
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if strings.HasPrefix(k, "Praxis-") {
			out[k] = v
		}
	}
	return out
}
