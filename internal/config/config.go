// Package config define a estrutura mínima de configuração e sua validação determinística.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"praxis/internal/logging"
)

const (
	EnvLogLevel     = "PRAXIS_LOG_LEVEL"
	EnvLogFormat    = "PRAXIS_LOG_FORMAT"
	EnvWorkspaceDir = "PRAXIS_WORKSPACE_DIR"
	EnvDataDir      = "PRAXIS_DATA_DIR"
)

// Config reúne os parâmetros fundacionais mínimos do Praxis na Fase 1.0.
type Config struct {
	LogLevel     string `json:"log_level"`
	LogFormat    string `json:"log_format"`
	WorkspaceDir string `json:"workspace_dir"`
	DataDir      string `json:"data_dir"`
}

// Default retorna a configuração padrão segura do Praxis.
func Default() Config {
	return Config{
		LogLevel:     logging.LevelInfo,
		LogFormat:    logging.FormatText,
		WorkspaceDir: ".",
		DataDir:      ".praxis",
	}
}

// Load carrega a configuração a partir dos valores padrão, mescla opcionalmente um arquivo JSON,
// aplica sobrescritas das variáveis de ambiente PRAXIS_* e valida o resultado final.
func Load(path string, getenv func(string) string) (Config, error) {
	cfg := Default()

	if strings.TrimSpace(path) != "" {
		loaded, err := loadFile(path)
		if err != nil {
			return Config{}, err
		}
		cfg = loaded
	}

	cfg.ApplyEnv(getenv)

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func loadFile(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open config file %q: %w", path, err)
	}
	defer f.Close()

	cfg := Default()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()

	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config file %q: %w", path, err)
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("decode config file %q: unexpected trailing content", path)
	}

	return cfg, nil
}

// ApplyEnv aplica sobrescritas explícitas a partir da função leitora de variáveis de ambiente.
func (c *Config) ApplyEnv(getenv func(string) string) {
	if getenv == nil {
		return
	}
	if v := strings.TrimSpace(getenv(EnvLogLevel)); v != "" {
		c.LogLevel = v
	}
	if v := strings.TrimSpace(getenv(EnvLogFormat)); v != "" {
		c.LogFormat = v
	}
	if v := strings.TrimSpace(getenv(EnvWorkspaceDir)); v != "" {
		c.WorkspaceDir = v
	}
	if v := strings.TrimSpace(getenv(EnvDataDir)); v != "" {
		c.DataDir = v
	}
}

// Validate verifica invariantes básicas e normaliza restrições dos campos de configuração.
func (c Config) Validate() error {
	if _, err := logging.ParseLevel(c.LogLevel); err != nil {
		return fmt.Errorf("config validation: %w", err)
	}
	if _, err := logging.NormalizeFormat(c.LogFormat); err != nil {
		return fmt.Errorf("config validation: %w", err)
	}
	if err := validatePathField("workspace_dir", c.WorkspaceDir); err != nil {
		return err
	}
	if err := validatePathField("data_dir", c.DataDir); err != nil {
		return err
	}
	return nil
}

func validatePathField(name, val string) error {
	if strings.TrimSpace(val) == "" {
		return fmt.Errorf("config validation: %s cannot be empty", name)
	}
	if strings.ContainsRune(val, '\x00') {
		return fmt.Errorf("config validation: %s contains invalid null byte", name)
	}
	return nil
}
