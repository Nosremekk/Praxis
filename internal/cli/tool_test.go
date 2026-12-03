package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"praxis/internal/tools"
)

func initCLITestRepo(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, content, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Praxis CLI Test",
			"GIT_AUTHOR_EMAIL=cli@praxis.local",
			"GIT_COMMITTER_NAME=Praxis CLI Test",
			"GIT_COMMITTER_EMAIL=cli@praxis.local",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.name", "Praxis CLI Test")
	runGit("config", "user.email", "cli@praxis.local")
	runGit("add", ".")
	runGit("commit", "-m", "baseline")
	return dir
}

func setIsolatedXDG(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("PRAXIS_DATA_DIR", filepath.Join(base, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(base, "state"))
	return base
}

func TestCLIToolCommands(t *testing.T) {
	setIsolatedXDG(t)
	repo := initCLITestRepo(t, map[string][]byte{
		"go.mod":       []byte("module example.com/clitest\n\ngo 1.24\n"),
		"main.go":      []byte("package main\nfunc main() {}\n"),
		"docs/arch.md": []byte("# Arch\nSee `main.go`.\n"),
	})

	// 1. praxis tool list -json
	var out, errBuf bytes.Buffer
	code := Run([]string{"tool", "list", "-json"}, &out, &errBuf, os.Getenv)
	if code != ExitOK {
		t.Fatalf("tool list failed (%d): %s", code, errBuf.String())
	}
	var specs []tools.ToolSpec
	if err := json.Unmarshal(out.Bytes(), &specs); err != nil {
		t.Fatalf("unmarshal tool list: %v", err)
	}
	if len(specs) < 10 {
		t.Fatalf("expected >= 10 registered tools, got %d", len(specs))
	}

	// 2. praxis tool show -id gamemaker.inspect -json
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"tool", "show", "-id", "gamemaker.inspect", "-json"}, &out, &errBuf, os.Getenv)
	if code != ExitOK {
		t.Fatalf("tool show failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"id": "gamemaker.inspect"`) {
		t.Fatalf("unexpected tool show output: %s", out.String())
	}

	// 3. praxis tool run -id git.repo.inventory -repo <repo> -json
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"tool", "run", "-id", "git.repo.inventory", "-repo", repo, "-input", `{"include_files":true}`, "-json"}, &out, &errBuf, os.Getenv)
	if code != ExitOK {
		t.Fatalf("tool run failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "main.go") {
		t.Fatalf("expected main.go in inventory output: %s", out.String())
	}

	// 4. praxis tool run rejects unknown tool
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"tool", "run", "-id", "not.a.real.tool", "-repo", repo}, &out, &errBuf, os.Getenv)
	if code == ExitOK {
		t.Fatalf("expected failure for unknown tool")
	}

	// 5. praxis tool run rejects invalid JSON input
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"tool", "run", "-id", "fs.read_range", "-repo", repo, "-input", `{bad-json`}, &out, &errBuf, os.Getenv)
	if code != ExitUsage {
		t.Fatalf("expected ExitUsage for invalid JSON input, got %d", code)
	}

	// 6. praxis tool context (cold + warm cache with identical BundleHash)
	runCtx := func() tools.ContextBundle {
		out.Reset()
		errBuf.Reset()
		code := Run([]string{
			"tool", "context",
			"-project", "cli-demo",
			"-repo", repo,
			"-objective", "document main.go",
			"-scope", "docs/,main.go,go.mod",
			"-profile", "go",
			"-json",
		}, &out, &errBuf, os.Getenv)
		if code != ExitOK {
			t.Fatalf("tool context failed (%d): %s", code, errBuf.String())
		}
		var b tools.ContextBundle
		if err := json.Unmarshal(out.Bytes(), &b); err != nil {
			t.Fatalf("unmarshal context bundle: %v", err)
		}
		return b
	}
	cold := runCtx()
	warm := runCtx()
	if cold.BundleHash == "" || cold.BundleHash != warm.BundleHash {
		t.Fatalf("expected identical BundleHash across cold/warm CLI calls: cold=%s warm=%s", cold.BundleHash, warm.BundleHash)
	}
	if warm.BudgetReport.CacheHits <= 0 {
		t.Fatalf("expected warm CLI context call to record cache hits, got %+v", warm.BudgetReport)
	}
}

func TestCLIQueueRunPersistsDeterministicContextBundle(t *testing.T) {
	base := setIsolatedXDG(t)
	repo := initCLITestRepo(t, map[string][]byte{
		"go.mod":       []byte("module example.com/qctx\n\ngo 1.24\n"),
		"main.go":      []byte("package main\nfunc main() {}\n"),
		"docs/arch.md": []byte("# Architecture\nInitial doc.\n"),
	})

	runCLI := func(args ...string) string {
		t.Helper()
		var out, errBuf bytes.Buffer
		code := Run(args, &out, &errBuf, os.Getenv)
		if code != ExitOK {
			t.Fatalf("praxis %v failed (%d):\nstdout: %s\nstderr: %s", args, code, out.String(), errBuf.String())
		}
		return out.String()
	}

	supRoot, _ := filepath.Abs(filepath.Join("..", ".."))

	// Register project
	runCLI("project", "add",
		"-id", "qctx-proj",
		"-name", "Queue Context Demo",
		"-path", repo,
		"-git",
		"-profile", "documentation",
		"-max-auth", "2",
		"-scopes", "docs/,main.go,go.mod",
	)

	// Add agent task (N2)
	runCLI("task", "add",
		"-id", "t-ctx-001",
		"-project", "qctx-proj",
		"-kind", "agent",
		"-title", "Document main.go",
		"-prompt", "Document main.go in docs/arch.md",
		"-auth", "2",
		"-scope", "docs/arch.md",
		"-profile", "documentation",
	)

	// Run queue with simulated agent (zero real AI inference)
	qOut := runCLI("queue", "run", "-once", "-simulated-agent", "-supervisor-root", supRoot, "-json")
	var rep QueueRunReport
	if err := json.Unmarshal([]byte(qOut), &rep); err != nil {
		t.Fatalf("unmarshal QueueRunReport: %v\nraw: %s", err, qOut)
	}
	if len(rep.Processed) != 1 || rep.Processed[0].TaskID != "t-ctx-001" {
		t.Fatalf("expected 1 processed task t-ctx-001, got: %+v", rep)
	}
	foundHash := false
	for _, ref := range rep.Processed[0].EvidenceRefs {
		if strings.HasPrefix(ref, "context_hash:") {
			foundHash = true
			break
		}
	}
	if !foundHash {
		t.Fatalf("expected context_hash: in EvidenceRefs, got: %+v", rep.Processed[0].EvidenceRefs)
	}

	// Verify context-<taskID>.json was persisted in evidence dir with 0600 permissions
	ctxPath := filepath.Join(base, "data", "evidence", "context-t-ctx-001.json")
	fi, err := os.Stat(ctxPath)
	if err != nil {
		t.Fatalf("expected persisted context bundle at %s: %v", ctxPath, err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on context bundle, got %o", fi.Mode().Perm())
	}
}
