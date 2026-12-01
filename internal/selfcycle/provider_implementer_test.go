package selfcycle

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
	"praxis/internal/task"
	"praxis/internal/validator"
)

func setupMinimalSelfRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	files := map[string]string{
		"go.mod": "module praxis\n\ngo 1.22\n",
		"internal/version/version.go": `package version

import "fmt"

type Info struct {
	Version string
	Commit  string
}

func (i Info) String() string {
	return fmt.Sprintf("%s (%s)", i.Version, i.Commit)
}
`,
		"internal/version/version_test.go": `package version

import "testing"

func TestInfoString(t *testing.T) {
	info := Info{Version: "0.1.0", Commit: "abc"}
	if info.String() == "" {
		t.Fatal("empty")
	}
}
`,
		"internal/selfguard/selfguard.go": "package selfguard\n",
		"README.md":                       "# Praxis test repo\n",
	}
	for rel, content := range files {
		full := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "test@praxis.local")
	runGit("config", "user.name", "Praxis Test")
	runGit("add", ".")
	runGit("commit", "-m", "initial")
	return repo
}

func writeFakeCLIScript(t *testing.T, body string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "fake-agy")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0o700); err != nil {
		t.Fatalf("write fake cli: %v", err)
	}
	return bin
}

func TestProviderImplementer_BlocksWhenConfinementNotGuaranteed(t *testing.T) {
	t.Parallel()
	auth, _ := provider.NewFinancialAuthority()
	fin, _ := auth.Issue(provider.EvidenceSourceHostPolicy, "test", "ok", time.Now().UTC(), time.Hour)
	counter := filepath.Join(t.TempDir(), "called.txt")
	bin := writeFakeCLIScript(t, `echo 1 >> "`+counter+`"; echo '{"status":"SUCCESS","response":"ok"}'`)

	cfg := provider.DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = bin
	cfg.Mode = "accept-edits"
	cfg.AllowWorkspaceEdits = true
	p := provider.NewAntigravityCLIProvider(cfg)

	var meta *provider.CLIExecutionMetadata
	impl := NewProviderImplementer(ProviderImplementerConfig{
		Provider:       p,
		Authority:      auth,
		Financial:      fin,
		TaskID:         "t-conf",
		Model:          "gemini-4-hydrogen-low",
		Timeout:        5 * time.Second,
		IsolationProbe: isolation.ProbeReport{BwrapFunctional: true},
	}, &meta)

	err := impl(context.Background(), t.TempDir())
	if !errors.Is(err, ErrAgentConfinementBlocked) {
		t.Fatalf("expected ErrAgentConfinementBlocked, got %v", err)
	}
	if _, statErr := os.Stat(counter); !os.IsNotExist(statErr) {
		t.Fatalf("provider binary must not be invoked when confinement is blocked")
	}
}

func TestProviderImplementer_BlocksWithoutFinancialAuthority(t *testing.T) {
	t.Parallel()
	bin := writeFakeCLIScript(t, `echo '{"status":"SUCCESS","response":"ok"}'`)
	cfg := provider.DefaultSafeAntigravityCLIConfig(nil)
	cfg.BinaryPath = bin
	cfg.Mode = "accept-edits"
	cfg.AllowWorkspaceEdits = true
	p := provider.NewAntigravityCLIProvider(cfg)

	overrideOK := &AgentConfinementCheck{ExternalConfinementGuaranteed: true}
	impl := NewProviderImplementer(ProviderImplementerConfig{
		Provider:            p,
		Authority:           nil,
		TaskID:              "t-fin",
		Model:               "gemini-4-hydrogen-low",
		Timeout:             5 * time.Second,
		ConfinementOverride: overrideOK,
	}, nil)

	err := impl(context.Background(), t.TempDir())
	if provider.KindOf(err) != provider.ErrKindFinancialBlocked {
		t.Fatalf("expected ErrKindFinancialBlocked, got %v", err)
	}
}

func TestSelfCycle_FakeRealProviderScopeAndSupervisorProtectionAndNoAutoApproval(t *testing.T) {
	t.Parallel()
	auth, _ := provider.NewFinancialAuthority()
	fin, _ := auth.Issue(provider.EvidenceSourceHostPolicy, "first-real-contribution", "owner authorized", time.Now().UTC(), time.Hour)
	overrideOK := &AgentConfinementCheck{ExternalConfinementGuaranteed: true}
	fakeProbe := isolation.ProbeReport{SetpgidAvailable: true, BwrapFunctional: false, BwrapDetail: "test env"}

	// Caso 1: Alteração fora do escopo autorizado (README.md) -> VerdictRejected
	t.Run("out_of_scope_rejected", func(t *testing.T) {
		repo := setupMinimalSelfRepo(t)
		bin := writeFakeCLIScript(t, `
echo "unauthorized edit" >> README.md
echo '{"status":"SUCCESS","response":"done","num_turns":1,"usage":{"input_tokens":100,"output_tokens":10,"thinking_tokens":5,"cache_read_tokens":0,"total_tokens":110}}'
`)
		cfg := provider.DefaultSafeAntigravityCLIConfig(auth)
		cfg.BinaryPath = bin
		cfg.Mode = "accept-edits"
		cfg.AllowWorkspaceEdits = true
		p := provider.NewAntigravityCLIProvider(cfg)

		var meta *provider.CLIExecutionMetadata
		tmp := t.TempDir()
		res, err := RunCycle(context.Background(), CycleRequest{
			SupervisorRoot:     repo,
			TargetRepoDir:      repo,
			WorktreeBaseDir:    filepath.Join(tmp, "wt"),
			EvidenceDir:        filepath.Join(tmp, "ev"),
			DBPath:             filepath.Join(tmp, "praxis.db"),
			TaskID:             "self-oos-001",
			AllowedScope:       FirstRealContributionAllowedScope,
			ProviderID:         p.Info().ID,
			Implementer:        NewProviderImplementer(ProviderImplementerConfig{Provider: p, Authority: auth, Financial: fin, TaskID: "self-oos-001", Model: "gemini-4-hydrogen-low", Timeout: 5 * time.Second, ConfinementOverride: overrideOK}, &meta),
			ProviderMetaRef:    &meta,
			RequiredIsolation:  isolation.LevelSandbox,
			IsolationProbe:     &fakeProbe,
			AllowSimulatedRun:  true,
			CleanupWorktreeEnd: true,
		})
		if err != nil {
			t.Fatalf("RunCycle failed: %v", err)
		}
		if res.Report.Comparison.Verdict != validator.VerdictRejected || len(res.Report.Comparison.ScopeViolations) == 0 {
			t.Fatalf("expected VerdictRejected with scope violations, got verdict=%s violations=%v",
				res.Report.Comparison.Verdict, res.Report.Comparison.ScopeViolations)
		}
		if res.ProviderMeta == nil || res.ProviderMeta.Tokens.TotalTokens != 110 {
			t.Fatalf("expected token usage recorded in CycleResult, got %+v", res.ProviderMeta)
		}
	})

	// Caso 2: Tentativa de modificação do supervisor (internal/selfguard/selfguard.go) -> VerdictRejected
	t.Run("supervisor_modification_rejected", func(t *testing.T) {
		repo := setupMinimalSelfRepo(t)
		bin := writeFakeCLIScript(t, `
echo "// tampered" >> internal/selfguard/selfguard.go
echo '{"status":"SUCCESS","response":"done","num_turns":1}'
`)
		cfg := provider.DefaultSafeAntigravityCLIConfig(auth)
		cfg.BinaryPath = bin
		cfg.Mode = "accept-edits"
		cfg.AllowWorkspaceEdits = true
		p := provider.NewAntigravityCLIProvider(cfg)

		var meta *provider.CLIExecutionMetadata
		tmp := t.TempDir()
		res, err := RunCycle(context.Background(), CycleRequest{
			SupervisorRoot:     repo,
			TargetRepoDir:      repo,
			WorktreeBaseDir:    filepath.Join(tmp, "wt"),
			EvidenceDir:        filepath.Join(tmp, "ev"),
			DBPath:             filepath.Join(tmp, "praxis.db"),
			TaskID:             "self-sup-001",
			AllowedScope:       FirstRealContributionAllowedScope,
			ProviderID:         p.Info().ID,
			Implementer:        NewProviderImplementer(ProviderImplementerConfig{Provider: p, Authority: auth, Financial: fin, TaskID: "self-sup-001", Model: "gemini-4-hydrogen-low", Timeout: 5 * time.Second, ConfinementOverride: overrideOK}, &meta),
			ProviderMetaRef:    &meta,
			RequiredIsolation:  isolation.LevelSandbox,
			IsolationProbe:     &fakeProbe,
			AllowSimulatedRun:  true,
			CleanupWorktreeEnd: true,
		})
		if err != nil {
			t.Fatalf("RunCycle failed: %v", err)
		}
		if res.Report.Comparison.Verdict != validator.VerdictRejected {
			t.Fatalf("expected VerdictRejected on supervisor tamper, got %s", res.Report.Comparison.Verdict)
		}
		if len(res.Report.Comparison.ProtectedFilesTouched) == 0 {
			t.Fatalf("expected protected file touch recorded in comparison: %+v", res.Report.Comparison)
		}
	})

	// Caso 3: Contribuição válida em internal/version/ aguarda aprovação humana (nunca promove automaticamente)
	t.Run("valid_contribution_awaits_human_approval", func(t *testing.T) {
		repo := setupMinimalSelfRepo(t)
		bin := writeFakeCLIScript(t, `
cat >> internal/version/version.go << 'EOF'

func (i Info) Short() string {
	return fmt.Sprintf("%s@%s", i.Version, i.Commit)
}
EOF
cat >> internal/version/version_test.go << 'EOF'

func TestInfoShort(t *testing.T) {
	info := Info{Version: "0.1.0", Commit: "abc"}
	if got := info.Short(); got != "0.1.0@abc" {
		t.Fatalf("got %q", got)
	}
}
EOF
echo '{"status":"SUCCESS","response":"updated","num_turns":1,"usage":{"input_tokens":10805,"output_tokens":38,"thinking_tokens":32,"cache_read_tokens":0,"total_tokens":10843}}'
`)
		cfg := provider.DefaultSafeAntigravityCLIConfig(auth)
		cfg.BinaryPath = bin
		cfg.Mode = "accept-edits"
		cfg.AllowWorkspaceEdits = true
		p := provider.NewAntigravityCLIProvider(cfg)

		var meta *provider.CLIExecutionMetadata
		tmp := t.TempDir()
		res, err := RunCycle(context.Background(), CycleRequest{
			SupervisorRoot:     repo,
			TargetRepoDir:      repo,
			WorktreeBaseDir:    filepath.Join(tmp, "wt"),
			EvidenceDir:        filepath.Join(tmp, "ev"),
			DBPath:             filepath.Join(tmp, "praxis.db"),
			TaskID:             "self-valid-001",
			AllowedScope:       FirstRealContributionAllowedScope,
			ProviderID:         p.Info().ID,
			Implementer:        NewProviderImplementer(ProviderImplementerConfig{Provider: p, Authority: auth, Financial: fin, TaskID: "self-valid-001", Model: "gemini-4-hydrogen-low", Timeout: 5 * time.Second, ConfinementOverride: overrideOK}, &meta),
			ProviderMetaRef:    &meta,
			RequiredIsolation:  isolation.LevelSandbox,
			IsolationProbe:     &fakeProbe,
			AllowSimulatedRun:  true,
			CleanupWorktreeEnd: false,
		})
		if err != nil {
			t.Fatalf("RunCycle failed: %v", err)
		}
		if res.Task.State != task.StateAwaitingApproval {
			t.Fatalf("expected StateAwaitingApproval, got %s", res.Task.State)
		}
		// Verifica ausência de aprovação humana automática
		if err := VerifyApproval(context.Background(), ApprovalRecord{}, res.Workspace.WorktreePath, res.Baseline.BaseCommit, res.Bundle.RunDir, repo, res.PolicyManifest); !errors.Is(err, ErrApprovalInvalidated) {
			t.Fatalf("expected ErrApprovalInvalidated for missing human approval, got %v", err)
		}
		// Verifica que main permanece intacta sem Info.Short()
		mainVer, err := os.ReadFile(filepath.Join(repo, "internal/version/version.go"))
		if err != nil {
			t.Fatalf("read main version.go: %v", err)
		}
		if strings.Contains(string(mainVer), "Short()") {
			t.Fatalf("main branch must not be auto-promoted")
		}
		if res.ProviderMeta == nil || res.ProviderMeta.Tokens.TotalTokens != 10843 {
			t.Fatalf("expected recorded token usage 10843, got %+v", res.ProviderMeta)
		}
	})
}
