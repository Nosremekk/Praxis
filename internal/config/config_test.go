package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfigIsValid(t *testing.T) {
	t.Parallel()

	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected default config to be valid, got: %v", err)
	}
}

func TestLoadFromFileAndEnvPrecedence(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "praxis.json")
	content := `{
  "log_level": "warn",
  "log_format": "json",
  "workspace_dir": "/tmp/ws-from-file",
  "data_dir": "/tmp/data-from-file"
}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	env := map[string]string{
		EnvLogLevel: "debug",
		EnvDataDir:  "/tmp/data-from-env",
	}
	getenv := func(k string) string { return env[k] }

	cfg, err := Load(cfgPath, getenv)
	if err != nil {
		t.Fatalf("unexpected load error: %v", err)
	}

	if cfg.LogLevel != "debug" {
		t.Errorf("expected env override LogLevel=debug, got %q", cfg.LogLevel)
	}
	if cfg.LogFormat != "json" {
		t.Errorf("expected file LogFormat=json, got %q", cfg.LogFormat)
	}
	if cfg.WorkspaceDir != "/tmp/ws-from-file" {
		t.Errorf("expected file WorkspaceDir=/tmp/ws-from-file, got %q", cfg.WorkspaceDir)
	}
	if cfg.DataDir != "/tmp/data-from-env" {
		t.Errorf("expected env override DataDir=/tmp/data-from-env, got %q", cfg.DataDir)
	}
}

func TestLoadRejectsInvalidInputs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	unknownFieldPath := filepath.Join(dir, "unknown.json")
	if err := os.WriteFile(unknownFieldPath, []byte(`{"unknown_key": true}`), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := Load(unknownFieldPath, nil); err == nil {
		t.Fatal("expected error for unknown JSON field")
	}

	trailingPath := filepath.Join(dir, "trailing.json")
	if err := os.WriteFile(trailingPath, []byte(`{"log_level":"info"}{"extra":1}`), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := Load(trailingPath, nil); err == nil {
		t.Fatal("expected error for trailing JSON content")
	}

	if _, err := Load(filepath.Join(dir, "missing.json"), nil); err == nil {
		t.Fatal("expected error for missing config file")
	}

	badEnv := func(k string) string {
		if k == EnvLogLevel {
			return "verbose"
		}
		return ""
	}
	if _, err := Load("", badEnv); err == nil {
		t.Fatal("expected validation error for invalid PRAXIS_LOG_LEVEL")
	}
}

func TestValidateRejectsInvalidFields(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		mutate  func(*Config)
		wantSub string
	}{
		{
			name:    "empty workspace_dir",
			mutate:  func(c *Config) { c.WorkspaceDir = "   " },
			wantSub: "workspace_dir cannot be empty",
		},
		{
			name:    "empty data_dir",
			mutate:  func(c *Config) { c.DataDir = "" },
			wantSub: "data_dir cannot be empty",
		},
		{
			name:    "null byte in workspace_dir",
			mutate:  func(c *Config) { c.WorkspaceDir = "bad\x00path" },
			wantSub: "null byte",
		},
		{
			name:    "invalid log format",
			mutate:  func(c *Config) { c.LogFormat = "pretty" },
			wantSub: "invalid log format",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := Default()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatal("expected validation error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("expected error containing %q, got %q", tc.wantSub, err.Error())
			}
		})
	}
}
