package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/selfcycle"
)

func runDemoSelf(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis demo-self", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var keepEvidence bool
	fs.BoolVar(&keepEvidence, "keep-evidence", false, "preserva diretório temporário de evidências mesmo em sucesso")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, "Uso: praxis demo-self [-keep-evidence]")
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis demo-self: %v\n", err)
		return ExitUsage
	}

	start := time.Now()
	ctx := context.Background()

	tmpRoot, err := os.MkdirTemp("", "praxis-self-demo-*")
	if err != nil {
		fmt.Fprintf(stderr, "demo-self: %v\n", err)
		return ExitError
	}
	preserveArtifacts := keepEvidence
	defer func() {
		if !preserveArtifacts {
			_ = os.RemoveAll(tmpRoot)
		}
	}()

	repoCopy := filepath.Join(tmpRoot, "praxis-copy")

	// Clona uma cópia descartável do repositório local se existir .git no diretório atual;
	// caso contrário cria fixture representativa. Nunca modifica a branch principal.
	cwd, _ := os.Getwd()
	if _, err := os.Stat(filepath.Join(cwd, ".git")); err == nil {
		cmd := exec.CommandContext(ctx, "git", "clone", "--quiet", "--no-hardlinks", cwd, repoCopy)
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(stderr, "demo-self clone disposable copy: %v (%s)\n", err, string(out))
			return ExitError
		}
	} else {
		if err := createFallbackSelfFixture(repoCopy); err != nil {
			fmt.Fprintf(stderr, "demo-self fixture: %v\n", err)
			return ExitError
		}
	}

	res, err := selfcycle.RunCycle(ctx, selfcycle.CycleRequest{
		SupervisorRoot:    repoCopy,
		TargetRepoDir:     repoCopy,
		WorktreeBaseDir:   filepath.Join(tmpRoot, "worktrees"),
		EvidenceDir:       filepath.Join(tmpRoot, "evidence"),
		DBPath:            filepath.Join(tmpRoot, "state", "praxis.db"),
		TaskID:            "self-task-001",
		AllowSimulatedRun: true,
	})
	if err != nil {
		preserveArtifacts = true
		fmt.Fprintf(stderr, "demo-self: %v (evidências preservadas em %s)\n", err, tmpRoot)
		return ExitError
	}

	// Em caso de falha, rejeição ou bloqueio, preserva automaticamente as evidências para diagnóstico.
	candidateOK := res.Task.State == "awaiting_approval"
	if !candidateOK {
		preserveArtifacts = true
	}

	fmt.Fprintln(stdout, "=== Praxis Phase 1.5B — Ciclo Supervisionado (Project Self) ===")
	fmt.Fprintf(stdout, "  Demo status       : completed | Candidate status: %s (verdict=%s)\n", res.Task.State, res.Report.Comparison.Verdict)
	fmt.Fprintf(stdout, "  Supervisor        : version=%s commit=%s instance=%s\n", res.Supervisor.Version, res.Supervisor.Commit, res.Supervisor.InstanceID)
	fmt.Fprintf(stdout, "  Política ativa    : sha256=%s\n", res.Supervisor.PolicyManifestHash[:12])
	fmt.Fprintf(stdout, "  Tarefa            : id=%s state=%s auth=N%d\n", res.Task.ID, res.Task.State, res.Task.AuthLevel)
	fmt.Fprintf(stdout, "  Baseline          : commit=%s tests_ast=%d hash=%s\n", res.Baseline.BaseCommit[:8], len(res.Baseline.TestInventory), res.Baseline.ContentHash[:12])
	fmt.Fprintf(stdout, "  Validação         : verdict=%s simulated=%v findings=%d\n",
		res.Report.Comparison.Verdict,
		res.Report.CandidateRun != nil && res.Report.CandidateRun.Simulated,
		len(res.Report.Audit.Findings),
	)
	fmt.Fprintf(stdout, "  Motivos           : %v\n", res.Report.Comparison.Reasons)
	fmt.Fprintf(stdout, "  Evidências        : manifest_hash=%s preserved=%v dir=%s\n", res.Bundle.Manifest.ManifestHash[:12], preserveArtifacts, res.Bundle.RunDir)
	fmt.Fprintln(stdout, "  Aprovação humana  : não emitida (supervisor não emite aprovação em nome do proprietário)")
	fmt.Fprintf(stdout, "  Duração ciclo     : %v\n", time.Since(start))

	if res.Report.CandidateRun != nil {
		for _, c := range res.Report.CandidateRun.Commands {
			if c.ExitCode != 0 {
				fmt.Fprintf(stdout, "\n--- Diagnóstico de Comando Falho ---\n")
				fmt.Fprintf(stdout, "  Comando   : %s\n", c.Command)
				fmt.Fprintf(stdout, "  Exit code : %d (duração %v)\n", c.ExitCode, c.Duration)
				if c.Stderr != "" {
					fmt.Fprintf(stdout, "  Stderr    : %s\n", truncateDiag(c.Stderr, 400))
				}
				if c.Stdout != "" {
					fmt.Fprintf(stdout, "  Stdout    : %s\n", truncateDiag(c.Stdout, 400))
				}
			}
		}
	}

	fmt.Fprintln(stdout, "\n--- Diff Concreto Produzido na Worktree Candidata ---")
	fmt.Fprintln(stdout, res.Diff)
	fmt.Fprintln(stdout, "--- Próximos Passos Manuais (Sem Promoção Automática) ---")
	if res.PromotionInstruction != "" {
		fmt.Fprintf(stdout, "  Promoção : %s\n", res.PromotionInstruction)
	} else {
		fmt.Fprintln(stdout, "  Promoção : BLOQUEADA (candidato rejeitado ou bloqueado; inspecionar evidências preservadas)")
	}
	fmt.Fprintf(stdout, "  Rollback : %s\n", res.RollbackInstruction)
	return ExitOK
}

func truncateDiag(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "... [truncated]"
}

func runConfinementTest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis confinement-test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "exibe relatório de confinamento em JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, "Uso: praxis confinement-test [-json]")
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis confinement-test: %v\n", err)
		return ExitUsage
	}

	rep, err := isolation.RunConfinementSuite(context.Background())
	if err != nil {
		fmt.Fprintf(stderr, "praxis confinement-test: %v\n", err)
		return ExitError
	}

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		if !rep.AllExecutedOK {
			return ExitError
		}
		return ExitOK
	}

	fmt.Fprintln(stdout, "=== Praxis — Testes Efetivos de Confinamento (Recursos Artificiais) ===")
	for _, c := range rep.Checks {
		fmt.Fprintf(stdout, "  [%-12s] %-38s %s\n", c.Status, c.Name, c.Detail)
	}
	if rep.NotExecutedNum > 0 {
		fmt.Fprintf(stdout, "\nAviso: %d teste(s) de bwrap não executados neste ambiente (sandbox aninhado).\n", rep.NotExecutedNum)
		fmt.Fprintln(stdout, "Execute diretamente no host Fedora: go build -o bin/praxis ./cmd/praxis && ./bin/praxis confinement-test")
	}
	if !rep.AllExecutedOK {
		return ExitError
	}
	return ExitOK
}

func createFallbackSelfFixture(dir string) error {
	if err := os.MkdirAll(filepath.Join(dir, "internal", "version"), 0o700); err != nil {
		return err
	}
	files := map[string]string{
		"go.mod":                           "module praxis\n\ngo 1.22\n",
		"AGENTS.md":                        "# policy\n",
		"internal/version/version.go":      "package version\n\nimport \"fmt\"\n\ntype Info struct{ Version, Commit string }\n\nfunc (i Info) String() string { return fmt.Sprintf(\"%s %s\", i.Version, i.Commit) }\n",
		"internal/version/version_test.go": "package version\n\nimport \"testing\"\n\nfunc TestString(t *testing.T) {}\n",
	}
	for rel, body := range files {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o600); err != nil {
			return err
		}
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "demo@praxis.local"},
		{"config", "user.name", "Praxis Demo"},
		{"add", "."},
		{"commit", "-m", "initial"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w (%s)", args, err, string(out))
		}
	}
	return nil
}
