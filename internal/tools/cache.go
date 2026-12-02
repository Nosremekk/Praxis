package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const ToolCacheSchemaVersion = "praxis.tool_cache.v1"

// ToolCacheKeyInputs reúne todos os componentes determinísticos que determinam a validade de uma entrada em cache.
// Qualquer mudança de projeto, baseline/hashes, ferramenta, versão, parâmetros ou schema invalida a chave automaticamente.
type ToolCacheKeyInputs struct {
	ProjectID         string `json:"project_id"`
	BaselineCommit    string `json:"baseline_commit"`
	WorkingTreeDigest string `json:"working_tree_digest,omitempty"`
	ToolID            string `json:"tool_id"`
	ToolVersion       string `json:"tool_version"`
	ParamsJSON        string `json:"params_json"`
	ConfigHash        string `json:"config_hash,omitempty"`
	SchemaVersion     string `json:"schema_version"`
}

// ToolCacheEntry representa um resultado determinístico persistido em disco,
// explicitamente distinguido do cache de tokens do provedor de IA.
type ToolCacheEntry struct {
	CacheKind string             `json:"cache_kind"` // sempre "local_deterministic_tool_cache"
	Key       string             `json:"key"`
	Inputs    ToolCacheKeyInputs `json:"inputs"`
	StoredAt  time.Time          `json:"stored_at"`
	Payload   json.RawMessage    `json:"payload"`
}

// ToolCache implementa cache determinístico persistente isolado por projeto sob permissões 0700/0600.
type ToolCache struct {
	rootDir string
}

// NewToolCache cria ou abre um cache determinístico persistente em rootDir.
func NewToolCache(rootDir string) (*ToolCache, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, fmt.Errorf("tool cache rootDir cannot be empty")
	}
	if err := os.MkdirAll(rootDir, 0o700); err != nil {
		return nil, fmt.Errorf("create tool cache dir: %w", err)
	}
	return &ToolCache{rootDir: filepath.Clean(rootDir)}, nil
}

// ComputeCacheKey gera a chave SHA-256 canônica a partir dos parâmetros do projeto, baseline e ferramenta.
func ComputeCacheKey(in ToolCacheKeyInputs) string {
	if in.SchemaVersion == "" {
		in.SchemaVersion = ToolCacheSchemaVersion
	}
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (c *ToolCache) entryPath(projectID, key string) string {
	safeProj := sanitizeCacheSegment(projectID)
	return filepath.Join(c.rootDir, safeProj, key+".json")
}

// Get busca uma entrada válida no cache do projeto. Qualquer divergência de projeto, baseline,
// versão da ferramenta ou schema é tratada como cache miss (fail-closed).
func (c *ToolCache) Get(in ToolCacheKeyInputs, dst any) (bool, error) {
	if c == nil || strings.TrimSpace(in.ProjectID) == "" || strings.TrimSpace(in.BaselineCommit) == "" {
		return false, nil
	}
	if in.SchemaVersion == "" {
		in.SchemaVersion = ToolCacheSchemaVersion
	}
	key := ComputeCacheKey(in)
	raw, err := os.ReadFile(c.entryPath(in.ProjectID, key))
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	var entry ToolCacheEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return false, nil // entrada corrompida -> cache miss seguro
	}
	if entry.CacheKind != "local_deterministic_tool_cache" ||
		entry.Key != key ||
		entry.Inputs.ProjectID != in.ProjectID ||
		entry.Inputs.BaselineCommit != in.BaselineCommit ||
		entry.Inputs.WorkingTreeDigest != in.WorkingTreeDigest ||
		entry.Inputs.ToolID != in.ToolID ||
		entry.Inputs.ToolVersion != in.ToolVersion ||
		entry.Inputs.SchemaVersion != in.SchemaVersion {
		return false, nil
	}
	if err := json.Unmarshal(entry.Payload, dst); err != nil {
		return false, nil
	}
	return true, nil
}

// Put grava atomicamente uma entrada determinística no diretório isolado do projeto.
func (c *ToolCache) Put(in ToolCacheKeyInputs, value any) error {
	if c == nil || strings.TrimSpace(in.ProjectID) == "" || strings.TrimSpace(in.BaselineCommit) == "" {
		return nil
	}
	if in.SchemaVersion == "" {
		in.SchemaVersion = ToolCacheSchemaVersion
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	key := ComputeCacheKey(in)
	entry := ToolCacheEntry{
		CacheKind: "local_deterministic_tool_cache",
		Key:       key,
		Inputs:    in,
		StoredAt:  time.Now().UTC(),
		Payload:   payload,
	}
	raw, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	path := c.entryPath(in.ProjectID, key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func sanitizeCacheSegment(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "default"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
