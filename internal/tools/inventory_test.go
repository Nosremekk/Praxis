package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func initFixtureGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.local")

	files := map[string][]byte{
		"InaomiFixture.yyp":                 []byte(`{"resourceType":"GMProject","name":"InaomiFixture"}`),
		"README.md":                         []byte("# Inaomi Fixture\n"),
		"objects/obj_player/Create_0.gml":   []byte("hp = 100;\nspd = 4;\n"),
		"objects/obj_player/Step_0.gml":     []byte("x += spd;\n"),
		"objects/obj_player/obj_player.yy":  []byte(`{"resourceType":"GMObject","name":"obj_player"}`),
		"scripts/scr_combat/scr_combat.gml": []byte("function apply_damage(v) { return v; }\n"),
		"rooms/rm_start/rm_start.yy":        []byte(`{"resourceType":"GMRoom","name":"rm_start"}`),
		"sprites/spr_hero/hero.png":         {0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00},
		"shaders/shd_light/shd_light.fsh":   []byte("void main() {}\n"),
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, content, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	run("add", ".")
	run("commit", "-m", "initial fixture")
	return dir
}

func TestInspectGitRepository_GameMakerFixture(t *testing.T) {
	repo := initFixtureGitRepo(t)
	inv, err := InspectGitRepository(context.Background(), RepoInventoryOptions{
		RepoDir:          repo,
		IncludeKeyHashes: true,
		IncludeFileList:  true,
	})
	if err != nil {
		t.Fatalf("InspectGitRepository failed: %v", err)
	}
	if inv.Branch != "main" {
		t.Fatalf("expected branch main, got %q", inv.Branch)
	}
	if !inv.WorkingTreeClean {
		t.Fatalf("expected clean working tree")
	}
	if inv.TotalTrackedFiles != 9 {
		t.Fatalf("expected 9 tracked files, got %d", inv.TotalTrackedFiles)
	}
	if inv.BinaryFiles != 1 || inv.TextFiles != 8 {
		t.Fatalf("expected 8 text and 1 binary, got text=%d binary=%d", inv.TextFiles, inv.BinaryFiles)
	}
	if inv.ByCategory["gml"] != 3 {
		t.Fatalf("expected 3 gml files, got %d", inv.ByCategory["gml"])
	}
	if inv.ByCategory["gamemaker_meta"] != 3 {
		t.Fatalf("expected 3 gamemaker_meta files, got %d", inv.ByCategory["gamemaker_meta"])
	}
	if inv.GameMaker == nil {
		t.Fatalf("expected GameMaker summary")
	}
	if len(inv.GameMaker.ProjectFiles) != 1 || inv.GameMaker.ProjectFiles[0] != "InaomiFixture.yyp" {
		t.Fatalf("unexpected project files: %v", inv.GameMaker.ProjectFiles)
	}
	if len(inv.GameMaker.ObjectNames) != 1 || inv.GameMaker.ObjectNames[0] != "obj_player" {
		t.Fatalf("unexpected objects: %v", inv.GameMaker.ObjectNames)
	}
	if len(inv.GameMaker.ScriptNames) != 1 || inv.GameMaker.ScriptNames[0] != "scr_combat" {
		t.Fatalf("unexpected scripts: %v", inv.GameMaker.ScriptNames)
	}
	if inv.KeyFileHashes["InaomiFixture.yyp"] == "" || inv.KeyFileHashes["README.md"] == "" {
		t.Fatalf("expected SHA-256 hashes for .yyp and .md, got %v", inv.KeyFileHashes)
	}
}

func TestInspectGitRepository_RejectsNonGitDir(t *testing.T) {
	if _, err := InspectGitRepository(context.Background(), RepoInventoryOptions{RepoDir: t.TempDir()}); err == nil {
		t.Fatalf("expected error for non-git directory")
	}
}
