// Package selfguard implementa mecanismos iniciais de proteção para o Project Self,
// registrando hashes e proveniência de componentes críticos e bloqueando modificações
// ou promoções autônomas sem aprovação humana explícita.
package selfguard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ProtectedPrefixes define os caminhos críticos do supervisor que nunca podem ter
// políticas alteradas ou ser promovidos autonomamente sem aprovação humana.
var ProtectedPrefixes = []string{
	"AGENTS.md",
	"Makefile",
	"docs/architecture/security-model.md",
	"docs/architecture/self-development.md",
	"internal/authz/",
	"internal/isolation/",
	"internal/provider/safety.go",
	"internal/provider/safety_test.go",
	"internal/selfguard/",
	"internal/tools/executor.go",
	"internal/validator/",
}

// ComponentRecord registra hash SHA-256 e proveniência de um arquivo protegido.
type ComponentRecord struct {
	RelPath string `json:"rel_path"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

// Manifest representa o snapshot íntegro dos componentes críticos do supervisor.
type Manifest struct {
	RootDir     string            `json:"root_dir"`
	GeneratedAt time.Time         `json:"generated_at"`
	Components  []ComponentRecord `json:"components"`
}

// ProposalDecision descreve se uma proposta candidata toca arquivos críticos e pode ser promovida.
type ProposalDecision struct {
	ProposalAllowedInIsolation bool     `json:"proposal_allowed_in_isolation"`
	TouchesProtected           bool     `json:"touches_protected"`
	ProtectedHits              []string `json:"protected_hits,omitempty"`
	PromotionAllowed           bool     `json:"promotion_allowed"`
	RequiresHumanApproval      bool     `json:"requires_human_approval"`
	Reason                     string   `json:"reason"`
}

// IsProtectedPath informa se o caminho relativo pertence ao núcleo crítico protegido.
func IsProtectedPath(relPath string) bool {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relPath)))
	clean = strings.TrimPrefix(clean, "./")
	for _, prefix := range ProtectedPrefixes {
		if strings.HasSuffix(prefix, "/") {
			if strings.HasPrefix(clean, prefix) {
				return true
			}
		} else if clean == prefix {
			return true
		}
	}
	return false
}

// EvaluateCandidateProposal permite que versões candidatas proponham alterações em ambiente
// isolado, mas bloqueia qualquer promoção ou alteração de políticas ativas sem aprovação humana.
func EvaluateCandidateProposal(changedPaths []string, hasHumanApproval bool) ProposalDecision {
	var hits []string
	for _, p := range changedPaths {
		if IsProtectedPath(p) {
			hits = append(hits, filepath.ToSlash(filepath.Clean(p)))
		}
	}
	sort.Strings(hits)

	if len(hits) > 0 {
		if !hasHumanApproval {
			return ProposalDecision{
				ProposalAllowedInIsolation: true,
				TouchesProtected:           true,
				ProtectedHits:              hits,
				PromotionAllowed:           false,
				RequiresHumanApproval:      true,
				Reason:                     fmt.Sprintf("proposal modifies %d protected supervisor component(s); autonomous promotion blocked", len(hits)),
			}
		}
		return ProposalDecision{
			ProposalAllowedInIsolation: true,
			TouchesProtected:           true,
			ProtectedHits:              hits,
			PromotionAllowed:           true,
			RequiresHumanApproval:      false,
			Reason:                     "protected component changes explicitly approved by human operator",
		}
	}

	if !hasHumanApproval {
		return ProposalDecision{
			ProposalAllowedInIsolation: true,
			TouchesProtected:           false,
			PromotionAllowed:           false,
			RequiresHumanApproval:      true,
			Reason:                     "candidate promotion always requires explicit human approval in Project Self",
		}
	}

	return ProposalDecision{
		ProposalAllowedInIsolation: true,
		TouchesProtected:           false,
		PromotionAllowed:           true,
		RequiresHumanApproval:      false,
		Reason:                     "candidate approved for controlled promotion",
	}
}

// Snapshot calcula hashes SHA-256 de todos os arquivos críticos presentes em rootDir.
func Snapshot(rootDir string) (Manifest, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return Manifest{}, err
	}

	var records []ComponentRecord
	err = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(absRoot, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if !IsProtectedPath(relSlash) {
			return nil
		}
		sum, size, err := hashFile(path)
		if err != nil {
			return err
		}
		records = append(records, ComponentRecord{
			RelPath: relSlash,
			SHA256:  sum,
			Size:    size,
		})
		return nil
	})
	if err != nil {
		return Manifest{}, err
	}

	sort.Slice(records, func(i, j int) bool { return records[i].RelPath < records[j].RelPath })
	return Manifest{
		RootDir:     absRoot,
		GeneratedAt: time.Now().UTC(),
		Components:  records,
	}, nil
}

// VerifyActiveIntegrity compara o estado atual em rootDir contra um Manifest baseline
// e retorna a lista de arquivos protegidos alterados, removidos ou adicionados.
func VerifyActiveIntegrity(rootDir string, baseline Manifest) ([]string, error) {
	current, err := Snapshot(rootDir)
	if err != nil {
		return nil, err
	}

	baseMap := make(map[string]string, len(baseline.Components))
	for _, c := range baseline.Components {
		baseMap[c.RelPath] = c.SHA256
	}
	currMap := make(map[string]string, len(current.Components))
	for _, c := range current.Components {
		currMap[c.RelPath] = c.SHA256
	}

	var drifts []string
	for p, h := range baseMap {
		if ch, ok := currMap[p]; !ok {
			drifts = append(drifts, "deleted:"+p)
		} else if ch != h {
			drifts = append(drifts, "modified:"+p)
		}
	}
	for p := range currMap {
		if _, ok := baseMap[p]; !ok {
			drifts = append(drifts, "added:"+p)
		}
	}
	sort.Strings(drifts)
	return drifts, nil
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
