package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"praxis/internal/task"
)

// RiskLevel classifica o risco operacional de uma ferramenta determinística registrada.
type RiskLevel string

const (
	RiskLow    RiskLevel = "low"
	RiskMedium RiskLevel = "medium"
	RiskHigh   RiskLevel = "high"
)

var (
	ErrToolNotRegistered = errors.New("tool not registered")
	ErrToolDuplicate     = errors.New("tool already registered")
	ErrToolUnauthorized  = errors.New("tool requires higher authorization level")
	ErrInvalidToolInput  = errors.New("invalid tool input")
	ErrPathOutOfScope    = errors.New("path escapes authorized workspace")
)

// ExecContext fornece o contexto de execução controlado para uma ferramenta.
type ExecContext struct {
	WorkDir        string
	Timeout        time.Duration
	MaxOutputBytes int
	CmdExecutor    *CommandExecutor
}

// Output representa o resultado estruturado retornado por qualquer ferramenta registrada.
type Output struct {
	Summary  string
	ExitCode int
	Stdout   string
	Stderr   string
	Duration time.Duration
	Data     map[string]any
}

// Handler executa a lógica determinística de uma ferramenta registrada.
type Handler func(ctx context.Context, ec ExecContext, input map[string]any) (Output, error)

// ToolSpec descreve os metadados obrigatórios e a implementação explícita de uma ferramenta.
type ToolSpec struct {
	ID                 string         `json:"id"`
	Version            string         `json:"version"`
	Description        string         `json:"description"`
	InputContract      string         `json:"input_contract"`
	OutputContract     string         `json:"output_contract"`
	SupportedLanguages []string       `json:"supported_languages,omitempty"`
	RequiredAuthLevel  task.AuthLevel `json:"required_auth_level"`
	SideEffects        string         `json:"side_effects"`
	Timeout            time.Duration  `json:"timeout"`
	MaxOutputBytes     int            `json:"max_output_bytes"`
	Dependencies       []string       `json:"dependencies,omitempty"`
	Cacheable          bool           `json:"cacheable"`
	CacheKeyFields     []string       `json:"cache_key_fields,omitempty"`
	ValidationStrategy string         `json:"validation_strategy,omitempty"`
	Provenance         string         `json:"provenance"`
	Risk               RiskLevel      `json:"risk"`
	Run                Handler        `json:"-"`
}

// ProposedToolStage define o ciclo obrigatório de revisão para futuras ferramentas propostas por IA.
// Nenhuma ferramenta proposta pode ser registrada ou executada automaticamente sem passar pelas 6 etapas.
type ProposedToolStage string

const (
	ProposalStageIsolatedImpl     ProposedToolStage = "1_isolated_implementation"
	ProposalStageIndependentTests ProposedToolStage = "2_independent_tests"
	ProposalStagePermissionReview ProposedToolStage = "3_permission_review"
	ProposalStageHumanApproval    ProposedToolStage = "4_human_approval"
	ProposalStageVersionedReg     ProposedToolStage = "5_versioned_registration"
	ProposalStageDeterministicUse ProposedToolStage = "6_deterministic_reuse"
)

// ToolProposalContract define o contrato arquitetural para futuras ferramentas criadas por agentes.
type ToolProposalContract struct {
	ToolID             string            `json:"tool_id"`
	ProposedVersion    string            `json:"proposed_version"`
	CurrentStage       ProposedToolStage `json:"current_stage"`
	AuthorOrigin       string            `json:"author_origin"`
	IndependentTestsOK bool              `json:"independent_tests_ok"`
	PermissionReviewOK bool              `json:"permission_review_ok"`
	HumanApprovedBy    string            `json:"human_approved_by,omitempty"`
	AutoInstallAllowed bool              `json:"auto_install_allowed"` // sempre false
}

// Registry mantém o catálogo fechado e auditável de ferramentas determinísticas confiáveis.
type Registry struct {
	mu       sync.RWMutex
	tools    map[string]ToolSpec
	executor *CommandExecutor
}

// NewRegistry cria um catálogo vazio associado a um executor controlado.
func NewRegistry(executor *CommandExecutor) *Registry {
	if executor == nil {
		executor = NewCommandExecutor([]string{"git", "go"})
	}
	return &Registry{
		tools:    make(map[string]ToolSpec),
		executor: executor,
	}
}

// Register inclui explicitamente uma ferramenta validada no catálogo.
func (r *Registry) Register(spec ToolSpec) error {
	if strings.TrimSpace(spec.ID) == "" || strings.TrimSpace(spec.Version) == "" || spec.Run == nil {
		return fmt.Errorf("%w: id, version, and handler are required", ErrInvalidToolInput)
	}
	if spec.Timeout <= 0 {
		spec.Timeout = 30 * time.Second
	}
	if spec.MaxOutputBytes <= 0 {
		spec.MaxOutputBytes = DefaultMaxOutputBytes
	}
	if strings.TrimSpace(spec.SideEffects) == "" {
		spec.SideEffects = "read_only"
	}
	if strings.TrimSpace(spec.Provenance) == "" {
		spec.Provenance = "builtin/praxis"
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.tools[spec.ID]; exists {
		return fmt.Errorf("%w: %q", ErrToolDuplicate, spec.ID)
	}
	r.tools[spec.ID] = spec
	return nil
}

// Get retorna a especificação de uma ferramenta registrada.
func (r *Registry) Get(id string) (ToolSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	spec, ok := r.tools[id]
	return spec, ok
}

// List retorna todas as especificações registradas em ordem determinística por ID.
func (r *Registry) List() []ToolSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]ToolSpec, 0, len(r.tools))
	for _, spec := range r.tools {
		out = append(out, spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Execute valida registro, nível de autorização e timeout antes de acionar a ferramenta.
func (r *Registry) Execute(ctx context.Context, id string, authLevel task.AuthLevel, workDir string, taskTimeout time.Duration, input map[string]any) (Output, error) {
	spec, ok := r.Get(id)
	if !ok {
		return Output{}, fmt.Errorf("%w: %q", ErrToolNotRegistered, id)
	}
	if authLevel < spec.RequiredAuthLevel {
		return Output{}, fmt.Errorf("%w: tool %q requires level %d, task has %d", ErrToolUnauthorized, id, spec.RequiredAuthLevel, authLevel)
	}

	timeout := spec.Timeout
	if taskTimeout > 0 && taskTimeout < timeout {
		timeout = taskTimeout
	}

	ec := ExecContext{
		WorkDir:        workDir,
		Timeout:        timeout,
		MaxOutputBytes: spec.MaxOutputBytes,
		CmdExecutor:    r.executor,
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	out, err := spec.Run(execCtx, ec, input)
	if out.Duration == 0 {
		out.Duration = time.Since(start)
	}
	return out, err
}

// NewDefaultRegistry registra o catálogo inicial de 4 ferramentas determinísticas da Fase 1.2.
func NewDefaultRegistry() *Registry {
	reg := NewRegistry(NewCommandExecutor([]string{"git", "go"}))

	_ = reg.Register(ToolSpec{
		ID:                "hash.sha256",
		Version:           "1.0.0",
		Description:       "Calcula o hash SHA-256 de um arquivo autorizado dentro do diretório de trabalho.",
		InputContract:     `{"path": "<caminho relativo ao workspace>"}`,
		OutputContract:    `{"path": "<rel>", "sha256": "<hex>", "bytes": <int64>}`,
		RequiredAuthLevel: task.AuthLevelObserve,
		Timeout:           10 * time.Second,
		MaxOutputBytes:    8 * 1024,
		Risk:              RiskLow,
		Run:               runHashSHA256,
	})

	_ = reg.Register(ToolSpec{
		ID:                "git.inspect",
		Version:           "1.0.0",
		Description:       "Inspeciona branch atual, commit HEAD e status resumido de um repositório Git autorizado.",
		InputContract:     `{"repo_dir": "<opcional, relativo ao workspace>"}`,
		OutputContract:    `{"branch": "<string>", "head": "<string>", "status": "<string>"}`,
		RequiredAuthLevel: task.AuthLevelObserve,
		Timeout:           15 * time.Second,
		MaxOutputBytes:    32 * 1024,
		Risk:              RiskLow,
		Run:               runGitInspect,
	})

	_ = reg.Register(ToolSpec{
		ID:                "go.test",
		Version:           "1.0.0",
		Description:       "Executa 'go test -count=1 ./...' em um módulo Go controlado dentro do workspace.",
		InputContract:     `{"module_dir": "<opcional, relativo ao workspace>"}`,
		OutputContract:    `{"exit_code": <int>, "stdout": "<string>", "stderr": "<string>"}`,
		RequiredAuthLevel: task.AuthLevelDevLocal,
		Timeout:           60 * time.Second,
		MaxOutputBytes:    64 * 1024,
		Risk:              RiskMedium,
		Run:               runGoTest,
	})

	_ = reg.Register(ToolSpec{
		ID:                "exec.measure",
		Version:           "1.0.0",
		Description:       "Coleta e consolida duração e resultado factual de operações registradas.",
		InputContract:     `{"label": "<string>", "durations_ms": [<int|float>], "exit_codes": [<int>]}`,
		OutputContract:    `{"label": "<string>", "count": <int>, "succeeded": <int>, "failed": <int>, "total_duration_ms": <int64>}`,
		RequiredAuthLevel: task.AuthLevelObserve,
		Timeout:           5 * time.Second,
		MaxOutputBytes:    8 * 1024,
		Risk:              RiskLow,
		Run:               runExecMeasure,
	})

	_ = reg.Register(ToolSpec{
		ID:                "go.test.inventory",
		Version:           "1.0.0",
		Description:       "Inventaria funções Test* e chamadas t.Skip* via AST Go nativo (sem execução e sem IA).",
		InputContract:     `{"dir": "<opcional, relativo ao workspace>"}`,
		OutputContract:    `{"test_count": <int>, "skip_count": <int>, "tests": [<string>]}`,
		RequiredAuthLevel: task.AuthLevelObserve,
		Timeout:           10 * time.Second,
		MaxOutputBytes:    32 * 1024,
		Risk:              RiskLow,
		Run:               runGoTestInventory,
	})

	registerExtendedTools(reg)
	return reg
}

func resolveWithinWorkspace(workDir, rel string) (string, error) {
	if strings.ContainsRune(rel, '\x00') {
		return "", fmt.Errorf("%w: path contains null byte", ErrPathOutOfScope)
	}
	base, err := filepath.Abs(workDir)
	if err != nil {
		return "", err
	}
	if realBase, rErr := filepath.EvalSymlinks(base); rErr == nil {
		base = realBase
	}
	if strings.TrimSpace(rel) == "" {
		return base, nil
	}
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("%w: absolute path %q is not allowed", ErrPathOutOfScope, rel)
	}
	target := filepath.Clean(filepath.Join(base, rel))
	diff, err := filepath.Rel(base, target)
	if err != nil || diff == ".." || strings.HasPrefix(diff, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q escapes workspace", ErrPathOutOfScope, rel)
	}
	if realTarget, rErr := filepath.EvalSymlinks(target); rErr == nil {
		realDiff, dErr := filepath.Rel(base, realTarget)
		if dErr != nil || realDiff == ".." || strings.HasPrefix(realDiff, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: symlink %q escapes workspace", ErrPathOutOfScope, rel)
		}
	}
	return target, nil
}

func runHashSHA256(ctx context.Context, ec ExecContext, input map[string]any) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, mapCtxErr(err)
	}
	rawPath, _ := input["path"].(string)
	if strings.TrimSpace(rawPath) == "" {
		return Output{}, fmt.Errorf("%w: hash.sha256 requires 'path'", ErrInvalidToolInput)
	}

	target, err := resolveWithinWorkspace(ec.WorkDir, rawPath)
	if err != nil {
		return Output{}, err
	}

	f, err := os.Open(target)
	if err != nil {
		return Output{}, fmt.Errorf("open %q: %w", rawPath, err)
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return Output{}, fmt.Errorf("hash %q: %w", rawPath, err)
	}
	sum := hex.EncodeToString(h.Sum(nil))

	return Output{
		Summary:  fmt.Sprintf("sha256(%s)=%s", rawPath, sum),
		ExitCode: 0,
		Stdout:   sum,
		Data: map[string]any{
			"path":   rawPath,
			"sha256": sum,
			"bytes":  n,
		},
	}, nil
}

func runGitInspect(ctx context.Context, ec ExecContext, input map[string]any) (Output, error) {
	relDir, _ := input["repo_dir"].(string)
	targetDir, err := resolveWithinWorkspace(ec.WorkDir, relDir)
	if err != nil {
		return Output{}, err
	}

	branchRes, err := ec.CmdExecutor.Run(ctx, CommandRequest{
		ToolID:         "git.inspect",
		Executable:     "git",
		Args:           []string{"rev-parse", "--abbrev-ref", "HEAD"},
		WorkDir:        targetDir,
		Timeout:        ec.Timeout,
		MaxOutputBytes: ec.MaxOutputBytes,
	})
	if err != nil {
		return Output{ExitCode: branchRes.ExitCode, Stdout: branchRes.Stdout, Stderr: branchRes.Stderr}, err
	}

	headRes, err := ec.CmdExecutor.Run(ctx, CommandRequest{
		ToolID:         "git.inspect",
		Executable:     "git",
		Args:           []string{"rev-parse", "--short", "HEAD"},
		WorkDir:        targetDir,
		Timeout:        ec.Timeout,
		MaxOutputBytes: ec.MaxOutputBytes,
	})
	if err != nil {
		return Output{ExitCode: headRes.ExitCode, Stdout: headRes.Stdout, Stderr: headRes.Stderr}, err
	}

	statusRes, err := ec.CmdExecutor.Run(ctx, CommandRequest{
		ToolID:         "git.inspect",
		Executable:     "git",
		Args:           []string{"status", "--short"},
		WorkDir:        targetDir,
		Timeout:        ec.Timeout,
		MaxOutputBytes: ec.MaxOutputBytes,
	})
	if err != nil {
		return Output{ExitCode: statusRes.ExitCode, Stdout: statusRes.Stdout, Stderr: statusRes.Stderr}, err
	}

	branch := strings.TrimSpace(branchRes.Stdout)
	head := strings.TrimSpace(headRes.Stdout)
	status := strings.TrimSpace(statusRes.Stdout)

	return Output{
		Summary:  fmt.Sprintf("git branch=%s head=%s", branch, head),
		ExitCode: 0,
		Stdout:   status,
		Duration: branchRes.Duration + headRes.Duration + statusRes.Duration,
		Data: map[string]any{
			"branch": branch,
			"head":   head,
			"status": status,
		},
	}, nil
}

func runGoTest(ctx context.Context, ec ExecContext, input map[string]any) (Output, error) {
	relDir, _ := input["module_dir"].(string)
	targetDir, err := resolveWithinWorkspace(ec.WorkDir, relDir)
	if err != nil {
		return Output{}, err
	}

	res, err := ec.CmdExecutor.Run(ctx, CommandRequest{
		ToolID:         "go.test",
		Executable:     "go",
		Args:           []string{"test", "-count=1", "./..."},
		WorkDir:        targetDir,
		Timeout:        ec.Timeout,
		MaxOutputBytes: ec.MaxOutputBytes,
	})
	out := Output{
		Summary:  fmt.Sprintf("go test exit=%d", res.ExitCode),
		ExitCode: res.ExitCode,
		Stdout:   res.Stdout,
		Stderr:   res.Stderr,
		Duration: res.Duration,
		Data: map[string]any{
			"exit_code":        res.ExitCode,
			"stdout_truncated": res.StdoutTruncated,
			"stderr_truncated": res.StderrTruncated,
		},
	}
	return out, err
}

func runExecMeasure(ctx context.Context, _ ExecContext, input map[string]any) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, mapCtxErr(err)
	}
	label, _ := input["label"].(string)
	if strings.TrimSpace(label) == "" {
		label = "measurement"
	}

	var totalMs int64
	if rawDurs, ok := input["durations_ms"].([]int64); ok {
		for _, d := range rawDurs {
			totalMs += d
		}
	}

	succeeded, failed := 0, 0
	if rawCodes, ok := input["exit_codes"].([]int); ok {
		for _, c := range rawCodes {
			if c == 0 {
				succeeded++
			} else {
				failed++
			}
		}
	}

	count := succeeded + failed
	return Output{
		Summary:  fmt.Sprintf("%s: count=%d succeeded=%d failed=%d total_ms=%d", label, count, succeeded, failed, totalMs),
		ExitCode: 0,
		Data: map[string]any{
			"label":             label,
			"count":             count,
			"succeeded":         succeeded,
			"failed":            failed,
			"total_duration_ms": totalMs,
		},
	}, nil
}

func runGoTestInventory(ctx context.Context, ec ExecContext, input map[string]any) (Output, error) {
	if err := ctx.Err(); err != nil {
		return Output{}, mapCtxErr(err)
	}
	relDir, _ := input["dir"].(string)
	targetDir, err := resolveWithinWorkspace(ec.WorkDir, relDir)
	if err != nil {
		return Output{}, err
	}

	fset := token.NewFileSet()
	var testNames []string
	skipCount := 0

	err = filepath.WalkDir(targetDir, func(path string, d os.DirEntry, walkErr error) error {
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
		rel, _ := filepath.Rel(targetDir, path)
		f, pErr := parser.ParseFile(fset, path, nil, 0)
		if pErr != nil {
			return pErr
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") {
				continue
			}
			testNames = append(testNames, filepath.ToSlash(rel)+"::"+fn.Name.Name)
			if fn.Body != nil {
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if call, ok := n.(*ast.CallExpr); ok {
						if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
							if sel.Sel.Name == "Skip" || sel.Sel.Name == "Skipf" || sel.Sel.Name == "SkipNow" {
								skipCount++
							}
						}
					}
					return true
				})
			}
		}
		return nil
	})
	if err != nil {
		return Output{ExitCode: 1}, err
	}
	sort.Strings(testNames)
	return Output{
		Summary:  fmt.Sprintf("inventory: tests=%d skips=%d", len(testNames), skipCount),
		ExitCode: 0,
		Data: map[string]any{
			"test_count": len(testNames),
			"skip_count": skipCount,
			"tests":      testNames,
		},
	}, nil
}
