package project

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"praxis/internal/task"
)

func TestProjectIsolationAndSymlinkProtection(t *testing.T) {
	t.Parallel()

	dirA := t.TempDir()
	dirB := t.TempDir()

	if err := os.WriteFile(filepath.Join(dirA, "inside.txt"), []byte("ok"), 0o600); err != nil {
		t.Fatalf("write inside.txt: %v", err)
	}
	secretB := filepath.Join(dirB, "secret-b.txt")
	if err := os.WriteFile(secretB, []byte("other project"), 0o600); err != nil {
		t.Fatalf("write secret-b.txt: %v", err)
	}
	// Symlink adversarial dentro do projeto A apontando para o projeto B.
	if err := os.Symlink(secretB, filepath.Join(dirA, "escape-link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	store := NewMemoryStore()
	projA := Project{
		ID:           "proj-a",
		Name:         "Project A",
		RootPath:     dirA,
		Active:       true,
		MaxAuthLevel: task.AuthLevelDevLocal,
		AllowedTools: []string{"hash.sha256"},
	}
	if err := store.CreateProject(context.Background(), projA); err != nil {
		t.Fatalf("create projA: %v", err)
	}

	got, err := store.GetProject(context.Background(), "proj-a")
	if err != nil {
		t.Fatalf("get projA: %v", err)
	}

	if _, err := got.ResolvePath("inside.txt"); err != nil {
		t.Fatalf("expected inside.txt allowed, got %v", err)
	}
	if _, err := got.ResolvePath("../escape.txt"); !errors.Is(err, ErrPathUnauthorized) {
		t.Fatalf("expected ErrPathUnauthorized for traversal, got %v", err)
	}
	if _, err := got.ResolvePath("escape-link"); !errors.Is(err, ErrPathUnauthorized) {
		t.Fatalf("expected ErrPathUnauthorized for external symlink, got %v", err)
	}
	if got.AllowsTool("go.test") || !got.AllowsTool("hash.sha256") {
		t.Fatalf("unexpected tool allowance for proj-a")
	}
}
