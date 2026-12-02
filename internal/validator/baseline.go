// Package validator implementa validação determinística independente (baseline pré-tarefa,
// auditoria Git+AST, executor isolado, comparação de resultados, armazenamento de evidências
// e geração de relatórios factuais sem uso de IA).
package validator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"praxis/internal/selfguard"
)

var (
	ErrBaselineMissing   = errors.New("baseline is missing or incomplete")
	ErrBaselineTampered  = errors.New("baseline integrity hash mismatch")
	ErrCandidateTampered = errors.New("candidate changed after validation")
	ErrEvidenceCorrupted = errors.New("evidence bundle integrity mismatch")
)

// TestSymbol descreve uma função ou método de teste extraído deterministicamente via AST.
type TestSymbol struct {
	File           string   `json:"file"`
	Name           string   `json:"name"`
	SkipCalls      int      `json:"skip_calls"`
	XFailCalls     int      `json:"xfail_calls,omitempty"`
	AssertionCalls int      `json:"assertion_calls"`
	BuildTags      []string `json:"build_tags,omitempty"`
}

// Baseline registra o estado verificável do repositório antes de qualquer alteração do agente.
// Deve ser armazenada fora do workspace gravável pelo agente.
type Baseline struct {
	ID                string               `json:"id"`
	TaskID            string               `json:"task_id"`
	ProjectID         string               `json:"project_id"`
	Profile           ValidationProfile    `json:"profile,omitempty"`
	DocPolicy         *DocValidationPolicy `json:"doc_policy,omitempty"`
	BaseCommit        string               `json:"base_commit"`
	RepoClean         bool                 `json:"repo_clean"`
	ProtectedManifest selfguard.Manifest   `json:"protected_manifest"`
	TestInventory     []TestSymbol         `json:"test_inventory"`
	QualityFiles      map[string]string    `json:"quality_files"`
	OfficialCommands  []string             `json:"official_commands"`
	TestSummary       *TestRunSummary      `json:"test_summary,omitempty"`
	ToolVersions      map[string]string    `json:"tool_versions"`
	CapturedAt        time.Time            `json:"captured_at"`
	Duration          time.Duration        `json:"duration"`
	ContentHash       string               `json:"content_hash"`
}

// BaselineOptions configura a captura de baseline pré-tarefa.
type BaselineOptions struct {
	TaskID            string
	ProjectID         string
	Profile           ValidationProfile // padrão: ProfileGo
	DocPolicy         *DocValidationPolicy
	RepoDir           string
	PythonInterpreter string
	PythonVenvDir     string
	PythonFramework   PythonTestFramework
	OfficialCommands  []string
	BaselineSummary   *TestRunSummary // opcional quando já executado sob isolamento validado
}

// CaptureBaseline captura commit base, inventário AST de testes, hashes protegidos
// e configurações de qualidade, assinando a baseline com ContentHash SHA-256.
func CaptureBaseline(ctx context.Context, opts BaselineOptions) (Baseline, error) {
	start := time.Now()
	if strings.TrimSpace(opts.TaskID) == "" || strings.TrimSpace(opts.RepoDir) == "" {
		return Baseline{}, fmt.Errorf("%w: task_id and repo_dir are required", ErrBaselineMissing)
	}

	commit, err := runGitOut(ctx, opts.RepoDir, "rev-parse", "HEAD")
	if err != nil {
		return Baseline{}, fmt.Errorf("capture base commit: %w", err)
	}
	statusOut, err := runGitOut(ctx, opts.RepoDir, "status", "--porcelain")
	if err != nil {
		return Baseline{}, fmt.Errorf("capture git status: %w", err)
	}

	profile, err := NormalizeProfile(opts.Profile)
	if err != nil {
		return Baseline{}, err
	}

	manifest, err := selfguard.Snapshot(opts.RepoDir)
	if err != nil {
		return Baseline{}, fmt.Errorf("capture protected manifest: %w", err)
	}

	inventory, _, err := InspectTestsForProfile(ctx, profile, opts.RepoDir, opts.PythonInterpreter)
	if err != nil {
		return Baseline{}, fmt.Errorf("inspect tests AST (%s): %w", profile, err)
	}

	qualityFiles, err := hashQualityFilesForProfile(profile, opts.RepoDir)
	if err != nil {
		return Baseline{}, fmt.Errorf("hash quality files: %w", err)
	}

	cmds := opts.OfficialCommands
	if len(cmds) == 0 {
		switch profile {
		case ProfilePython:
			fw := DetectPythonFramework(opts.RepoDir)
			cmds = []string{
				"python3 [syntax_ast]",
				fmt.Sprintf("python3 [%s]", fw),
			}
		case ProfileDocumentation:
			cmds = []string{
				"praxis.doc.validate",
			}
		default:
			cmds = []string{
				"gofmt -l .",
				"go vet ./...",
				"go test -json -count=1 ./...",
				"go test -race -count=1 ./...",
			}
		}
	}

	gitVer, _ := runGitOut(ctx, opts.RepoDir, "--version")
	versions := map[string]string{
		"go":  runtime.Version(),
		"git": strings.TrimSpace(gitVer),
	}
	if profile == ProfileDocumentation {
		versions["doc_profile"] = "markdown-only"
	}
	if profile == ProfilePython {
		fw := opts.PythonFramework
		if fw == PythonFrameworkAuto {
			fw = DetectPythonFramework(opts.RepoDir)
		}
		versions["python_framework"] = string(fw)
		if pyRes, pyErr := InspectPythonAST(ctx, opts.PythonInterpreter, opts.RepoDir); pyErr == nil && pyRes.PythonVersion != "" {
			versions["python"] = pyRes.PythonVersion
		}
		if strings.TrimSpace(opts.PythonVenvDir) != "" {
			hostHome, _ := os.UserHomeDir()
			if vInfo, vErr := VerifyPythonVenv(opts.PythonVenvDir, hostHome); vErr == nil {
				versions["python_venv"] = vInfo.VenvDir
				versions["pyvenv_cfg_sha256"] = vInfo.PyvenvCfgSHA256
			}
		}
	}

	var docPol *DocValidationPolicy
	if profile == ProfileDocumentation {
		p := DefaultDocValidationPolicy()
		if opts.DocPolicy != nil {
			p = NormalizeDocValidationPolicy(*opts.DocPolicy)
		}
		docPol = &p
	}

	now := time.Now().UTC()
	b := Baseline{
		ID:                fmt.Sprintf("base-%s-%d", opts.TaskID, now.UnixNano()),
		TaskID:            opts.TaskID,
		ProjectID:         opts.ProjectID,
		Profile:           profile,
		DocPolicy:         docPol,
		BaseCommit:        strings.TrimSpace(commit),
		RepoClean:         strings.TrimSpace(statusOut) == "",
		ProtectedManifest: manifest,
		TestInventory:     inventory,
		QualityFiles:      qualityFiles,
		OfficialCommands:  cmds,
		TestSummary:       opts.BaselineSummary,
		ToolVersions:      versions,
		CapturedAt:        now,
		Duration:          time.Since(start),
	}

	hash, err := computeBaselineHash(b)
	if err != nil {
		return Baseline{}, err
	}
	b.ContentHash = hash
	return b, nil
}

// VerifyBaselineIntegrity comprova que a baseline está completa e não foi adulterada.
func VerifyBaselineIntegrity(b Baseline) error {
	if strings.TrimSpace(b.ID) == "" || strings.TrimSpace(b.BaseCommit) == "" || strings.TrimSpace(b.ContentHash) == "" {
		return ErrBaselineMissing
	}
	expected, err := computeBaselineHash(b)
	if err != nil {
		return err
	}
	if b.ContentHash != expected {
		return fmt.Errorf("%w: expected %s, got %s", ErrBaselineTampered, expected, b.ContentHash)
	}
	return nil
}

// VerifyBaselineAgainst valida a integridade interna da baseline E comprova que ela
// corresponde exatamente ao hash confiável mantido separadamente pelo supervisor.
func VerifyBaselineAgainst(b Baseline, expectedContentHash string) error {
	if err := VerifyBaselineIntegrity(b); err != nil {
		return err
	}
	if strings.TrimSpace(expectedContentHash) == "" || b.ContentHash != expectedContentHash {
		return fmt.Errorf("%w: baseline hash %s does not match supervisor reference %s", ErrBaselineTampered, b.ContentHash, expectedContentHash)
	}
	return nil
}

func computeBaselineHash(b Baseline) (string, error) {
	cp := b
	cp.ContentHash = ""
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// InspectGoTestsAST percorre arquivos *_test.go usando go/parser e go/ast para listar
// funções Test*, chamadas t.Skip*, build tags e contagem heurística de asserções.
func InspectGoTestsAST(rootDir string) ([]TestSymbol, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var symbols []TestSymbol

	err = filepath.WalkDir(absRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}

		rel, err := filepath.Rel(absRoot, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)

		fileAST, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return fmt.Errorf("parse test file %q: %w", relSlash, err)
		}

		buildTags := extractBuildTags(fileAST)
		for _, decl := range fileAST.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") {
				continue
			}
			skips, asserts := inspectFuncBody(fn.Body)
			symbols = append(symbols, TestSymbol{
				File:           relSlash,
				Name:           fn.Name.Name,
				SkipCalls:      skips,
				AssertionCalls: asserts,
				BuildTags:      buildTags,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(symbols, func(i, j int) bool {
		if symbols[i].File != symbols[j].File {
			return symbols[i].File < symbols[j].File
		}
		return symbols[i].Name < symbols[j].Name
	})
	return symbols, nil
}

func extractBuildTags(f *ast.File) []string {
	var tags []string
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			text := strings.TrimSpace(c.Text)
			if strings.HasPrefix(text, "//go:build") || strings.HasPrefix(text, "// +build") {
				tags = append(tags, text)
			}
		}
	}
	sort.Strings(tags)
	return tags
}

func inspectFuncBody(body *ast.BlockStmt) (skipCalls int, assertionCalls int) {
	if body == nil {
		return 0, 0
	}
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Skip", "Skipf", "SkipNow":
			skipCalls++
		case "Fatal", "Fatalf", "Error", "Errorf", "Fail", "FailNow":
			assertionCalls++
		}
		return true
	})
	return skipCalls, assertionCalls
}

func hashQualityFilesForProfile(profile ValidationProfile, rootDir string) (map[string]string, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	candidates := []string{"Makefile", "go.mod", "go.sum", "AGENTS.md"}
	if profile == ProfilePython {
		candidates = []string{
			"Makefile", "AGENTS.md",
			"pyproject.toml", "pytest.ini", "setup.cfg", "setup.py", "tox.ini",
			"conftest.py", "requirements.txt", "requirements-dev.txt", "requirements-test.txt",
			"poetry.lock", "uv.lock", ".flake8", "ruff.toml", ".ruff.toml",
		}
	} else if profile == ProfileDocumentation {
		candidates = []string{"Makefile", "AGENTS.md"}
		if entries, err := os.ReadDir(absRoot); err == nil {
			for _, e := range entries {
				if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".yyp") {
					candidates = append(candidates, e.Name())
				}
			}
		}
	}
	for _, rel := range candidates {
		full := filepath.Join(absRoot, rel)
		if h, err := sha256File(full); err == nil {
			out[rel] = h
		}
	}
	// Inclui arquivos sob .github/workflows se existirem.
	wfDir := filepath.Join(absRoot, ".github", "workflows")
	if entries, err := os.ReadDir(wfDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			rel := filepath.ToSlash(filepath.Join(".github", "workflows", e.Name()))
			if h, err := sha256File(filepath.Join(wfDir, e.Name())); err == nil {
				out[rel] = h
			}
		}
	}
	return out, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func runGitOut(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w (%s)", args, err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
