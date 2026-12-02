package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveAppPaths_XDGAndExplicitOverride(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	env := map[string]string{
		"HOME":            filepath.Join(tmp, "home"),
		"XDG_CONFIG_HOME": filepath.Join(tmp, "xdg-cfg"),
		"XDG_DATA_HOME":   filepath.Join(tmp, "xdg-data"),
		"XDG_STATE_HOME":  filepath.Join(tmp, "xdg-state"),
	}
	getenv := func(k string) string { return env[k] }

	p := ResolveAppPaths(Default(), getenv)
	if p.ConfigDir != filepath.Join(tmp, "xdg-cfg", "praxis") {
		t.Fatalf("unexpected ConfigDir: %q", p.ConfigDir)
	}
	if p.DataDir != filepath.Join(tmp, "xdg-data", "praxis") {
		t.Fatalf("unexpected DataDir: %q", p.DataDir)
	}
	if p.DBPath != filepath.Join(tmp, "xdg-data", "praxis", "praxis.db") {
		t.Fatalf("unexpected DBPath: %q", p.DBPath)
	}
	if p.ApprovalLedgerPath != filepath.Join(tmp, "xdg-data", "praxis", "approvals", "promotion-ledger.json") {
		t.Fatalf("unexpected ApprovalLedgerPath: %q", p.ApprovalLedgerPath)
	}
	if err := p.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs failed: %v", err)
	}
	fi, err := os.Stat(p.EvidenceDir)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 on EvidenceDir, got err=%v perm=%o", err, fi.Mode().Perm())
	}

	// Explicit PRAXIS_DATA_DIR overrides XDG_DATA_HOME
	env[EnvDataDir] = filepath.Join(tmp, "custom-data")
	p2 := ResolveAppPaths(Default(), getenv)
	if p2.DataDir != filepath.Join(tmp, "custom-data") {
		t.Fatalf("expected custom data dir override, got %q", p2.DataDir)
	}
}
