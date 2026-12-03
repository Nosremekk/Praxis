package scheduler

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ProviderBinaryFingerprint registra a identidade verificável do executável do provedor
// (caminho resolvido, versão e SHA-256) para detectar atualizações ou rotações em disco
// durante uma sessão ativa (cenário real observado na Fase 2.2).
type ProviderBinaryFingerprint struct {
	ProviderID   string    `json:"provider_id"`
	ResolvedPath string    `json:"resolved_path"`
	Version      string    `json:"version"`
	BinarySHA256 string    `json:"binary_sha256"`
	ObservedAt   time.Time `json:"observed_at"`
}

// BinaryCheckResult relata se o executável do provedor permanece íntegro ou mudou.
type BinaryCheckResult struct {
	Consistent              bool                       `json:"consistent"`
	Changed                 bool                       `json:"changed"`
	Current                 ProviderBinaryFingerprint  `json:"current"`
	Previous                *ProviderBinaryFingerprint `json:"previous,omitempty"`
	SuspendNewInferences    bool                       `json:"suspend_new_inferences"`
	RequiresRevalidation    bool                       `json:"requires_revalidation"`
	RequiresReauthorization bool                       `json:"requires_reauthorization"`
	Reason                  string                     `json:"reason,omitempty"`
}

// InspectProviderBinary calcula caminho canônico e SHA-256 real do executável informado.
func InspectProviderBinary(providerID, binaryPath, version string, now time.Time) (ProviderBinaryFingerprint, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	resolved, err := filepath.EvalSymlinks(binaryPath)
	if err != nil {
		return ProviderBinaryFingerprint{}, fmt.Errorf("resolve provider binary %q: %w", binaryPath, err)
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return ProviderBinaryFingerprint{}, err
	}
	f, err := os.Open(abs)
	if err != nil {
		return ProviderBinaryFingerprint{}, fmt.Errorf("open provider binary %q: %w", abs, err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ProviderBinaryFingerprint{}, fmt.Errorf("hash provider binary %q: %w", abs, err)
	}
	return ProviderBinaryFingerprint{
		ProviderID:   strings.TrimSpace(providerID),
		ResolvedPath: abs,
		Version:      strings.TrimSpace(version),
		BinarySHA256: hex.EncodeToString(h.Sum(nil)),
		ObservedAt:   now.UTC(),
	}, nil
}

// VerifyProviderBinaryConsistency compara o binário atual com o último fingerprint conhecido.
// Se houver qualquer mudança de caminho resolvido, versão ou hash SHA-256, suspende novas
// inferências e exige revalidação e nova autorização.
func VerifyProviderBinaryConsistency(prev *ProviderBinaryFingerprint, curr ProviderBinaryFingerprint) BinaryCheckResult {
	if prev == nil || prev.BinarySHA256 == "" {
		return BinaryCheckResult{
			Consistent: true,
			Current:    curr,
			Reason:     "initial provider binary fingerprint recorded",
		}
	}
	if prev.BinarySHA256 == curr.BinarySHA256 && prev.ResolvedPath == curr.ResolvedPath && prev.Version == curr.Version {
		return BinaryCheckResult{
			Consistent: true,
			Current:    curr,
			Previous:   prev,
		}
	}
	return BinaryCheckResult{
		Consistent:              false,
		Changed:                 true,
		Current:                 curr,
		Previous:                prev,
		SuspendNewInferences:    true,
		RequiresRevalidation:    true,
		RequiresReauthorization: true,
		Reason: fmt.Sprintf("provider binary changed during active supervision (prev=%s@%s -> curr=%s@%s): suspending new inferences until revalidation and reauthorization",
			prev.Version, shortHex(prev.BinarySHA256), curr.Version, shortHex(curr.BinarySHA256)),
	}
}

// CheckDiskSpaceAvailable verifica deterministicamente o espaço livre no filesystem alvo (Linux statfs).
func CheckDiskSpaceAvailable(dir string, minFreeMB int64) (int64, error) {
	if minFreeMB <= 0 {
		return 0, nil
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, fmt.Errorf("statfs %q: %w", dir, err)
	}
	freeMB := int64(st.Bavail) * int64(st.Bsize) / (1024 * 1024)
	if freeMB < minFreeMB {
		return freeMB, fmt.Errorf("insufficient disk space in %q: %d MB free < minimum %d MB", dir, freeMB, minFreeMB)
	}
	return freeMB, nil
}

func shortHex(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
