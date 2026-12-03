package planner

import (
	"strings"
	"testing"

	"praxis/internal/selector"
	"praxis/internal/task"
	"praxis/internal/tools"
)

func TestPhase2521_PromptBuilderOperationalContractAndToolsBoundary(t *testing.T) {
	bundle := &tools.ContextBundle{
		BundleHash:     "abc123",
		BaselineCommit: "deadbeef",
		SelectedFiles: []tools.SelectedContextFile{
			{Path: "docs/architecture.md", Reason: "in_authorized_scope", SHA256: "111", Excerpt: "# Arch\n"},
			{Path: "internal/service/greeter.go", Reason: "documentation_source_context", SHA256: "222", Excerpt: "package service\n"},
		},
	}

	built := BuildImplementationPrompt(PromptBuildRequest{
		OriginalObjective: "Atualizar documentação técnica de arquitetura do projeto em docs/architecture.md",
		Subtask: Subtask{
			ID:                "st-2-doc-write",
			Title:             "Atualizar documentação técnica",
			Objective:         "Atualizar docs/architecture.md com base no código real.",
			Scope:             []string{"docs/architecture.md"},
			ValidationProfile: "documentation",
			Category:          selector.CategoryT1,
			AuthLevel:         task.AuthLevelDevLocal,
			ModifiesCode:      true,
			AcceptanceCriteria: []string{
				"docs/architecture.md atualizado dentro do escopo autorizado",
			},
		},
		ContextBundle:  bundle,
		AvailableTools: []string{"git.repo.inventory", "go.symbols", "doc.references"},
		Constraints: []string{
			"Do not modify files outside authorized scope: [docs/architecture.md]",
		},
	})

	if built.Version != "praxis.prompt.v2" {
		t.Fatalf("expected praxis.prompt.v2, got %q", built.Version)
	}
	if built.ExactBytes != len(built.Content) {
		t.Fatalf("exact_bytes mismatch: %d != %d", built.ExactBytes, len(built.Content))
	}

	// Deve explicitar contrato operacional de persistência em disco e rejeição DOC_NO_CHANGES.
	for _, mustContain := range []string{
		"## Authorized Write Scope (Strict)",
		"## Mandatory Execution Contract (File Persistence)",
		"Target file(s) to create or update on disk: docs/architecture.md",
		"Returning a text-only response",
		"DOC_NO_CHANGES",
		"native file read/search/edit/write tools",
		"omits .git metadata",
		"NOT callable by the agent",
		"internal/service/greeter.go",
		"reason=documentation_source_context",
	} {
		if !strings.Contains(built.Content, mustContain) {
			t.Fatalf("prompt missing required contract clause %q\n--- PROMPT ---\n%s", mustContain, built.Content)
		}
	}

	// Nunca deve anunciar ferramentas internas do Praxis como ferramentas disponíveis/invocáveis pelo agente.
	if strings.Contains(built.Content, "## Available Registered Tools") {
		t.Fatalf("prompt must not advertise internal Praxis tools as callable agent tools")
	}
}
