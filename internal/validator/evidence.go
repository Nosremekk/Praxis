package validator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const DefaultMaxEvidenceLogBytes = 128 * 1024 // 128 KiB

// EvidenceManifest registra todos os artefatos salvos no bundle e seus hashes SHA-256.
type EvidenceManifest struct {
	RunID         string            `json:"run_id"`
	TaskID        string            `json:"task_id"`
	Profile       ValidationProfile `json:"profile,omitempty"`
	BaseCommit    string            `json:"base_commit"`
	CandidateHash string            `json:"candidate_hash"`
	Verdict       Verdict           `json:"verdict"`
	Simulated     bool              `json:"simulated"`
	CreatedAt     time.Time         `json:"created_at"`
	Files         map[string]string `json:"files"`
	ManifestHash  string            `json:"manifest_hash"`
}

// SavedBundle retorna o diretório e o manifesto íntegro gravados fora do workspace do agente.
type SavedBundle struct {
	RunDir   string
	Manifest EvidenceManifest
}

// SaveEvidenceBundle persiste baseline, relatório JSON/Markdown, logs sanitizados com limite
// e manifesto assinado com SHA-256 sob permissões 0700/0600 fora do workspace do candidato.
func SaveEvidenceBundle(evidenceRoot string, report ValidationReport, baseline Baseline, maxLogBytes int) (SavedBundle, error) {
	if strings.TrimSpace(evidenceRoot) == "" || strings.TrimSpace(report.RunID) == "" {
		return SavedBundle{}, fmt.Errorf("%w: evidenceRoot and runID are required", ErrEvidenceCorrupted)
	}
	if maxLogBytes <= 0 {
		maxLogBytes = DefaultMaxEvidenceLogBytes
	}

	runDir := filepath.Join(evidenceRoot, report.RunID)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return SavedBundle{}, fmt.Errorf("create evidence run dir: %w", err)
	}

	baseJSON, err := json.MarshalIndent(baseline, "", "  ")
	if err != nil {
		return SavedBundle{}, err
	}
	repJSON, err := RenderJSON(report)
	if err != nil {
		return SavedBundle{}, err
	}
	repMD, err := RenderMarkdown(report)
	if err != nil {
		return SavedBundle{}, err
	}

	var logBuilder strings.Builder
	if report.CandidateRun != nil {
		for _, c := range report.CandidateRun.Commands {
			fmt.Fprintf(&logBuilder, "=== CMD: %s (exit=%d dur=%v) ===\n", c.Command, c.ExitCode, c.Duration)
			if c.Stdout != "" {
				logBuilder.WriteString("--- STDOUT ---\n")
				logBuilder.WriteString(c.Stdout)
				logBuilder.WriteString("\n")
			}
			if c.Stderr != "" {
				logBuilder.WriteString("--- STDERR ---\n")
				logBuilder.WriteString(c.Stderr)
				logBuilder.WriteString("\n")
			}
		}
	}
	logBytes := []byte(logBuilder.String())
	if len(logBytes) > maxLogBytes {
		logBytes = append(logBytes[:maxLogBytes], []byte("\n[TRUNCATED BY EVIDENCE SIZE LIMIT]\n")...)
	}

	artifacts := map[string][]byte{
		"baseline.json": baseJSON,
		"report.json":   repJSON,
		"report.md":     []byte(repMD),
		"commands.log":  logBytes,
	}

	fileHashes := make(map[string]string, len(artifacts))
	for name, data := range artifacts {
		target := filepath.Join(runDir, name)
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return SavedBundle{}, fmt.Errorf("write evidence %s: %w", name, err)
		}
		sum := sha256.Sum256(data)
		fileHashes[name] = hex.EncodeToString(sum[:])
	}

	simulated := report.CandidateRun != nil && report.CandidateRun.Simulated
	manifest := EvidenceManifest{
		RunID:         report.RunID,
		TaskID:        report.TaskID,
		Profile:       baseline.Profile,
		BaseCommit:    report.BaseCommit,
		CandidateHash: report.Audit.CandidateHash,
		Verdict:       report.Comparison.Verdict,
		Simulated:     simulated,
		CreatedAt:     time.Now().UTC(),
		Files:         fileHashes,
	}
	manifest.ManifestHash = computeManifestHash(manifest)

	mBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return SavedBundle{}, err
	}
	if err := os.WriteFile(filepath.Join(runDir, "manifest.json"), mBytes, 0o600); err != nil {
		return SavedBundle{}, err
	}

	return SavedBundle{RunDir: runDir, Manifest: manifest}, nil
}

// VerifyEvidenceBundle revalida todos os hashes SHA-256 do bundle salvo em disco,
// detectando qualquer corrupção ou adulteração posterior.
func VerifyEvidenceBundle(runDir string) (EvidenceManifest, error) {
	raw, err := os.ReadFile(filepath.Join(runDir, "manifest.json"))
	if err != nil {
		return EvidenceManifest{}, fmt.Errorf("%w: read manifest: %v", ErrEvidenceCorrupted, err)
	}
	var m EvidenceManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return EvidenceManifest{}, fmt.Errorf("%w: parse manifest: %v", ErrEvidenceCorrupted, err)
	}
	if m.ManifestHash == "" || m.ManifestHash != computeManifestHash(m) {
		return EvidenceManifest{}, fmt.Errorf("%w: manifest hash mismatch", ErrEvidenceCorrupted)
	}

	for name, wantHash := range m.Files {
		gotHash, err := sha256File(filepath.Join(runDir, name))
		if err != nil {
			return EvidenceManifest{}, fmt.Errorf("%w: missing artifact %s", ErrEvidenceCorrupted, name)
		}
		if gotHash != wantHash {
			return EvidenceManifest{}, fmt.Errorf("%w: artifact %s modified (want %s, got %s)", ErrEvidenceCorrupted, name, wantHash, gotHash)
		}
	}
	return m, nil
}

// VerifyEvidenceBundleAgainst revalida todos os artefatos do bundle E exige que o
// ManifestHash corresponda exatamente à referência confiável mantida separadamente
// pelo supervisor (ex.: SQLite validation_runs), impedindo substituição conjunta
// de conteúdo + manifest.json.
func VerifyEvidenceBundleAgainst(runDir, expectedManifestHash string) (EvidenceManifest, error) {
	m, err := VerifyEvidenceBundle(runDir)
	if err != nil {
		return EvidenceManifest{}, err
	}
	if strings.TrimSpace(expectedManifestHash) == "" || m.ManifestHash != expectedManifestHash {
		return EvidenceManifest{}, fmt.Errorf("%w: manifest hash %s does not match supervisor reference %s", ErrEvidenceCorrupted, m.ManifestHash, expectedManifestHash)
	}
	return m, nil
}

func computeManifestHash(m EvidenceManifest) string {
	h := sha256.New()
	_, _ = h.Write([]byte(m.RunID + "|" + m.TaskID + "|" + m.BaseCommit + "|" + m.CandidateHash + "|" + string(m.Verdict) + "\n"))
	if m.Profile != "" {
		_, _ = h.Write([]byte("profile=" + string(m.Profile) + "\n"))
	}
	keys := make([]string, 0, len(m.Files))
	for k := range m.Files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		_, _ = h.Write([]byte(k + "=" + m.Files[k] + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}
