package validator

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const DefaultMaxDocFileBytes int64 = 512 * 1024 // 512 KiB por arquivo Markdown

// DocValidationPolicy define a política documental controlada exclusivamente pelo supervisor.
type DocValidationPolicy struct {
	AllowedExtensions []string `json:"allowed_extensions,omitempty"`
	MaxFileBytes      int64    `json:"max_file_bytes,omitempty"`
	RequireTitle      bool     `json:"require_title"`
	RequiredSections  []string `json:"required_sections,omitempty"`
}

// DefaultDocValidationPolicy retorna a política padrão restrita a Markdown (.md).
func DefaultDocValidationPolicy() DocValidationPolicy {
	return DocValidationPolicy{
		AllowedExtensions: []string{".md"},
		MaxFileBytes:      DefaultMaxDocFileBytes,
		RequireTitle:      true,
	}
}

// NormalizeDocValidationPolicy preenche defaults seguros mantendo seções obrigatórias e limites explícitos.
func NormalizeDocValidationPolicy(p DocValidationPolicy) DocValidationPolicy {
	if len(p.AllowedExtensions) == 0 && p.MaxFileBytes == 0 && !p.RequireTitle && len(p.RequiredSections) == 0 {
		return DefaultDocValidationPolicy()
	}
	if len(p.AllowedExtensions) == 0 {
		p.AllowedExtensions = []string{".md"}
	}
	if p.MaxFileBytes <= 0 {
		p.MaxFileBytes = DefaultMaxDocFileBytes
	}
	return p
}

// DocValidationStats consolida as evidências estruturais da validação documental,
// separando integridade estrutural e referências verificadas de validação semântica.
type DocValidationStats struct {
	FilesChecked         int      `json:"files_checked"`
	ReferencesVerified   int      `json:"references_verified"`
	LocalLinksVerified   int      `json:"local_links_verified"`
	ViolationsCount      int      `json:"violations_count"`
	SemanticReviewNotice string   `json:"semantic_review_notice"`
	VerifiedReferences   []string `json:"verified_references,omitempty"`
}

var (
	mdLinkRe       = regexp.MustCompile(`!?\[[^\]]*\]\(([^)]+)\)`)
	inlineCodeRe   = regexp.MustCompile("`([^`\n]+)`")
	lineRangeHash  = regexp.MustCompile(`^(.+?)#L(\d+)(?:-L?(\d+))?$`)
	lineRangeColon = regexp.MustCompile(`^(.+?):(\d+)(?:-(\d+))?$`)
)

var knownRefExts = map[string]bool{
	".gml": true, ".yy": true, ".yyp": true,
	".go": true, ".py": true, ".md": true,
	".json": true, ".toml": true, ".yaml": true, ".yml": true,
	".txt": true, ".js": true, ".ts": true, ".sh": true, ".sql": true,
}

// ValidateDocumentationFiles aplica todas as regras determinísticas do perfil documentation
// sem vínculo de commit base (compatibilidade para testes diretos).
func ValidateDocumentationFiles(candidateDir string, changedFiles, deletedFiles []string, policy DocValidationPolicy) (DocValidationStats, []AuditFinding) {
	return ValidateDocumentationFilesAgainstBaseline(context.Background(), candidateDir, "", changedFiles, deletedFiles, policy)
}

// ValidateDocumentationFilesAgainstBaseline aplica todas as regras determinísticas do perfil documentation.
// Quando baseCommit é informado, links locais e referências a arquivos/linhas são verificados diretamente
// contra a árvore Git da baseline autorizada (ou contra arquivos .md alterados dentro do escopo),
// impedindo referências a arquivos ignorados, não rastreados ou adulterados.
func ValidateDocumentationFilesAgainstBaseline(ctx context.Context, candidateDir, baseCommit string, changedFiles, deletedFiles []string, policy DocValidationPolicy) (DocValidationStats, []AuditFinding) {
	policy = NormalizeDocValidationPolicy(policy)

	absRoot, err := filepath.Abs(candidateDir)
	if err != nil {
		return DocValidationStats{}, []AuditFinding{{
			Severity: SeverityObjectiveViolation,
			Code:     "DOC_INVALID_ROOT",
			Detail:   fmt.Sprintf("failed to resolve candidate dir: %v", err),
		}}
	}

	var baselineFiles map[string]struct{}
	if strings.TrimSpace(baseCommit) != "" {
		if treeOut, tErr := runGitOut(ctx, absRoot, "ls-tree", "-r", "--name-only", strings.TrimSpace(baseCommit)); tErr == nil {
			baselineFiles = make(map[string]struct{})
			for _, line := range strings.Split(strings.TrimSpace(treeOut), "\n") {
				f := filepath.ToSlash(strings.TrimSpace(line))
				if f != "" {
					baselineFiles[f] = struct{}{}
				}
			}
		}
	}
	changedDocSet := make(map[string]struct{}, len(changedFiles))
	for _, f := range changedFiles {
		changedDocSet[filepath.ToSlash(strings.TrimSpace(f))] = struct{}{}
	}

	stats := DocValidationStats{
		SemanticReviewNotice: "approved_technical comprova integridade estrutural e existência de referências na baseline; precisão arquitetural e aprovação editorial dependem de revisão humana",
	}
	var findings []AuditFinding

	// 1. Remoções não autorizadas são bloqueadas no perfil documental.
	for _, del := range deletedFiles {
		findings = append(findings, AuditFinding{
			Severity: SeverityObjectiveViolation,
			Code:     "DOC_UNAUTHORIZED_DELETION",
			File:     del,
			Detail:   fmt.Sprintf("file deletion %q is forbidden in documentation profile", del),
		})
	}

	if len(changedFiles) == 0 {
		findings = append(findings, AuditFinding{
			Severity: SeverityObjectiveViolation,
			Code:     "DOC_NO_CHANGES",
			Detail:   "no documentation files were created or modified",
		})
		stats.ViolationsCount = len(findings)
		return stats, findings
	}

	extAllowed := make(map[string]bool, len(policy.AllowedExtensions))
	for _, e := range policy.AllowedExtensions {
		extAllowed[strings.ToLower(strings.TrimSpace(e))] = true
	}

	for _, rel := range changedFiles {
		cleanRel := filepath.ToSlash(filepath.Clean(rel))
		if strings.HasPrefix(cleanRel, "../") || cleanRel == ".." || filepath.IsAbs(cleanRel) {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_PATH_ESCAPE",
				File:     rel,
				Detail:   fmt.Sprintf("changed path %q escapes workspace", rel),
			})
			continue
		}

		// Rejeita alterações em código-fonte, testes, recursos GameMaker, binários, configs etc.
		ext := strings.ToLower(filepath.Ext(cleanRel))
		if !extAllowed[ext] {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_NON_MARKDOWN_CHANGE",
				File:     cleanRel,
				Detail:   fmt.Sprintf("file %q (ext=%q) is forbidden in documentation profile; only %v allowed", cleanRel, ext, policy.AllowedExtensions),
			})
			continue
		}

		fullPath := filepath.Join(absRoot, filepath.FromSlash(cleanRel))
		info, lErr := os.Lstat(fullPath)
		if lErr != nil {
			// Se foi deletado, já reportado acima.
			if !os.IsNotExist(lErr) {
				findings = append(findings, AuditFinding{
					Severity: SeverityObjectiveViolation,
					Code:     "DOC_UNREADABLE_FILE",
					File:     cleanRel,
					Detail:   fmt.Sprintf("cannot lstat %q: %v", cleanRel, lErr),
				})
			}
			continue
		}

		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_SPECIAL_FILE_FORBIDDEN",
				File:     cleanRel,
				Detail:   fmt.Sprintf("symlink or non-regular file %q (mode=%s) is forbidden", cleanRel, info.Mode()),
			})
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_SPECIAL_FILE_FORBIDDEN",
				File:     cleanRel,
				Detail:   fmt.Sprintf("hardlink %q (nlink=%d) is forbidden", cleanRel, st.Nlink),
			})
			continue
		}
		if info.Size() > policy.MaxFileBytes {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_SIZE_LIMIT_EXCEEDED",
				File:     cleanRel,
				Detail:   fmt.Sprintf("file %q (%d bytes) exceeds limit %d bytes", cleanRel, info.Size(), policy.MaxFileBytes),
			})
			continue
		}

		raw, rErr := os.ReadFile(fullPath)
		if rErr != nil {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_UNREADABLE_FILE",
				File:     cleanRel,
				Detail:   fmt.Sprintf("read %q: %v", cleanRel, rErr),
			})
			continue
		}

		if bytes.IndexByte(raw, 0) >= 0 || isBinaryTextDisguised(raw) {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_BINARY_CONTENT_DISGUISED",
				File:     cleanRel,
				Detail:   fmt.Sprintf("file %q contains null bytes or binary content disguised as Markdown", cleanRel),
			})
			continue
		}
		if !utf8.Valid(raw) {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_INVALID_UTF8",
				File:     cleanRel,
				Detail:   fmt.Sprintf("file %q is not valid UTF-8", cleanRel),
			})
			continue
		}

		content := string(raw)
		if strings.TrimSpace(content) == "" {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_EMPTY_DOCUMENT",
				File:     cleanRel,
				Detail:   fmt.Sprintf("documentation file %q is empty", cleanRel),
			})
			continue
		}

		stats.FilesChecked++
		fFindings, refsOK, linksOK := validateMarkdownContent(ctx, absRoot, strings.TrimSpace(baseCommit), cleanRel, content, policy, baselineFiles, changedDocSet)
		findings = append(findings, fFindings...)
		stats.ReferencesVerified += len(refsOK)
		stats.VerifiedReferences = append(stats.VerifiedReferences, refsOK...)
		stats.LocalLinksVerified += linksOK
	}

	stats.ViolationsCount = len(findings)
	return stats, findings
}

func validateMarkdownContent(ctx context.Context, absRoot, baseCommit, relDocPath, content string, policy DocValidationPolicy, baselineFiles, changedDocSet map[string]struct{}) ([]AuditFinding, []string, int) {
	var findings []AuditFinding
	var verifiedRefs []string
	localLinksOK := 0

	lines := strings.Split(content, "\n")
	inFence := false
	fenceChar := byte(0)
	hasTitle := false
	headings := make([]string, 0, 16)
	seenRefs := make(map[string]bool)

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			ch := trimmed[0]
			if !inFence {
				inFence = true
				fenceChar = ch
			} else if ch == fenceChar {
				inFence = false
				fenceChar = 0
			}
			continue
		}
		if inFence {
			continue // ignora completamente blocos de código cercados
		}

		// Headings fora de blocos cercados.
		if strings.HasPrefix(trimmed, "# ") && len(strings.TrimSpace(trimmed[2:])) > 0 {
			hasTitle = true
			headings = append(headings, normalizeHeading(trimmed[2:]))
		} else if strings.HasPrefix(trimmed, "##") {
			hText := strings.TrimLeft(trimmed, "#")
			if strings.HasPrefix(hText, " ") && strings.TrimSpace(hText) != "" {
				headings = append(headings, normalizeHeading(hText))
			}
		}

		// Links Markdown [label](target) fora de blocos cercados.
		for _, m := range mdLinkRe.FindAllStringSubmatch(line, -1) {
			if len(m) < 2 {
				continue
			}
			target := strings.TrimSpace(m[1])
			// Remove título opcional após espaço: [text](path "title")
			if sp := strings.IndexAny(target, " \t"); sp > 0 {
				target = target[:sp]
			}
			target = strings.Trim(target, "<>")
			if target == "" || strings.HasPrefix(target, "#") ||
				strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") ||
				strings.HasPrefix(target, "mailto:") {
				continue // nunca acessa URLs externas
			}
			pathOnly, startLine, endLine, hasLines := parseRefPathAndLines(target)
			if q := strings.IndexByte(pathOnly, '?'); q >= 0 {
				pathOnly = pathOnly[:q]
			}
			if h := strings.IndexByte(pathOnly, '#'); h >= 0 {
				pathOnly = pathOnly[:h]
			}
			if pathOnly == "" {
				continue
			}
			// Resolve relativo ao diretório do .md (ou raiz do repo se começar por ./).
			resolved, ok := resolveLocalRepoPath(absRoot, filepath.Dir(relDocPath), pathOnly)
			if !ok {
				findings = append(findings, AuditFinding{
					Severity: SeverityObjectiveViolation,
					Code:     "DOC_LINK_ESCAPES_REPO",
					File:     relDocPath,
					Detail:   fmt.Sprintf("local link %q escapes repository root", target),
				})
				continue
			}
			inBase, relTarget, exists := verifyTargetExists(absRoot, resolved, baselineFiles, changedDocSet, true)
			if !exists {
				findings = append(findings, AuditFinding{
					Severity: SeverityObjectiveViolation,
					Code:     "DOC_BROKEN_LOCAL_LINK",
					File:     relDocPath,
					Detail:   fmt.Sprintf("local link target %q does not exist in authorized baseline", target),
				})
				continue
			}
			if hasLines {
				if err := verifyLineRangeAgainstBaseline(ctx, absRoot, baseCommit, relTarget, resolved, inBase, startLine, endLine); err != nil {
					findings = append(findings, AuditFinding{
						Severity: SeverityObjectiveViolation,
						Code:     "DOC_REF_INVALID_LINE_RANGE",
						File:     relDocPath,
						Detail:   fmt.Sprintf("link %q has invalid line range: %v", target, err),
					})
					continue
				}
			}
			localLinksOK++
		}

		// Referências inline em backticks (`objects/obj_player/Create_0.gml` ou `path/file.ext#L10-L20`).
		for _, m := range inlineCodeRe.FindAllStringSubmatch(line, -1) {
			if len(m) < 2 {
				continue
			}
			token := strings.TrimSpace(m[1])
			if !looksLikeRepoFileRef(token) {
				continue
			}
			pathOnly, startLine, endLine, hasLines := parseRefPathAndLines(token)
			resolved, ok := resolveLocalRepoPath(absRoot, ".", pathOnly)
			if !ok {
				findings = append(findings, AuditFinding{
					Severity: SeverityObjectiveViolation,
					Code:     "DOC_REF_ESCAPES_REPO",
					File:     relDocPath,
					Detail:   fmt.Sprintf("code reference %q escapes repository root", token),
				})
				continue
			}
			inBase, relTarget, exists := verifyTargetExists(absRoot, resolved, baselineFiles, changedDocSet, false)
			if !exists {
				findings = append(findings, AuditFinding{
					Severity: SeverityObjectiveViolation,
					Code:     "DOC_REF_FILE_NOT_FOUND",
					File:     relDocPath,
					Detail:   fmt.Sprintf("referenced file %q does not exist in authorized baseline", token),
				})
				continue
			}
			if hasLines {
				if err := verifyLineRangeAgainstBaseline(ctx, absRoot, baseCommit, relTarget, resolved, inBase, startLine, endLine); err != nil {
					findings = append(findings, AuditFinding{
						Severity: SeverityObjectiveViolation,
						Code:     "DOC_REF_INVALID_LINE_RANGE",
						File:     relDocPath,
						Detail:   fmt.Sprintf("referenced line range %q is invalid: %v", token, err),
					})
					continue
				}
			}
			if !seenRefs[token] {
				seenRefs[token] = true
				verifiedRefs = append(verifiedRefs, token)
			}
		}
	}

	if policy.RequireTitle && !hasTitle {
		findings = append(findings, AuditFinding{
			Severity: SeverityObjectiveViolation,
			Code:     "DOC_MISSING_TITLE",
			File:     relDocPath,
			Detail:   fmt.Sprintf("documentation file %q is missing a main '# Title' heading", relDocPath),
		})
	}

	for _, reqSec := range policy.RequiredSections {
		want := normalizeHeading(reqSec)
		if want == "" {
			continue
		}
		found := false
		for _, h := range headings {
			if strings.Contains(h, want) {
				found = true
				break
			}
		}
		if !found {
			findings = append(findings, AuditFinding{
				Severity: SeverityObjectiveViolation,
				Code:     "DOC_MISSING_REQUIRED_SECTION",
				File:     relDocPath,
				Detail:   fmt.Sprintf("documentation file %q is missing required section %q", relDocPath, reqSec),
			})
		}
	}

	return findings, verifiedRefs, localLinksOK
}

func looksLikeRepoFileRef(token string) bool {
	if token == "" || strings.ContainsAny(token, " \t\n\r*?[](){}<>") {
		return false
	}
	lower := strings.ToLower(token)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "example/") || strings.HasPrefix(lower, "path/to/") ||
		strings.HasPrefix(lower, "foo/") {
		return false
	}
	pathOnly, _, _, _ := parseRefPathAndLines(token)
	ext := strings.ToLower(filepath.Ext(pathOnly))
	if !knownRefExts[ext] {
		return false
	}
	// Exige separador de diretório ou extensão específica de projeto (.yyp) para evitar falsos positivos em nomes soltos.
	return strings.Contains(pathOnly, "/") || ext == ".yyp"
}

func parseRefPathAndLines(ref string) (pathOnly string, startLine, endLine int, hasLines bool) {
	if m := lineRangeHash.FindStringSubmatch(ref); len(m) >= 3 {
		s, _ := strconv.Atoi(m[2])
		e := s
		if len(m) >= 4 && m[3] != "" {
			e, _ = strconv.Atoi(m[3])
		}
		return m[1], s, e, true
	}
	if m := lineRangeColon.FindStringSubmatch(ref); len(m) >= 3 {
		s, _ := strconv.Atoi(m[2])
		e := s
		if len(m) >= 4 && m[3] != "" {
			e, _ = strconv.Atoi(m[3])
		}
		return m[1], s, e, true
	}
	return ref, 0, 0, false
}

func resolveLocalRepoPath(absRoot, relBaseDir, target string) (string, bool) {
	if filepath.IsAbs(target) {
		return "", false
	}
	var joined string
	if relBaseDir != "" && relBaseDir != "." && !strings.HasPrefix(target, "/") {
		// Primeiro tenta relativo ao diretório do documento; se não existir mas existir na raiz, usa a raiz.
		cand := filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(relBaseDir), filepath.FromSlash(target)))
		if isInsideDir(absRoot, cand) {
			if _, err := os.Stat(cand); err == nil {
				return cand, true
			}
		}
	}
	joined = filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(target)))
	if !isInsideDir(absRoot, joined) {
		return "", false
	}
	return joined, true
}

func isInsideDir(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func verifyTargetExists(absRoot, resolved string, baselineFiles, changedDocSet map[string]struct{}, allowDir bool) (inBaseline bool, relSlash string, exists bool) {
	rel, err := filepath.Rel(absRoot, resolved)
	if err != nil {
		return false, "", false
	}
	relSlash = filepath.ToSlash(filepath.Clean(rel))
	if baselineFiles != nil {
		if _, ok := baselineFiles[relSlash]; ok {
			return true, relSlash, true
		}
		if allowDir {
			prefix := strings.TrimSuffix(relSlash, "/") + "/"
			for f := range baselineFiles {
				if strings.HasPrefix(f, prefix) {
					return true, relSlash, true
				}
			}
		}
		if _, ok := changedDocSet[relSlash]; ok && strings.EqualFold(filepath.Ext(relSlash), ".md") {
			return false, relSlash, true
		}
		return false, relSlash, false
	}
	st, statErr := os.Stat(resolved)
	if statErr != nil {
		return false, relSlash, false
	}
	if !allowDir && st.IsDir() {
		return false, relSlash, false
	}
	return false, relSlash, true
}

func verifyLineRangeAgainstBaseline(ctx context.Context, absRoot, baseCommit, relSlash, fullPath string, inBaseline bool, startLine, endLine int) error {
	if startLine <= 0 || endLine < startLine {
		return fmt.Errorf("invalid range %d-%d", startLine, endLine)
	}
	var raw []byte
	var err error
	if inBaseline && baseCommit != "" && relSlash != "" {
		var out string
		out, err = runGitOut(ctx, absRoot, "show", baseCommit+":"+relSlash)
		raw = []byte(out)
	} else {
		raw, err = os.ReadFile(fullPath)
	}
	if err != nil {
		return err
	}
	totalLines := bytes.Count(raw, []byte("\n"))
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		totalLines++
	}
	if endLine > totalLines {
		return fmt.Errorf("line %d exceeds file length (%d lines)", endLine, totalLines)
	}
	return nil
}

func isBinaryTextDisguised(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	sample := raw
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	ctrl := 0
	for _, b := range sample {
		if b == 0 {
			return true
		}
		if b < 0x20 && b != '\n' && b != '\r' && b != '\t' {
			ctrl++
		}
	}
	return float64(ctrl)/float64(len(sample)) > 0.10
}

func normalizeHeading(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

// runDocumentationValidation executa a validação determinística do perfil documentation
// sem compilar nem executar o projeto alvo.
func runDocumentationValidation(ctx context.Context, candidateDir string, opts RunOptions) (TestRunSummary, error) {
	start := time.Now()
	pol := opts.DocPolicy
	if len(pol.AllowedExtensions) == 0 && pol.MaxFileBytes == 0 && !pol.RequireTitle && len(pol.RequiredSections) == 0 {
		pol = DefaultDocValidationPolicy()
	}

	// Lista arquivos alterados/adicionados/removidos contra baseline ou git status.
	changed, deleted := listCandidateDocChanges(ctx, candidateDir, opts.BaseCommit)
	stats, findings := ValidateDocumentationFilesAgainstBaseline(ctx, candidateDir, opts.BaseCommit, changed, deleted, pol)

	summary := TestRunSummary{
		Executed:     stats.FilesChecked,
		FormatStatus: CheckNotExecuted,
		VetStatus:    CheckPassed,
		VetOK:        true,
		TestStatus:   CheckPassed,
		RaceStatus:   CheckNotExecuted,
		BuildStatus:  CheckNotExecuted,
		Duration:     time.Since(start),
		DocStats:     &stats,
	}
	if len(findings) > 0 {
		summary.VetStatus = CheckFailed
		summary.VetOK = false
		summary.TestStatus = CheckFailed
		summary.Failed = len(findings)
		summary.ExitCode = 1
		var msgs []string
		for _, f := range findings {
			msgs = append(msgs, fmt.Sprintf("[%s] %s: %s", f.Code, f.File, f.Detail))
		}
		summary.FailureDiagnostics = []TestFailureDiagnostic{{
			Package: "documentation",
			Key:     "documentation::validate",
			Output:  strings.Join(msgs, "\n"),
		}}
	} else {
		summary.Passed = stats.FilesChecked
		summary.ExitCode = 0
	}
	return summary, nil
}

func listCandidateDocChanges(ctx context.Context, candidateDir, baseCommit string) (changed, deleted []string) {
	seen := make(map[string]bool)
	delSeen := make(map[string]bool)
	if baseCommit != "" {
		if out, err := runGitOut(ctx, candidateDir, "diff", "--name-status", baseCommit); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
				parts := strings.Fields(line)
				if len(parts) < 2 {
					continue
				}
				f := filepath.ToSlash(parts[len(parts)-1])
				if strings.HasPrefix(parts[0], "D") {
					if !delSeen[f] {
						delSeen[f] = true
						deleted = append(deleted, f)
					}
				} else if !seen[f] {
					seen[f] = true
					changed = append(changed, f)
				}
			}
		}
	}
	if out, err := runGitOut(ctx, candidateDir, "status", "--porcelain", "-uall"); err == nil {
		for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if len(line) < 4 {
				continue
			}
			xy := line[:2]
			f := filepath.ToSlash(strings.TrimSpace(line[3:]))
			if strings.HasPrefix(line, "?? ") {
				if !seen[f] {
					seen[f] = true
					changed = append(changed, f)
				}
			} else if baseCommit == "" {
				if strings.Contains(xy, "D") {
					if !delSeen[f] {
						delSeen[f] = true
						deleted = append(deleted, f)
					}
				} else if !seen[f] {
					seen[f] = true
					changed = append(changed, f)
				}
			}
		}
	}
	return changed, deleted
}
