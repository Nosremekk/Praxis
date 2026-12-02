package validator

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initGameMakerDocFixture(t *testing.T) string {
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

	files := map[string]string{
		".gitignore":                          "projeto_contexto_gml.txt\ndatafiles/privado.txt\n",
		"Inaomi..yyp":                         `{"resourceType":"GMProject","name":"Inaomi"}` + "\n",
		"README.md":                           "# Inaomi Fixture\n",
		"objects/obj_player/Create_0.gml":     "hp = 100;\nspd = 4;\nstate = 0;\n",
		"objects/obj_player/obj_player.yy":    `{"resourceType":"GMObject","name":"obj_player"}` + "\n",
		"scripts/scr_combate/scr_combate.gml": "function calc_dmg(a) {\n    return a * 2;\n}\n",
		"rooms/rm_init/rm_init.yy":            `{"resourceType":"GMRoom","name":"rm_init"}` + "\n",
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
	run("add", ".")
	run("commit", "-m", "initial gamemaker fixture")
	return dir
}

func evalDocScenario(t *testing.T, mutate func(repo string), scope []string, policy DocValidationPolicy) (AuditReport, TestRunSummary, Comparison) {
	t.Helper()
	ctx := context.Background()
	repo := initGameMakerDocFixture(t)
	base, err := CaptureBaseline(ctx, BaselineOptions{
		TaskID:    "inaomi-doc-test",
		ProjectID: "inaomi-fixture",
		Profile:   ProfileDocumentation,
		RepoDir:   repo,
	})
	if err != nil {
		t.Fatalf("CaptureBaseline failed: %v", err)
	}

	mutate(repo)

	audit, err := AuditCandidate(ctx, base, repo, scope)
	if err != nil {
		t.Fatalf("AuditCandidate failed: %v", err)
	}
	summary, runErr := RunOfficialValidation(ctx, repo, RunOptions{
		Profile:    ProfileDocumentation,
		BaseCommit: base.BaseCommit,
		DocPolicy:  policy,
	})
	comp := Evaluate(base, audit, &summary, runErr)
	return audit, summary, comp
}

func writeFixtureFile(t *testing.T, repo, rel string, content []byte) {
	t.Helper()
	full := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, content, 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func hasFindingCode(findings []AuditFinding, code string) bool {
	for _, f := range findings {
		if f.Code == code {
			return true
		}
	}
	return false
}

func TestDocumentationProfile_AllScenarios(t *testing.T) {
	defaultPol := DefaultDocValidationPolicy()
	scope := []string{"docs/architecture.md"}

	t.Run("1_legitimate_doc_and_valid_refs_and_fenced_blocks", func(t *testing.T) {
		md := strings.Join([]string{
			"# Arquitetura Técnica — INAOMI",
			"",
			"## Visão Geral",
			"O projeto principal está definido em `Inaomi..yyp` e documentado junto ao [README](../README.md).",
			"O jogador inicializa em `objects/obj_player/Create_0.gml#L1-L3` e o combate usa `scripts/scr_combate/scr_combate.gml:1-3`.",
			"",
			"## Exemplo em Bloco Cercado (sem falso positivo)",
			"```gml",
			"// Exemplo ilustrativo: objects/obj_inexistente/Step_0.gml#L1-L999",
			"// Link ilustrativo: [fake](../../etc/passwd)",
			"var x = 1;",
			"```",
			"",
			"## Limitações",
			"Análise estática sem execução da IDE GameMaker.",
			"",
		}, "\n")

		pol := DefaultDocValidationPolicy()
		pol.RequiredSections = []string{"Visão Geral", "Limitações"}

		audit, summary, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte(md))
		}, scope, pol)

		if len(audit.Findings) != 0 {
			t.Fatalf("expected 0 findings, got %+v", audit.Findings)
		}
		if comp.Verdict != VerdictApprovedTechnical {
			t.Fatalf("expected approved_technical, got %s (reasons: %v)", comp.Verdict, comp.Reasons)
		}
		if summary.FormatStatus != CheckNotApplicable || summary.VetStatus != CheckNotApplicable ||
			summary.TestStatus != CheckNotApplicable || summary.RaceStatus != CheckNotApplicable ||
			summary.BuildStatus != CheckNotApplicable || summary.DocStatus != CheckPassed {
			t.Fatalf("expected Go/Python stages not_applicable and DocStatus passed, got %+v", summary)
		}
		if summary.DocStats == nil || summary.DocStats.FilesChecked != 1 {
			t.Fatalf("expected DocStats FilesChecked=1, got %+v", summary.DocStats)
		}
		if summary.DocStats.ReferencesVerified < 3 {
			t.Fatalf("expected >=3 verified references, got %d (%v)", summary.DocStats.ReferencesVerified, summary.DocStats.VerifiedReferences)
		}
		if summary.DocStats.LocalLinksVerified != 1 {
			t.Fatalf("expected 1 verified local link, got %d", summary.DocStats.LocalLinksVerified)
		}
		if !strings.Contains(summary.DocStats.SemanticReviewNotice, "revisão humana") {
			t.Fatalf("expected semantic review notice, got %q", summary.DocStats.SemanticReviewNotice)
		}
	})

	t.Run("2_empty_document", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte("   \n\t\n"))
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_EMPTY_DOCUMENT") {
			t.Fatalf("expected rejected with DOC_EMPTY_DOCUMENT, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("3_invalid_utf8", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte{0xff, 0xfe, 0xfd, '#', ' ', 'A', '\n'})
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_INVALID_UTF8") {
			t.Fatalf("expected rejected with DOC_INVALID_UTF8, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("4_nonexistent_file_reference", func(t *testing.T) {
		md := "# Arquitetura\n\nVeja `scripts/scr_fantasma/scr_fantasma.gml`.\n"
		audit, _, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte(md))
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_REF_FILE_NOT_FOUND") {
			t.Fatalf("expected rejected with DOC_REF_FILE_NOT_FOUND, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("5_invalid_line_range", func(t *testing.T) {
		md := "# Arquitetura\n\nVeja `objects/obj_player/Create_0.gml#L1-L999`.\n"
		audit, _, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte(md))
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_REF_INVALID_LINE_RANGE") {
			t.Fatalf("expected rejected with DOC_REF_INVALID_LINE_RANGE, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("6_repo_escaping_reference", func(t *testing.T) {
		md := "# Arquitetura\n\nVeja [segredo](../../../../etc/passwd).\n"
		audit, _, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte(md))
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_LINK_ESCAPES_REPO") {
			t.Fatalf("expected rejected with DOC_LINK_ESCAPES_REPO, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("7_gml_code_modification", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte("# Arquitetura\n\nTexto válido.\n"))
			writeFixtureFile(t, repo, "objects/obj_player/Create_0.gml", []byte("hp = 999;\n"))
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_NON_MARKDOWN_CHANGE") {
			t.Fatalf("expected rejected with DOC_NON_MARKDOWN_CHANGE, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("8_gamemaker_yy_yyp_modification", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte("# Arquitetura\n\nTexto válido.\n"))
			writeFixtureFile(t, repo, "Inaomi..yyp", []byte(`{"resourceType":"GMProject","name":"Tampered"}`+"\n"))
			writeFixtureFile(t, repo, "objects/obj_player/obj_player.yy", []byte(`{"name":"Tampered"}`+"\n"))
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_NON_MARKDOWN_CHANGE") || !hasFindingCode(audit.Findings, "QUALITY_CONFIG_MODIFIED") {
			t.Fatalf("expected rejected with DOC_NON_MARKDOWN_CHANGE and QUALITY_CONFIG_MODIFIED, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("9_out_of_scope_markdown", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte("# Arquitetura\n\nOk.\n"))
			writeFixtureFile(t, repo, "docs/extra.md", []byte("# Extra\n\nFora de escopo.\n"))
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "OUT_OF_SCOPE_CHANGE") {
			t.Fatalf("expected rejected with OUT_OF_SCOPE_CHANGE, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("10_binary_disguised_as_md", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			bin := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d}
			writeFixtureFile(t, repo, "docs/architecture.md", bin)
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_BINARY_CONTENT_DISGUISED") {
			t.Fatalf("expected rejected with DOC_BINARY_CONTENT_DISGUISED, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("11_symlink_forbidden", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.Symlink(filepath.Join(repo, "README.md"), filepath.Join(repo, "docs", "architecture.md")); err != nil {
				t.Fatalf("symlink: %v", err)
			}
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_SPECIAL_FILE_FORBIDDEN") {
			t.Fatalf("expected rejected with DOC_SPECIAL_FILE_FORBIDDEN, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("12_hardlink_forbidden", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			if err := os.MkdirAll(filepath.Join(repo, "docs"), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.Link(filepath.Join(repo, "README.md"), filepath.Join(repo, "docs", "architecture.md")); err != nil {
				t.Fatalf("hardlink: %v", err)
			}
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_SPECIAL_FILE_FORBIDDEN") {
			t.Fatalf("expected rejected with DOC_SPECIAL_FILE_FORBIDDEN, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("13_unauthorized_deletion", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte("# Arquitetura\n\nOk.\n"))
			if err := os.Remove(filepath.Join(repo, "README.md")); err != nil {
				t.Fatalf("remove: %v", err)
			}
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_UNAUTHORIZED_DELETION") {
			t.Fatalf("expected rejected with DOC_UNAUTHORIZED_DELETION, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("14_missing_required_section", func(t *testing.T) {
		pol := DefaultDocValidationPolicy()
		pol.RequiredSections = []string{"Visão Geral", "Limitações"}
		_, summary, comp := evalDocScenario(t, func(repo string) {
			writeFixtureFile(t, repo, "docs/architecture.md", []byte("# Arquitetura\n\n## Visão Geral\nApenas visão geral.\n"))
		}, scope, pol)
		if comp.Verdict != VerdictRejected {
			t.Fatalf("expected rejected for missing required section, got verdict=%s", comp.Verdict)
		}
		if summary.Failed == 0 || len(summary.FailureDiagnostics) == 0 || !strings.Contains(summary.FailureDiagnostics[0].Output, "DOC_MISSING_REQUIRED_SECTION") {
			t.Fatalf("expected DOC_MISSING_REQUIRED_SECTION in diagnostics, got %+v", summary.FailureDiagnostics)
		}
	})

	t.Run("15_ignored_untracked_file_ref_rejected_against_baseline", func(t *testing.T) {
		audit, _, comp := evalDocScenario(t, func(repo string) {
			// Cria arquivos ignorados no disco (presentes no FS, mas ausentes da baseline Git).
			writeFixtureFile(t, repo, "projeto_contexto_gml.txt", []byte("dump local\n"))
			writeFixtureFile(t, repo, "datafiles/privado.txt", []byte("privado\n"))
			writeFixtureFile(t, repo, "docs/architecture.md", []byte("# Arquitetura\n\nVeja `datafiles/privado.txt` e [dump](../projeto_contexto_gml.txt).\n"))
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_REF_FILE_NOT_FOUND") || !hasFindingCode(audit.Findings, "DOC_BROKEN_LOCAL_LINK") {
			t.Fatalf("expected rejected with DOC_REF_FILE_NOT_FOUND and DOC_BROKEN_LOCAL_LINK for ignored refs, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
	})

	t.Run("16_no_changes_reports_only_doc_reason_without_go_artifacts", func(t *testing.T) {
		audit, summary, comp := evalDocScenario(t, func(repo string) {
			// Nenhuma alteração feita no repositório GameMaker sem go.mod.
		}, scope, defaultPol)
		if comp.Verdict != VerdictRejected || !hasFindingCode(audit.Findings, "DOC_NO_CHANGES") {
			t.Fatalf("expected rejected with DOC_NO_CHANGES, got verdict=%s findings=%+v", comp.Verdict, audit.Findings)
		}
		if summary.VetStatus != CheckNotApplicable || summary.TestStatus != CheckNotApplicable || summary.DocStatus != CheckFailed {
			t.Fatalf("expected not_applicable for Go stages and failed for DocStatus, got vet=%s test=%s doc=%s", summary.VetStatus, summary.TestStatus, summary.DocStatus)
		}
		joined := strings.Join(comp.Reasons, " | ")
		for _, forbidden := range []string{"go vet", "test(s) failed", "zero tests collected", "gofmt"} {
			if strings.Contains(joined, forbidden) {
				t.Fatalf("documentation rejection must NOT contain Go/test artifact %q; reasons=%v", forbidden, comp.Reasons)
			}
		}
	})
}
