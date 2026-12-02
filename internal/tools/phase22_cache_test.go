package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPhase22CacheInvalidationOnDirtyWorkingTree(t *testing.T) {
	ctx := context.Background()
	repo, head := initTestGitRepo(t, map[string][]byte{
		"go.mod":  []byte("module example.com/dirtytest\n\ngo 1.24\n"),
		"main.go": []byte("package main\nfunc OriginalFunc() {}\n"),
	})
	cache, err := NewToolCache(t.TempDir())
	if err != nil {
		t.Fatalf("NewToolCache: %v", err)
	}

	req := ContextRequest{
		ProjectID:      "dirty-proj",
		RepoDir:        repo,
		BaselineCommit: head,
		Objective:      "inspect main.go",
		AllowedScope:   []string{"main.go", "go.mod"},
		Cache:          cache,
	}

	// 1. Execução fria em working tree limpo
	bClean1, err := BuildContext(ctx, req)
	if err != nil {
		t.Fatalf("BuildContext clean 1: %v", err)
	}
	// 2. Execução quente em working tree limpo -> cache hit
	bClean2, err := BuildContext(ctx, req)
	if err != nil {
		t.Fatalf("BuildContext clean 2: %v", err)
	}
	if bClean2.BudgetReport.CacheHits <= 0 || bClean1.BundleHash != bClean2.BundleHash {
		t.Fatalf("expected cache hit on clean tree, got hits=%d h1=%s h2=%s",
			bClean2.BudgetReport.CacheHits, bClean1.BundleHash, bClean2.BundleHash)
	}

	// 3. Modifica main.go no working tree SEM alterar HEAD -> cache DEVE invalidar!
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\nfunc ModifiedWorkingTreeFunc() {}\n"), 0o644); err != nil {
		t.Fatalf("modify main.go: %v", err)
	}
	bDirty, err := BuildContext(ctx, req)
	if err != nil {
		t.Fatalf("BuildContext dirty: %v", err)
	}
	if bDirty.BudgetReport.CacheHits != 0 {
		t.Fatalf("CRITICAL: stale cache hit on modified working tree! hits=%d", bDirty.BudgetReport.CacheHits)
	}
	if bDirty.BundleHash == bClean1.BundleHash {
		t.Fatalf("expected new BundleHash after working tree edit")
	}
	foundUpdated := false
	for _, sf := range bDirty.SelectedFiles {
		if sf.Path == "main.go" && strings.Contains(sf.Excerpt, "ModifiedWorkingTreeFunc") {
			foundUpdated = true
		}
	}
	if !foundUpdated {
		t.Fatalf("expected updated working tree content in ContextBundle, got: %+v", bDirty.SelectedFiles)
	}
}
