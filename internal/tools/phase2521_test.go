package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func initTempDocRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	run("init")
	run("config", "user.name", "Praxis Test")
	run("config", "user.email", "praxis@example.local")

	files := map[string]string{
		"go.mod":                      "module example.com/expb\n\ngo 1.24\n",
		"docs/architecture.md":        "# Architecture\n\nInitial placeholder.\n",
		"internal/service/greeter.go": "package service\n\nfunc Greet(name string) string { return \"hello \" + name }\n",
		"secrets/private.go":          "package secrets\n\nconst NotForDocs = true\n",
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	// Adiciona também arquivo binário rastreado.
	binPath := filepath.Join(dir, "assets", "logo.bin")
	_ = os.MkdirAll(filepath.Dir(binPath), 0o755)
	_ = os.WriteFile(binPath, []byte{0x00, 0x01, 0x02, 0x03, 0xff}, 0o644)

	run("add", ".")
	run("commit", "-m", "init")
	return dir
}

func TestPhase2521_ContextBuilderDocumentationReadScope(t *testing.T) {
	repo := initTempDocRepo(t)
	ctx := context.Background()

	bundle, err := BuildContext(ctx, ContextRequest{
		ProjectID:         "exp-b",
		RepoDir:           repo,
		Objective:         "Atualizar documentação técnica de arquitetura do projeto em docs/architecture.md",
		AllowedScope:      []string{"docs/architecture.md"},
		ProtectedScopes:   []string{"secrets/"},
		ValidationProfile: "documentation",
		TaskKind:          "agent",
		Budget:            DefaultContextBudget(),
	})
	if err != nil {
		t.Fatalf("BuildContext failed: %v", err)
	}
	if !bundle.BudgetReport.BudgetSufficient {
		t.Fatalf("expected sufficient budget, got reason=%q", bundle.BudgetReport.InsufficientReason)
	}

	selectedByPath := make(map[string]SelectedContextFile, len(bundle.SelectedFiles))
	for _, sf := range bundle.SelectedFiles {
		selectedByPath[sf.Path] = sf
	}
	if sf, ok := selectedByPath["docs/architecture.md"]; !ok || sf.Reason != "in_authorized_scope" {
		t.Fatalf("expected docs/architecture.md in_authorized_scope, got %+v", sf)
	}
	if sf, ok := selectedByPath["go.mod"]; !ok || sf.Reason != "project_manifest" {
		t.Fatalf("expected go.mod project_manifest, got %+v", sf)
	}
	if sf, ok := selectedByPath["internal/service/greeter.go"]; !ok || sf.Reason != "documentation_source_context" {
		t.Fatalf("expected internal/service/greeter.go included as documentation_source_context, got %+v", sf)
	}
	if _, leaked := selectedByPath["secrets/private.go"]; leaked {
		t.Fatalf("protected scope secrets/private.go must NEVER be included in documentation context")
	}
	if _, leakedBin := selectedByPath["assets/logo.bin"]; leakedBin {
		t.Fatalf("binary file assets/logo.bin must NEVER be included in documentation context")
	}

	// Cenário de orçamento insuficiente para arquivo obrigatório no escopo autorizado.
	tightBudget := DefaultContextBudget()
	tightBudget.MaxBytes = 5 // menor que docs/architecture.md
	bundleTight, err := BuildContext(ctx, ContextRequest{
		ProjectID:         "exp-b",
		RepoDir:           repo,
		Objective:         "Atualizar docs/architecture.md",
		AllowedScope:      []string{"docs/architecture.md"},
		ValidationProfile: "documentation",
		Budget:            tightBudget,
	})
	if err != nil {
		t.Fatalf("BuildContext tight failed: %v", err)
	}
	if bundleTight.BudgetReport.BudgetSufficient {
		t.Fatalf("expected BudgetSufficient=false when mandatory doc exceeds byte budget")
	}
}
