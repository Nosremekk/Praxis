package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	EnvConfigDir     = "PRAXIS_CONFIG_DIR"
	EnvXDGConfigHome = "XDG_CONFIG_HOME"
	EnvXDGDataHome   = "XDG_DATA_HOME"
	EnvXDGStateHome  = "XDG_STATE_HOME"
)

// AppPaths define a estrutura persistente do Praxis seguindo a XDG Base Directory Specification,
// preservando compatibilidade com perfis autenticados e ledgers já existentes em ~/.local/share/praxis.
type AppPaths struct {
	ConfigDir          string `json:"config_dir"`
	DataDir            string `json:"data_dir"`
	StateDir           string `json:"state_dir"`
	DBPath             string `json:"db_path"`
	WorktreesDir       string `json:"worktrees_dir"`
	EvidenceDir        string `json:"evidence_dir"`
	ReportsDir         string `json:"reports_dir"`
	ProfilesDir        string `json:"profiles_dir"`
	ApprovalLedgerPath string `json:"approval_ledger_path"`
}

// ResolveAppPaths calcula deterministicamente os diretórios persistentes XDG sem depender de /tmp.
// Quando cfg.DataDir ou PRAXIS_DATA_DIR é configurado explicitamente (diferente do fallback ".praxis"),
// respeita o caminho explícito.
func ResolveAppPaths(cfg Config, getenv func(string) string) AppPaths {
	if getenv == nil {
		getenv = os.Getenv
	}
	home := strings.TrimSpace(getenv("HOME"))
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}

	configDir := strings.TrimSpace(getenv(EnvConfigDir))
	if configDir == "" {
		if xdgCfg := strings.TrimSpace(getenv(EnvXDGConfigHome)); xdgCfg != "" {
			configDir = filepath.Join(xdgCfg, "praxis")
		} else if home != "" {
			configDir = filepath.Join(home, ".config", "praxis")
		} else {
			configDir = ".praxis/config"
		}
	}

	dataDir := strings.TrimSpace(getenv(EnvDataDir))
	if dataDir == "" {
		if strings.TrimSpace(cfg.DataDir) != "" && strings.TrimSpace(cfg.DataDir) != ".praxis" {
			dataDir = strings.TrimSpace(cfg.DataDir)
		} else if xdgData := strings.TrimSpace(getenv(EnvXDGDataHome)); xdgData != "" {
			dataDir = filepath.Join(xdgData, "praxis")
		} else if home != "" {
			dataDir = filepath.Join(home, ".local", "share", "praxis")
		} else {
			dataDir = ".praxis"
		}
	}

	stateDir := ""
	if xdgState := strings.TrimSpace(getenv(EnvXDGStateHome)); xdgState != "" {
		stateDir = filepath.Join(xdgState, "praxis")
	} else if home != "" {
		stateDir = filepath.Join(home, ".local", "state", "praxis")
	} else {
		stateDir = filepath.Join(dataDir, "state")
	}

	dataDir = filepath.Clean(dataDir)
	configDir = filepath.Clean(configDir)
	stateDir = filepath.Clean(stateDir)

	return AppPaths{
		ConfigDir:          configDir,
		DataDir:            dataDir,
		StateDir:           stateDir,
		DBPath:             filepath.Join(dataDir, "praxis.db"),
		WorktreesDir:       filepath.Join(dataDir, "worktrees"),
		EvidenceDir:        filepath.Join(dataDir, "evidence"),
		ReportsDir:         filepath.Join(dataDir, "reports"),
		ProfilesDir:        filepath.Join(dataDir, "profiles"),
		ApprovalLedgerPath: filepath.Join(dataDir, "approvals", "promotion-ledger.json"),
	}
}

// EnsureDirs cria os diretórios persistentes com permissões restritivas 0700.
func (p AppPaths) EnsureDirs() error {
	dirs := []string{
		p.ConfigDir,
		p.DataDir,
		p.StateDir,
		p.WorktreesDir,
		p.EvidenceDir,
		p.ReportsDir,
		p.ProfilesDir,
		filepath.Dir(p.ApprovalLedgerPath),
	}
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create persistent dir %q: %w", d, err)
		}
		_ = os.Chmod(d, 0o700)
	}
	return nil
}
