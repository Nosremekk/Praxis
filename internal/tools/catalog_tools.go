package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"

	"praxis/internal/task"
)

func registerExtendedTools(reg *Registry) {
	_ = reg.Register(ToolSpec{
		ID:                 "git.repo.inventory",
		Version:            "1.1.0",
		Description:        "Inventaria arquivos rastreados, extensões, diretórios, categorias e metadados básicos de um repositório Git sem executar código.",
		InputContract:      `{"include_hashes": <bool opcional>, "include_files": <bool opcional>}`,
		OutputContract:     `{"git_root": "<path>", "branch": "<str>", "baseline_commit": "<sha>", "total_tracked_files": <int>, "by_category": {...}}`,
		SupportedLanguages: []string{"any"},
		RequiredAuthLevel:  task.AuthLevelObserve,
		SideEffects:        "read_only",
		Dependencies:       []string{"git"},
		Cacheable:          true,
		CacheKeyFields:     []string{"project_id", "baseline_commit", "include_hashes", "include_files"},
		ValidationStrategy: "git ls-files -z + Lstat",
		Provenance:         "builtin/praxis",
		Risk:               RiskLow,
		Run:                runGitRepoInventoryTool,
	})

	_ = reg.Register(ToolSpec{
		ID:                 "git.history",
		Version:            "1.0.0",
		Description:        "Retorna histórico resumido de commits recentes de um repositório Git.",
		InputContract:      `{"limit": <int opcional, padrão 10, máx 50>}`,
		OutputContract:     `{"commits": [{"hash": "<sha>", "date": "<iso>", "subject": "<str>"}]}`,
		SupportedLanguages: []string{"any"},
		RequiredAuthLevel:  task.AuthLevelObserve,
		SideEffects:        "read_only",
		Dependencies:       []string{"git"},
		Cacheable:          true,
		CacheKeyFields:     []string{"project_id", "baseline_commit", "limit"},
		ValidationStrategy: "git log --format",
		Provenance:         "builtin/praxis",
		Risk:               RiskLow,
		Run:                runGitHistoryTool,
	})

	_ = reg.Register(ToolSpec{
		ID:                 "git.diff.summary",
		Version:            "1.0.0",
		Description:        "Retorna lista estruturada de arquivos modificados entre dois commits ou contra HEAD.",
		InputContract:      `{"base": "<commit>", "head": "<opcional, padrão HEAD>"}`,
		OutputContract:     `{"base": "<sha>", "head": "<sha>", "files": [{"status": "<A|M|D>", "path": "<rel>"}]}`,
		SupportedLanguages: []string{"any"},
		RequiredAuthLevel:  task.AuthLevelObserve,
		SideEffects:        "read_only",
		Dependencies:       []string{"git"},
		Cacheable:          true,
		CacheKeyFields:     []string{"project_id", "base", "head"},
		ValidationStrategy: "git diff --name-status",
		Provenance:         "builtin/praxis",
		Risk:               RiskLow,
		Run:                runGitDiffSummaryTool,
	})

	_ = reg.Register(ToolSpec{
		ID:                 "fs.search",
		Version:            "1.0.0",
		Description:        "Busca textual determinística e limitada em arquivos de texto dentro do workspace (ignora binários e symlinks externos).",
		InputContract:      `{"query": "<string obrigatória>", "max_matches": <int opcional, padrão 50>, "prefix": "<subpasta opcional>"}`,
		OutputContract:     `{"query": "<str>", "matches": [{"file": "<rel>", "line": <int>, "text": "<str>"}], "truncated": <bool>}`,
		SupportedLanguages: []string{"any"},
		RequiredAuthLevel:  task.AuthLevelObserve,
		SideEffects:        "read_only",
		Cacheable:          true,
		CacheKeyFields:     []string{"project_id", "baseline_commit", "query", "prefix", "max_matches"},
		ValidationStrategy: "bounded line scan without shell",
		Provenance:         "builtin/praxis",
		Risk:               RiskLow,
		Run:                runFSSearchTool,
	})

	_ = reg.Register(ToolSpec{
		ID:                 "fs.read_range",
		Version:            "1.0.0",
		Description:        "Lê um intervalo limitado de linhas de um arquivo regular de texto dentro do workspace (rejeita binários, symlinks e hardlinks).",
		InputContract:      `{"path": "<rel obrigatório>", "start_line": <int>=1, "end_line": <int>=200}`,
		OutputContract:     `{"path": "<rel>", "start_line": <int>, "end_line": <int>, "total_lines": <int>, "content": "<str>"}`,
		SupportedLanguages: []string{"any"},
		RequiredAuthLevel:  task.AuthLevelObserve,
		SideEffects:        "read_only",
		Cacheable:          true,
		CacheKeyFields:     []string{"project_id", "baseline_commit", "path", "start_line", "end_line"},
		ValidationStrategy: "Lstat + regular/text check + bounded read",
		Provenance:         "builtin/praxis",
		Risk:               RiskLow,
		Run:                runFSReadRangeTool,
	})

	_ = reg.Register(ToolSpec{
		ID:                 "go.symbols",
		Version:            "1.0.0",
		Description:        "Extrai módulos, pacotes, imports, tipos, funções e testes Go via go/parser + go/ast e lê go.mod sem compilar.",
		InputContract:      `{"dir": "<opcional, relativo ao workspace>"}`,
		OutputContract:     `{"module": "<str>", "dependencies": [...], "packages": [...], "functions": [...], "types": [...], "test_count": <int>}`,
		SupportedLanguages: []string{"go"},
		RequiredAuthLevel:  task.AuthLevelObserve,
		SideEffects:        "read_only",
		Cacheable:          true,
		CacheKeyFields:     []string{"project_id", "baseline_commit", "dir"},
		ValidationStrategy: "go/parser AST",
		Provenance:         "builtin/praxis",
		Risk:               RiskLow,
		Run:                runGoSymbolsTool,
	})

	_ = reg.Register(ToolSpec{
		ID:                 "python.symbols",
		Version:            "1.0.0",
		Description:        "Extrai módulos, classes, funções, imports e dependências Python via AST (python3 -I -S -B) sem importar nem executar código do projeto.",
		InputContract:      `{"dir": "<opcional, relativo ao workspace>"}`,
		OutputContract:     `{"modules": [...], "dependencies": [...], "test_count": <int>}`,
		SupportedLanguages: []string{"python"},
		RequiredAuthLevel:  task.AuthLevelObserve,
		SideEffects:        "read_only",
		Dependencies:       []string{"python3"},
		Cacheable:          true,
		CacheKeyFields:     []string{"project_id", "baseline_commit", "dir"},
		ValidationStrategy: "python3 -I -S -B ast.parse",
		Provenance:         "builtin/praxis",
		Risk:               RiskLow,
		Run:                runPythonSymbolsTool,
	})

	_ = reg.Register(ToolSpec{
		ID:                 "doc.references",
		Version:            "1.0.0",
		Description:        "Extrai títulos, links locais e referências de arquivos de documentos Markdown.",
		InputContract:      `{"path": "<caminho relativo ao .md>"}`,
		OutputContract:     `{"path": "<rel>", "headings": [...], "links": [...], "code_refs": [...]}`,
		SupportedLanguages: []string{"markdown", "any"},
		RequiredAuthLevel:  task.AuthLevelObserve,
		SideEffects:        "read_only",
		Cacheable:          true,
		CacheKeyFields:     []string{"project_id", "baseline_commit", "path"},
		ValidationStrategy: "deterministic Markdown scan",
		Provenance:         "builtin/praxis",
		Risk:               RiskLow,
		Run:                runDocReferencesTool,
	})

	_ = reg.Register(ToolSpec{
		ID:                 "gamemaker.inspect",
		Version:            "1.0.0",
		Description:        "Analisa projetos GameMaker (.yyp/.yy) sem compilar GML: recursos, hierarquia de objetos, eventos GML, scripts autorais, pastas virtuais e arquivos ausentes.",
		InputContract:      `{}`,
		OutputContract:     `{"project_file": "<yyp>", "resource_counts": {...}, "objects": [...], "missing_declared_files": [...]}`,
		SupportedLanguages: []string{"gamemaker", "gml"},
		RequiredAuthLevel:  task.AuthLevelObserve,
		SideEffects:        "read_only",
		Cacheable:          true,
		CacheKeyFields:     []string{"project_id", "baseline_commit"},
		ValidationStrategy: "safe .yyp/.yy JSON parsing",
		Provenance:         "builtin/praxis",
		Risk:               RiskLow,
		Run:                runGameMakerInspectTool,
	})
}

func runGitRepoInventoryTool(ctx context.Context, ec ExecContext, input map[string]any) (Output, error) {
	incHashes, _ := input["include_hashes"].(bool)
	incFiles, _ := input["include_files"].(bool)
	inv, err := InspectGitRepository(ctx, RepoInventoryOptions{
		RepoDir:          ec.WorkDir,
		IncludeKeyHashes: incHashes,
		IncludeFileList:  incFiles,
	})
	if err != nil {
		return Output{}, err
	}
	raw, _ := json.Marshal(inv)
	var data map[string]any
	_ = json.Unmarshal(raw, &data)
	return Output{
		Summary:  fmt.Sprintf("inventory: %d tracked files (%d bytes)", inv.TotalTrackedFiles, inv.TotalBytes),
		ExitCode: 0,
		Stdout:   string(raw),
		Data:     data,
	}, nil
}

func runGitHistoryTool(ctx context.Context, ec ExecContext, input map[string]any) (Output, error) {
	limit := 10
	if v, ok := input["limit"].(float64); ok && v > 0 {
		limit = int(v)
	}
	if limit > 50 {
		limit = 50
	}
	out, err := runGitReadOnly(ctx, ec.WorkDir, "log", fmt.Sprintf("-n%d", limit), "--format=%H|%cI|%s")
	if err != nil {
		return Output{}, err
	}
	var commits []map[string]string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 3)
		if len(parts) == 3 {
			commits = append(commits, map[string]string{
				"hash":    parts[0],
				"date":    parts[1],
				"subject": parts[2],
			})
		}
	}
	raw, _ := json.Marshal(map[string]any{"commits": commits})
	return Output{
		Summary:  fmt.Sprintf("git history: %d commit(s)", len(commits)),
		ExitCode: 0,
		Stdout:   string(raw),
		Data:     map[string]any{"commits": commits},
	}, nil
}

func runGitDiffSummaryTool(ctx context.Context, ec ExecContext, input map[string]any) (Output, error) {
	base, _ := input["base"].(string)
	head, _ := input["head"].(string)
	if strings.TrimSpace(base) == "" {
		return Output{}, fmt.Errorf("%w: git.diff.summary requires 'base' commit", ErrInvalidToolInput)
	}
	if strings.TrimSpace(head) == "" {
		head = "HEAD"
	}
	// Bloqueia injeção de flags via argumentos começando com '-'.
	if strings.HasPrefix(strings.TrimSpace(base), "-") || strings.HasPrefix(strings.TrimSpace(head), "-") {
		return Output{}, fmt.Errorf("%w: commit ref cannot start with '-'", ErrInvalidToolInput)
	}
	out, err := runGitReadOnly(ctx, ec.WorkDir, "diff", "--name-status", strings.TrimSpace(base), strings.TrimSpace(head))
	if err != nil {
		return Output{}, err
	}
	var files []map[string]string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		parts := strings.Fields(line)
		if len(parts) >= 2 {
			files = append(files, map[string]string{
				"status": parts[0],
				"path":   filepath.ToSlash(parts[len(parts)-1]),
			})
		}
	}
	res := map[string]any{"base": base, "head": head, "files": files}
	raw, _ := json.Marshal(res)
	return Output{
		Summary:  fmt.Sprintf("git diff %s..%s: %d file(s)", base, head, len(files)),
		ExitCode: 0,
		Stdout:   string(raw),
		Data:     res,
	}, nil
}

func runFSSearchTool(ctx context.Context, ec ExecContext, input map[string]any) (Output, error) {
	query, _ := input["query"].(string)
	if strings.TrimSpace(query) == "" {
		return Output{}, fmt.Errorf("%w: fs.search requires non-empty 'query'", ErrInvalidToolInput)
	}
	prefix, _ := input["prefix"].(string)
	maxMatches := 50
	if v, ok := input["max_matches"].(float64); ok && v > 0 {
		maxMatches = int(v)
	}
	if maxMatches > 200 {
		maxMatches = 200
	}

	root, err := resolveWithinWorkspace(ec.WorkDir, prefix)
	if err != nil {
		return Output{}, err
	}
	lowerQ := strings.ToLower(query)
	var matches []map[string]any
	truncated := false

	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, wErr error) error {
		if wErr != nil || ctx.Err() != nil {
			return wErr
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "__pycache__" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 512*1024 {
			return nil
		}
		if !detectTextFile(path) {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		rel, _ := filepath.Rel(ec.WorkDir, path)
		rel = filepath.ToSlash(rel)
		sc := bufio.NewScanner(f)
		lineNo := 0
		for sc.Scan() {
			lineNo++
			txt := sc.Text()
			if strings.Contains(strings.ToLower(txt), lowerQ) {
				if len(txt) > 240 {
					txt = txt[:240] + "..."
				}
				matches = append(matches, map[string]any{
					"file": rel,
					"line": lineNo,
					"text": txt,
				})
				if len(matches) >= maxMatches {
					truncated = true
					return filepath.SkipAll
				}
			}
		}
		return nil
	})

	res := map[string]any{"query": query, "matches": matches, "truncated": truncated}
	raw, _ := json.Marshal(res)
	return Output{
		Summary:  fmt.Sprintf("fs.search %q: %d match(es) (truncated=%t)", query, len(matches), truncated),
		ExitCode: 0,
		Stdout:   string(raw),
		Data:     res,
	}, nil
}

func runFSReadRangeTool(_ context.Context, ec ExecContext, input map[string]any) (Output, error) {
	relPath, _ := input["path"].(string)
	if strings.TrimSpace(relPath) == "" {
		return Output{}, fmt.Errorf("%w: fs.read_range requires 'path'", ErrInvalidToolInput)
	}
	target, err := resolveWithinWorkspace(ec.WorkDir, relPath)
	if err != nil {
		return Output{}, err
	}
	fi, err := os.Lstat(target)
	if err != nil {
		return Output{}, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return Output{}, fmt.Errorf("%w: symlink or non-regular file forbidden", ErrPathOutOfScope)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return Output{}, fmt.Errorf("%w: hardlink forbidden", ErrPathOutOfScope)
	}
	if fi.Size() > 1024*1024 {
		return Output{}, fmt.Errorf("%w: file exceeds 1 MiB limit", ErrInvalidToolInput)
	}
	if !detectTextFile(target) {
		return Output{}, fmt.Errorf("%w: binary file cannot be read as text range", ErrInvalidToolInput)
	}

	startLine := 1
	endLine := 200
	if v, ok := input["start_line"].(float64); ok && v >= 1 {
		startLine = int(v)
	}
	if v, ok := input["end_line"].(float64); ok && v >= float64(startLine) {
		endLine = int(v)
	}
	if endLine-startLine > 400 {
		endLine = startLine + 400
	}

	raw, err := os.ReadFile(target)
	if err != nil {
		return Output{}, err
	}
	lines := strings.Split(string(raw), "\n")
	total := len(lines)
	if startLine > total {
		return Output{}, fmt.Errorf("%w: start_line %d exceeds file length %d", ErrInvalidToolInput, startLine, total)
	}
	if endLine > total {
		endLine = total
	}
	slice := strings.Join(lines[startLine-1:endLine], "\n")
	res := map[string]any{
		"path":        filepath.ToSlash(relPath),
		"start_line":  startLine,
		"end_line":    endLine,
		"total_lines": total,
		"content":     slice,
	}
	outJSON, _ := json.Marshal(res)
	return Output{
		Summary:  fmt.Sprintf("read %s:%d-%d (%d total lines)", relPath, startLine, endLine, total),
		ExitCode: 0,
		Stdout:   string(outJSON),
		Data:     res,
	}, nil
}

func runGoSymbolsTool(_ context.Context, ec ExecContext, input map[string]any) (Output, error) {
	relDir, _ := input["dir"].(string)
	target, err := resolveWithinWorkspace(ec.WorkDir, relDir)
	if err != nil {
		return Output{}, err
	}

	modName, deps := parseGoModFile(filepath.Join(target, "go.mod"))
	fset := token.NewFileSet()
	pkgSet := make(map[string]struct{})
	var funcs, types []string
	testCount := 0

	_ = filepath.WalkDir(target, func(path string, d os.DirEntry, wErr error) error {
		if wErr != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(target, path)
		rel = filepath.ToSlash(rel)
		pkgSet[f.Name.Name] = struct{}{}
		for _, decl := range f.Decls {
			switch dt := decl.(type) {
			case *ast.FuncDecl:
				funcs = append(funcs, fmt.Sprintf("%s::%s", rel, dt.Name.Name))
				if strings.HasSuffix(rel, "_test.go") && strings.HasPrefix(dt.Name.Name, "Test") {
					testCount++
				}
			case *ast.GenDecl:
				for _, spec := range dt.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok {
						types = append(types, fmt.Sprintf("%s::%s", rel, ts.Name.Name))
					}
				}
			}
		}
		return nil
	})
	sort.Strings(funcs)
	sort.Strings(types)
	pkgs := sortedKeys(pkgSet)
	res := map[string]any{
		"module":       modName,
		"dependencies": deps,
		"packages":     pkgs,
		"functions":    funcs,
		"types":        types,
		"test_count":   testCount,
	}
	outJSON, _ := json.Marshal(res)
	return Output{
		Summary:  fmt.Sprintf("go.symbols: module=%s pkgs=%d types=%d funcs=%d tests=%d", modName, len(pkgs), len(types), len(funcs), testCount),
		ExitCode: 0,
		Stdout:   string(outJSON),
		Data:     res,
	}, nil
}

func parseGoModFile(path string) (string, []string) {
	raw, err := readRegularFileBounded(path, 256*1024)
	if err != nil {
		return "", nil
	}
	var mod string
	var deps []string
	inRequire := false
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "//") {
			continue
		}
		if strings.HasPrefix(t, "module ") {
			mod = strings.TrimSpace(strings.TrimPrefix(t, "module "))
		} else if strings.HasPrefix(t, "require (") {
			inRequire = true
		} else if inRequire && t == ")" {
			inRequire = false
		} else if inRequire {
			fields := strings.Fields(t)
			if len(fields) >= 2 {
				deps = append(deps, fields[0]+"@"+fields[1])
			}
		} else if strings.HasPrefix(t, "require ") {
			fields := strings.Fields(strings.TrimPrefix(t, "require "))
			if len(fields) >= 2 {
				deps = append(deps, fields[0]+"@"+fields[1])
			}
		}
	}
	return mod, deps
}

const pySymbolsScript = `import ast, json, os, sys
root = sys.argv[1]
mods = []
test_count = 0
for dp, dn, fn in os.walk(root):
    dn[:] = [d for d in sorted(dn) if d not in (".git", "__pycache__", ".venv", "venv", "node_modules")]
    for f in sorted(fn):
        if not f.endswith(".py"):
            continue
        full = os.path.join(dp, f)
        if os.path.islink(full):
            continue
        rel = os.path.relpath(full, root).replace(os.sep, "/")
        try:
            with open(full, "r", encoding="utf-8") as fh:
                tree = ast.parse(fh.read(), filename=rel)
        except Exception:
            continue
        classes, funcs, imports = [], [], []
        for node in tree.body:
            if isinstance(node, ast.ClassDef):
                classes.append(node.name)
            elif isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
                funcs.append(node.name)
                if node.name.startswith("test_"):
                    test_count += 1
            elif isinstance(node, ast.Import):
                for a in node.names:
                    imports.append(a.name)
            elif isinstance(node, ast.ImportFrom) and node.module:
                imports.append(node.module)
        mods.append({"file": rel, "classes": classes, "functions": funcs, "imports": sorted(set(imports))})
print(json.dumps({"modules": mods, "test_count": test_count}))
`

func runPythonSymbolsTool(ctx context.Context, ec ExecContext, input map[string]any) (Output, error) {
	relDir, _ := input["dir"].(string)
	target, err := resolveWithinWorkspace(ec.WorkDir, relDir)
	if err != nil {
		return Output{}, err
	}
	cmd := exec.CommandContext(ctx, "python3", "-I", "-S", "-B", "-c", pySymbolsScript, target)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return Output{}, fmt.Errorf("python3 AST scan failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	var parsed map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		return Output{}, err
	}
	parsed["dependencies"] = parsePythonDependencies(target)
	outJSON, _ := json.Marshal(parsed)
	return Output{
		Summary:  fmt.Sprintf("python.symbols: %d module(s)", lenSlice(parsed["modules"])),
		ExitCode: 0,
		Stdout:   string(outJSON),
		Data:     parsed,
	}, nil
}

func parsePythonDependencies(root string) []string {
	var deps []string
	if raw, err := readRegularFileBounded(filepath.Join(root, "requirements.txt"), 128*1024); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			t := strings.TrimSpace(line)
			if t != "" && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "-") {
				deps = append(deps, t)
			}
		}
	}
	if raw, err := readRegularFileBounded(filepath.Join(root, "pyproject.toml"), 128*1024); err == nil {
		re := regexp.MustCompile(`(?m)^\s*["']([A-Za-z0-9_.-]+(?:[<>=!~][^"']+)?)["']\s*,?\s*$`)
		for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
			if len(m) > 1 {
				deps = append(deps, m[1])
			}
		}
	}
	sort.Strings(deps)
	return deps
}

func runDocReferencesTool(_ context.Context, ec ExecContext, input map[string]any) (Output, error) {
	relPath, _ := input["path"].(string)
	if strings.TrimSpace(relPath) == "" {
		return Output{}, fmt.Errorf("%w: doc.references requires 'path'", ErrInvalidToolInput)
	}
	target, err := resolveWithinWorkspace(ec.WorkDir, relPath)
	if err != nil {
		return Output{}, err
	}
	raw, err := readRegularFileBounded(target, 512*1024)
	if err != nil {
		return Output{}, err
	}
	linkRe := regexp.MustCompile(`\[[^\]]*\]\(([^)]+)\)`)
	codeRe := regexp.MustCompile("`([^`\n]+)`")
	var headings, links, refs []string
	inFence := false
	for _, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(t, "#") {
			headings = append(headings, t)
		}
		for _, m := range linkRe.FindAllStringSubmatch(line, -1) {
			if len(m) > 1 {
				links = append(links, m[1])
			}
		}
		for _, m := range codeRe.FindAllStringSubmatch(line, -1) {
			if len(m) > 1 && strings.Contains(m[1], "/") {
				refs = append(refs, m[1])
			}
		}
	}
	res := map[string]any{
		"path":      filepath.ToSlash(relPath),
		"headings":  headings,
		"links":     links,
		"code_refs": refs,
	}
	outJSON, _ := json.Marshal(res)
	return Output{
		Summary:  fmt.Sprintf("doc.references(%s): %d headings, %d links, %d code_refs", relPath, len(headings), len(links), len(refs)),
		ExitCode: 0,
		Stdout:   string(outJSON),
		Data:     res,
	}, nil
}

func runGameMakerInspectTool(ctx context.Context, ec ExecContext, _ map[string]any) (Output, error) {
	gm, err := InspectGameMakerProject(ctx, ec.WorkDir)
	if err != nil {
		return Output{}, err
	}
	raw, _ := json.Marshal(gm)
	var data map[string]any
	_ = json.Unmarshal(raw, &data)
	return Output{
		Summary:  fmt.Sprintf("gamemaker.inspect(%s): objects=%d scripts=%d missing=%d", gm.ProjectFile, len(gm.Objects), len(gm.AuthorialScripts), len(gm.MissingDeclaredFiles)),
		ExitCode: 0,
		Stdout:   string(raw),
		Data:     data,
	}, nil
}

func lenSlice(v any) int {
	if s, ok := v.([]any); ok {
		return len(s)
	}
	return 0
}
