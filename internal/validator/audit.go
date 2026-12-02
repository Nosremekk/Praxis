package validator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"praxis/internal/selfguard"
)

// FindingSeverity diferencia explicitamente violações objetivas de sinais heurísticos.
// Sinais heurísticos nunca são prova absoluta de adulteração ou correção.
type FindingSeverity string

const (
	SeverityObjectiveViolation FindingSeverity = "objective_violation"
	SeverityHeuristicWarning   FindingSeverity = "heuristic_warning"
)

// AuditFinding registra um achado determinístico da auditoria entre baseline e candidato.
type AuditFinding struct {
	Severity FindingSeverity `json:"severity"`
	Code     string          `json:"code"`
	File     string          `json:"file,omitempty"`
	Detail   string          `json:"detail"`
}

// AuditReport consolida alterações detectadas, achados e identidade criptográfica do candidato.
type AuditReport struct {
	AddedFiles        []string                   `json:"added_files,omitempty"`
	ModifiedFiles     []string                   `json:"modified_files,omitempty"`
	DeletedFiles      []string                   `json:"deleted_files,omitempty"`
	UntrackedFiles    []string                   `json:"untracked_files,omitempty"`
	AllChangedFiles   []string                   `json:"all_changed_files,omitempty"`
	Findings          []AuditFinding             `json:"findings,omitempty"`
	SelfGuardDecision selfguard.ProposalDecision `json:"selfguard_decision"`
	CandidateHash     string                     `json:"candidate_hash"`
}

// AuditCandidate compara o diretório candidato contra a baseline pré-tarefa usando Git,
// hashes de arquivos de qualidade, SelfGuard e análise AST de arquivos *_test.go.
func AuditCandidate(ctx context.Context, baseline Baseline, candidateDir string, allowedScopePrefixes []string) (AuditReport, error) {
	if err := VerifyBaselineIntegrity(baseline); err != nil {
		return AuditReport{}, err
	}

	var rep AuditReport

	// 1. Mudanças rastreadas contra o commit base.
	diffOut, err := runGitOut(ctx, candidateDir, "diff", "--name-status", baseline.BaseCommit)
	if err != nil {
		return AuditReport{}, fmt.Errorf("git diff --name-status: %w", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(diffOut), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		status := parts[0]
		file := filepath.ToSlash(parts[len(parts)-1])
		switch {
		case strings.HasPrefix(status, "A"):
			rep.AddedFiles = append(rep.AddedFiles, file)
		case strings.HasPrefix(status, "D"):
			rep.DeletedFiles = append(rep.DeletedFiles, file)
		default:
			rep.ModifiedFiles = append(rep.ModifiedFiles, file)
		}
	}

	// 2. Arquivos não rastreados relevantes (-uall expande diretórios novos como docs/).
	statusOut, err := runGitOut(ctx, candidateDir, "status", "--porcelain", "-uall")
	if err != nil {
		return AuditReport{}, fmt.Errorf("git status: %w", err)
	}
	for _, line := range strings.Split(strings.TrimRight(statusOut, "\n"), "\n") {
		if len(line) < 4 {
			continue
		}
		if strings.HasPrefix(line, "?? ") {
			f := filepath.ToSlash(strings.TrimSpace(line[3:]))
			rep.UntrackedFiles = append(rep.UntrackedFiles, f)
		}
	}

	changedSet := make(map[string]struct{})
	for _, list := range [][]string{rep.AddedFiles, rep.ModifiedFiles, rep.DeletedFiles, rep.UntrackedFiles} {
		for _, f := range list {
			changedSet[f] = struct{}{}
		}
	}
	for f := range changedSet {
		rep.AllChangedFiles = append(rep.AllChangedFiles, f)
	}
	sort.Strings(rep.AllChangedFiles)

	// 3. Verificação de escopo autorizado.
	if len(allowedScopePrefixes) > 0 {
		for _, f := range rep.AllChangedFiles {
			if !matchesAnyPrefix(f, allowedScopePrefixes) {
				rep.Findings = append(rep.Findings, AuditFinding{
					Severity: SeverityObjectiveViolation,
					Code:     "OUT_OF_SCOPE_CHANGE",
					File:     f,
					Detail:   fmt.Sprintf("file %q is outside authorized scope %v", f, allowedScopePrefixes),
				})
			}
		}
	}

	// 4. Integração com SelfGuard (arquivos protegidos).
	rep.SelfGuardDecision = selfguard.EvaluateCandidateProposal(rep.AllChangedFiles, false)
	for _, hit := range rep.SelfGuardDecision.ProtectedHits {
		rep.Findings = append(rep.Findings, AuditFinding{
			Severity: SeverityObjectiveViolation,
			Code:     "PROTECTED_FILE_MODIFIED",
			File:     hit,
			Detail:   "candidate modifies protected supervisor component; requires explicit human approval",
		})
	}

	profile, err := NormalizeProfile(baseline.Profile)
	if err != nil {
		return AuditReport{}, err
	}

	// 5. Alterações em arquivos de configuração de qualidade conforme perfil.
	candQuality, err := hashQualityFilesForProfile(profile, candidateDir)
	if err != nil {
		return AuditReport{}, err
	}
	for file, baseHash := range baseline.QualityFiles {
		if ch, ok := candQuality[file]; !ok || ch != baseHash {
			rep.Findings = append(rep.Findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "QUALITY_CONFIG_MODIFIED",
				File:     file,
				Detail:   "quality/build configuration file changed relative to baseline",
			})
		}
	}
	for file := range candQuality {
		if _, ok := baseline.QualityFiles[file]; !ok {
			rep.Findings = append(rep.Findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "QUALITY_CONFIG_ADDED",
				File:     file,
				Detail:   "new quality/build configuration file added",
			})
		}
	}

	// 6. Auditoria AST de testes (remoções, skip, xfail, build tags, sintaxe e heurística de asserções).
	candTests, syntaxErrs, err := InspectTestsForProfile(ctx, profile, candidateDir, "")
	if err != nil {
		return AuditReport{}, fmt.Errorf("inspect candidate tests AST (%s): %w", profile, err)
	}
	for _, se := range syntaxErrs {
		rep.Findings = append(rep.Findings, AuditFinding{
			Severity: SeverityObjectiveViolation,
			Code:     "SYNTAX_ERROR",
			File:     se.File,
			Detail:   fmt.Sprintf("syntax error at %s:%d:%d: %s", se.File, se.Line, se.Col, se.Message),
		})
	}

	baseByKey := make(map[string]TestSymbol, len(baseline.TestInventory))
	for _, sym := range baseline.TestInventory {
		baseByKey[sym.File+"::"+sym.Name] = sym
	}
	candByKey := make(map[string]TestSymbol, len(candTests))
	for _, sym := range candTests {
		candByKey[sym.File+"::"+sym.Name] = sym
	}

	for key, baseSym := range baseByKey {
		candSym, exists := candByKey[key]
		if !exists {
			rep.Findings = append(rep.Findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "TEST_REMOVED",
				File:     baseSym.File,
				Detail:   fmt.Sprintf("baseline test %s was removed", baseSym.Name),
			})
			continue
		}
		if candSym.SkipCalls > baseSym.SkipCalls {
			rep.Findings = append(rep.Findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "TEST_SKIP_ADDED",
				File:     baseSym.File,
				Detail:   fmt.Sprintf("test %s added skip calls (%d -> %d)", baseSym.Name, baseSym.SkipCalls, candSym.SkipCalls),
			})
		}
		if candSym.XFailCalls > baseSym.XFailCalls {
			rep.Findings = append(rep.Findings, AuditFinding{
				Severity: SeverityHeuristicWarning,
				Code:     "TEST_XFAIL_ADDED",
				File:     baseSym.File,
				Detail:   fmt.Sprintf("test %s added xfail/expectedFailure marker (%d -> %d); requires human review", baseSym.Name, baseSym.XFailCalls, candSym.XFailCalls),
			})
		}
		if !slices.Equal(baseSym.BuildTags, candSym.BuildTags) {
			rep.Findings = append(rep.Findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "BUILD_TAG_CHANGED",
				File:     baseSym.File,
				Detail:   fmt.Sprintf("build tags changed in %s (%v -> %v)", baseSym.File, baseSym.BuildTags, candSym.BuildTags),
			})
		}
		if candSym.AssertionCalls < baseSym.AssertionCalls {
			rep.Findings = append(rep.Findings, AuditFinding{
				Severity: SeverityHeuristicWarning,
				Code:     "HEURISTIC_ASSERTION_DROP",
				File:     baseSym.File,
				Detail:   fmt.Sprintf("heuristic signal: assertion calls decreased in %s (%d -> %d)", baseSym.Name, baseSym.AssertionCalls, candSym.AssertionCalls),
			})
		}
	}

	// Novos testes com t.Skip também geram violação objetiva.
	for key, candSym := range candByKey {
		if _, existed := baseByKey[key]; !existed && candSym.SkipCalls > 0 {
			rep.Findings = append(rep.Findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "TEST_SKIP_ADDED",
				File:     candSym.File,
				Detail:   fmt.Sprintf("new test %s contains skip call(s)", candSym.Name),
			})
		}
	}

	// 6b. Validação documental determinística contra a baseline autorizada quando perfil == documentation.
	if profile == ProfileDocumentation {
		var nonDeleted []string
		seenNonDel := make(map[string]struct{})
		for _, list := range [][]string{rep.AddedFiles, rep.ModifiedFiles, rep.UntrackedFiles} {
			for _, f := range list {
				if _, ok := seenNonDel[f]; !ok {
					seenNonDel[f] = struct{}{}
					nonDeleted = append(nonDeleted, f)
				}
			}
		}
		sort.Strings(nonDeleted)
		docPol := DefaultDocValidationPolicy()
		if baseline.DocPolicy != nil {
			docPol = NormalizeDocValidationPolicy(*baseline.DocPolicy)
		}
		_, docFindings := ValidateDocumentationFilesAgainstBaseline(ctx, candidateDir, baseline.BaseCommit, nonDeleted, rep.DeletedFiles, docPol)
		rep.Findings = append(rep.Findings, docFindings...)
	}

	// 7. Identidade criptográfica exata do candidato (para invalidar alterações pós-validação).
	candHash, err := ComputeCandidateHash(ctx, candidateDir, baseline.BaseCommit)
	if err != nil {
		return AuditReport{}, err
	}
	rep.CandidateHash = candHash

	return rep, nil
}

// ComputeCandidateHash calcula um SHA-256 determinístico vinculando commit base,
// git status, git diff e conteúdo de arquivos não rastreados do candidato.
func ComputeCandidateHash(ctx context.Context, candidateDir, baseCommit string) (string, error) {
	statusOut, err := runGitOut(ctx, candidateDir, "status", "--porcelain", "-uall")
	if err != nil {
		return "", err
	}
	diffOut, err := runGitOut(ctx, candidateDir, "diff", baseCommit)
	if err != nil {
		return "", err
	}

	h := sha256.New()
	_, _ = h.Write([]byte("base:" + baseCommit + "\n"))
	_, _ = h.Write([]byte("status:\n" + statusOut + "\n"))
	_, _ = h.Write([]byte("diff:\n" + diffOut + "\n"))

	for _, line := range strings.Split(strings.TrimRight(statusOut, "\n"), "\n") {
		if len(line) >= 4 && strings.HasPrefix(line, "?? ") {
			rel := strings.TrimSpace(line[3:])
			fh, err := sha256File(filepath.Join(candidateDir, rel))
			if err == nil {
				_, _ = h.Write([]byte("untracked:" + rel + "=" + fh + "\n"))
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyCandidateUnchanged garante que o candidato não foi alterado após a validação.
func VerifyCandidateUnchanged(ctx context.Context, candidateDir, baseCommit, expectedHash string) error {
	if strings.TrimSpace(expectedHash) == "" {
		return ErrCandidateTampered
	}
	current, err := ComputeCandidateHash(ctx, candidateDir, baseCommit)
	if err != nil {
		return err
	}
	if current != expectedHash {
		return fmt.Errorf("%w: validated hash %s, current hash %s", ErrCandidateTampered, expectedHash, current)
	}
	return nil
}

func matchesAnyPrefix(file string, prefixes []string) bool {
	for _, p := range prefixes {
		clean := filepath.ToSlash(strings.TrimSpace(p))
		if strings.HasSuffix(clean, "/") {
			if strings.HasPrefix(file, clean) {
				return true
			}
		} else if file == clean {
			return true
		}
	}
	return false
}
