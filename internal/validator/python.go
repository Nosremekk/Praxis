package validator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/tools"
)

// PythonSyntaxError registra um erro de sintaxe detectado estaticamente via ast.parse/compile.
type PythonSyntaxError struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	Message string `json:"message"`
}

// PythonASTTestEntry representa uma função ou método de teste Python extraído via ast.
type PythonASTTestEntry struct {
	File           string `json:"file"`
	Name           string `json:"name"`
	Kind           string `json:"kind"` // "function" ou "method"
	SkipCalls      int    `json:"skip_calls"`
	XFailCalls     int    `json:"xfail_calls"`
	AssertionCalls int    `json:"assertion_calls"`
}

// PythonASTAuditResult consolida a saída JSON determinística da auditoria estática Python.
type PythonASTAuditResult struct {
	PythonVersion string               `json:"python_version"`
	TestFiles     []string             `json:"test_files"`
	Tests         []PythonASTTestEntry `json:"tests"`
	SyntaxErrors  []PythonSyntaxError  `json:"syntax_errors"`
}

// ToTestSymbols converte o inventário AST Python para o formato agnóstico TestSymbol.
func (r PythonASTAuditResult) ToTestSymbols() []TestSymbol {
	out := make([]TestSymbol, 0, len(r.Tests))
	for _, t := range r.Tests {
		out = append(out, TestSymbol{
			File:           t.File,
			Name:           t.Name,
			SkipCalls:      t.SkipCalls,
			XFailCalls:     t.XFailCalls,
			AssertionCalls: t.AssertionCalls,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// PythonVenvInfo registra metadados verificados de um virtualenv explicitamente autorizado.
type PythonVenvInfo struct {
	VenvDir                   string   `json:"venv_dir"`
	InterpreterPath           string   `json:"interpreter_path"`
	ResolvedInterpreterPath   string   `json:"resolved_interpreter_path"`
	PyvenvCfgHome             string   `json:"pyvenv_cfg_home,omitempty"`
	PyvenvCfgSHA256           string   `json:"pyvenv_cfg_sha256,omitempty"`
	IncludeSystemSitePackages bool     `json:"include_system_site_packages"`
	SitePackagesDir           string   `json:"site_packages_dir,omitempty"`
	PthImportFiles            []string `json:"pth_import_files,omitempty"`
}

// VerifyPythonVenv valida deterministicamente um virtualenv informado pelo supervisor antes
// de montá-lo em :ro no Bubblewrap: exige caminho absoluto, pyvenv.cfg íntegro, symlink de
// interpretador acessível sob mounts padrão (/usr, /bin, /lib, /lib64) e ausência de referências
// a caminhos sensíveis do host ou ao $HOME real.
func VerifyPythonVenv(venvDir, hostHomeDir string) (PythonVenvInfo, error) {
	raw := strings.TrimSpace(venvDir)
	if raw == "" {
		return PythonVenvInfo{}, fmt.Errorf("%w: empty python venv path", ErrPythonEnvIncompatible)
	}
	if !filepath.IsAbs(raw) {
		return PythonVenvInfo{}, fmt.Errorf("%w: python venv path %q must be absolute", ErrPythonEnvIncompatible, raw)
	}
	cleanVenv := filepath.Clean(raw)
	st, err := os.Stat(cleanVenv)
	if err != nil || !st.IsDir() {
		return PythonVenvInfo{}, fmt.Errorf("%w: python venv %q is not an accessible directory", ErrPythonEnvIncompatible, cleanVenv)
	}

	if hostHomeDir != "" {
		realHome, _ := filepath.Abs(hostHomeDir)
		if cleanVenv == filepath.Clean(realHome) {
			return PythonVenvInfo{}, fmt.Errorf("%w: real host HOME %q cannot be mounted as python venv", ErrPythonEnvIncompatible, cleanVenv)
		}
	}

	cfgPath := filepath.Join(cleanVenv, "pyvenv.cfg")
	cfgBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		return PythonVenvInfo{}, fmt.Errorf("%w: missing or unreadable pyvenv.cfg in %q", ErrPythonEnvIncompatible, cleanVenv)
	}
	cfgHash, _ := sha256File(cfgPath)

	info := PythonVenvInfo{
		VenvDir:         cleanVenv,
		InterpreterPath: filepath.Join(cleanVenv, "bin", "python3"),
		PyvenvCfgSHA256: cfgHash,
	}
	for _, line := range strings.Split(string(cfgBytes), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "home":
			info.PyvenvCfgHome = val
		case "include-system-site-packages":
			info.IncludeSystemSitePackages = strings.EqualFold(val, "true")
		}
	}
	if info.PyvenvCfgHome == "" {
		return info, fmt.Errorf("%w: pyvenv.cfg missing 'home' entry", ErrPythonEnvIncompatible)
	}
	if !isAllowedSandboxBasePath(info.PyvenvCfgHome, cleanVenv) {
		return info, fmt.Errorf("%w: pyvenv.cfg home %q points outside sandbox read-only mounts (/usr, /bin, /lib, /lib64)", ErrPythonEnvIncompatible, info.PyvenvCfgHome)
	}

	if _, err := os.Lstat(info.InterpreterPath); err != nil {
		return info, fmt.Errorf("%w: venv interpreter %q not found", ErrPythonEnvIncompatible, info.InterpreterPath)
	}
	resolvedPy, err := filepath.EvalSymlinks(info.InterpreterPath)
	if err != nil {
		return info, fmt.Errorf("%w: broken symlink for venv interpreter %q: %v", ErrPythonEnvIncompatible, info.InterpreterPath, err)
	}
	info.ResolvedInterpreterPath = resolvedPy
	if !isAllowedSandboxBasePath(resolvedPy, cleanVenv) {
		return info, fmt.Errorf("%w: resolved interpreter %q is not accessible inside Bubblewrap read-only system mounts", ErrPythonEnvIncompatible, resolvedPy)
	}

	// Verifica se há site-packages acessível dentro do venv (sem referências externas quebradas).
	matches, _ := filepath.Glob(filepath.Join(cleanVenv, "lib", "python*", "site-packages"))
	if len(matches) == 0 {
		matches, _ = filepath.Glob(filepath.Join(cleanVenv, "lib64", "python*", "site-packages"))
	}
	if len(matches) > 0 {
		info.SitePackagesDir = matches[0]
		// Verifica se arquivos .pth apontam para caminhos externos ao venv/sistema.
		pthFiles, _ := filepath.Glob(filepath.Join(info.SitePackagesDir, "*.pth"))
		for _, pth := range pthFiles {
			rawPth, rErr := os.ReadFile(pth)
			if rErr != nil {
				continue
			}
			for _, pline := range strings.Split(string(rawPth), "\n") {
				pline = strings.TrimSpace(pline)
				if pline == "" || strings.HasPrefix(pline, "#") {
					continue
				}
				if strings.HasPrefix(pline, "import ") {
					info.PthImportFiles = append(info.PthImportFiles, filepath.Base(pth))
					continue
				}
				if filepath.IsAbs(pline) && !isAllowedSandboxBasePath(pline, cleanVenv) {
					return info, fmt.Errorf("%w: .pth file %q references external path %q outside venv/sandbox", ErrPythonEnvIncompatible, filepath.Base(pth), pline)
				}
			}
		}
	}

	return info, nil
}

func isAllowedSandboxBasePath(path, venvDir string) bool {
	clean := filepath.Clean(path)
	for _, prefix := range []string{"/usr", "/bin", "/lib", "/lib64", "/etc/alternatives", filepath.Clean(venvDir)} {
		if clean == prefix || strings.HasPrefix(clean, prefix+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// pythonASTAuditScript inspeciona arquivos .py usando EXCLUSIVAMENTE ast.parse e compile()
// em memória (zero importação/execução do projeto, zero geração de .pyc).
const pythonASTAuditScript = `
import ast, json, os, sys

root = os.path.abspath(sys.argv[1])
skip_dirs = {'.git', '__pycache__', '.venv', 'venv', 'node_modules', '.pytest_cache', '.mypy_cache', '.ruff_cache', 'build', 'dist'}

def is_test_file(name):
    return name.endswith('.py') and (name.startswith('test_') or name.endswith('_test.py'))

def decorator_name(node):
    if isinstance(node, ast.Call):
        node = node.func
    parts = []
    cur = node
    while isinstance(cur, ast.Attribute):
        parts.append(cur.attr)
        cur = cur.value
    if isinstance(cur, ast.Name):
        parts.append(cur.id)
    return '.'.join(reversed(parts)).lower()

def inspect_func(fn):
    skips = 0
    xfails = 0
    asserts = 0
    for dec in fn.decorator_list:
        dname = decorator_name(dec)
        if dname in ('skip', 'unittest.skip', 'unittest.skipif', 'unittest.skipunless', 'pytest.mark.skip', 'pytest.mark.skipif', 'mark.skip', 'mark.skipif'):
            skips += 1
        elif dname in ('xfail', 'pytest.mark.xfail', 'mark.xfail', 'unittest.expectedfailure', 'expectedfailure'):
            xfails += 1
    for n in ast.walk(fn):
        if isinstance(n, ast.Assert):
            asserts += 1
        elif isinstance(n, ast.Call):
            cname = decorator_name(n.func)
            if cname in ('self.skiptest', 'pytest.skip', 'unittest.skiptest'):
                skips += 1
            elif cname in ('pytest.xfail',):
                xfails += 1
            elif '.assert' in cname or cname.startswith('assert') or cname == 'pytest.raises':
                asserts += 1
    return skips, xfails, asserts

test_files = []
tests = []
syntax_errors = []

for dirpath, dirnames, filenames in os.walk(root):
    dirnames[:] = sorted(d for d in dirnames if d not in skip_dirs)
    for fname in sorted(filenames):
        if not fname.endswith('.py'):
            continue
        full = os.path.join(dirpath, fname)
        rel = os.path.relpath(full, root).replace(os.sep, '/')
        try:
            with open(full, 'r', encoding='utf-8') as f:
                src = f.read()
        except Exception as e:
            syntax_errors.append({'file': rel, 'line': 0, 'col': 0, 'message': f'read error: {e}'})
            continue
        try:
            tree = ast.parse(src, filename=rel)
            compile(src, rel, 'exec', dont_inherit=True)
        except SyntaxError as e:
            syntax_errors.append({'file': rel, 'line': e.lineno or 0, 'col': e.offset or 0, 'message': str(e.msg)})
            continue
        if not is_test_file(fname):
            continue
        test_files.append(rel)
        for node in tree.body:
            if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)) and node.name.startswith('test_'):
                sk, xf, asrt = inspect_func(node)
                tests.append({'file': rel, 'name': node.name, 'kind': 'function', 'skip_calls': sk, 'xfail_calls': xf, 'assertion_calls': asrt})
            elif isinstance(node, ast.ClassDef):
                cls_skips = 0
                cls_xfails = 0
                for dec in node.decorator_list:
                    dname = decorator_name(dec)
                    if 'skip' in dname:
                        cls_skips += 1
                    elif 'xfail' in dname or 'expectedfailure' in dname:
                        cls_xfails += 1
                for item in node.body:
                    if isinstance(item, (ast.FunctionDef, ast.AsyncFunctionDef)) and item.name.startswith('test_'):
                        sk, xf, asrt = inspect_func(item)
                        tests.append({'file': rel, 'name': f'{node.name}.{item.name}', 'kind': 'method', 'skip_calls': sk + cls_skips, 'xfail_calls': xf + cls_xfails, 'assertion_calls': asrt})

out = {
    'python_version': f'{sys.version_info.major}.{sys.version_info.minor}.{sys.version_info.micro}',
    'test_files': sorted(test_files),
    'tests': tests,
    'syntax_errors': syntax_errors,
}
print(json.dumps(out))
`

// InspectPythonAST executa auditoria estrutural AST e compilação em memória via stdlib do Python,
// sem importar nem executar código do projeto e sem criar arquivos .pyc.
func InspectPythonAST(ctx context.Context, pythonBin, rootDir string) (PythonASTAuditResult, error) {
	py := strings.TrimSpace(pythonBin)
	if py == "" {
		py = "python3"
	}
	resolved, err := exec.LookPath(py)
	if err != nil {
		return PythonASTAuditResult{}, fmt.Errorf("%w: python interpreter %q not found: %v", ErrPythonEnvIncompatible, py, err)
	}
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return PythonASTAuditResult{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	// Usa -I -S -B: modo isolado, sem import site (bloqueia .pth, sitecustomize e usercustomize)
	// e sem gravação de .pyc. Diferencia auditoria estática de execução legítima de testes.
	cmd := exec.CommandContext(cctx, resolved, "-I", "-S", "-B", "-c", pythonASTAuditScript, absRoot)
	cmd.Env = []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"PYTHONDONTWRITEBYTECODE=1",
		"PYTHONNOUSERSITE=1",
		"LC_ALL=C.UTF-8",
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return PythonASTAuditResult{}, fmt.Errorf("python AST audit failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}
	var res PythonASTAuditResult
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &res); err != nil {
		return PythonASTAuditResult{}, fmt.Errorf("decode python AST audit json: %w", err)
	}
	return res, nil
}

// DetectPythonFramework determina o framework de testes a partir de configuração confiável
// do projeto (pytest.ini ou [tool.pytest em pyproject.toml); caso contrário usa unittest.
// Jamais realiza tentativa silenciosa de fallback para outro framework após falha.
func DetectPythonFramework(rootDir string) PythonTestFramework {
	if _, err := os.Stat(filepath.Join(rootDir, "pytest.ini")); err == nil {
		return PythonFrameworkPytest
	}
	if raw, err := os.ReadFile(filepath.Join(rootDir, "pyproject.toml")); err == nil {
		if strings.Contains(string(raw), "[tool.pytest") {
			return PythonFrameworkPytest
		}
	}
	if raw, err := os.ReadFile(filepath.Join(rootDir, "setup.cfg")); err == nil {
		if strings.Contains(string(raw), "[tool:pytest]") {
			return PythonFrameworkPytest
		}
	}
	return PythonFrameworkUnittest
}

// pythonUnittestNDJSONRunner executa unittest.discover dentro do Bubblewrap emitindo
// eventos NDJSON em um descritor dedicado (dup de fd 1) e redirecionando sys.stdout do
// código sob teste para sys.stderr, evitando confusão entre print() do candidato e eventos.
// Ressalva: no mesmo processo Python não existe proteção absoluta contra manipulação de fds.
const pythonUnittestNDJSONRunner = `
import json, os, sys, unittest

_praxis_ev_out = os.fdopen(os.dup(1), "w", encoding="utf-8")
sys.stdout = sys.stderr

pkg = "python/unittest"
def emit(action, test="", output=""):
    ev = {"Action": action, "Package": pkg}
    if test:
        ev["Test"] = test
    if output:
        ev["Output"] = output
    _praxis_ev_out.write(json.dumps(ev) + "\n")
    _praxis_ev_out.flush()

class NDJSONTestResult(unittest.TestResult):
    def startTest(self, test):
        super().startTest(test)
        emit("run", test.id())
    def addSuccess(self, test):
        super().addSuccess(test)
        emit("pass", test.id())
    def addFailure(self, test, err):
        super().addFailure(test, err)
        msg = self._exc_info_to_string(err, test)
        emit("output", test.id(), msg)
        emit("fail", test.id())
    def addError(self, test, err):
        super().addError(test, err)
        msg = self._exc_info_to_string(err, test)
        emit("output", test.id(), msg)
        emit("fail", test.id())
    def addSkip(self, test, reason):
        super().addSkip(test, reason)
        emit("output", test.id(), f"SKIPPED: {reason}\n")
        emit("skip", test.id())
    def addExpectedFailure(self, test, err):
        super().addExpectedFailure(test, err)
        emit("output", test.id(), "EXPECTED_FAILURE\n")
        emit("skip", test.id())
    def addUnexpectedSuccess(self, test):
        super().addUnexpectedSuccess(test)
        emit("output", test.id(), "UNEXPECTED_SUCCESS\n")
        emit("fail", test.id())

emit("start")
loader = unittest.TestLoader()
suite = loader.discover(start_dir=".", pattern="test*.py")
res = NDJSONTestResult()
suite.run(res)
if res.testsRun == 0:
    emit("output", "", "ERROR: zero tests collected by unittest discover\n")
    emit("fail")
    sys.exit(5)
if res.wasSuccessful() and len(res.skipped) == 0:
    emit("pass")
    sys.exit(0)
emit("fail")
sys.exit(1)
`

// pythonPytestNDJSONRunner executa pytest dentro do Bubblewrap usando um plugin in-memory
// que emite eventos NDJSON em descritor dedicado (dup de fd 1), redirecionando sys.stdout
// do código sob teste para sys.stderr.
const pythonPytestNDJSONRunner = `
import json, os, sys

_praxis_ev_out = os.fdopen(os.dup(1), "w", encoding="utf-8")
sys.stdout = sys.stderr

try:
    import pytest
except ImportError as e:
    sys.stderr.write(f"pytest unavailable in isolated environment: {e}\n")
    sys.exit(127)

pkg = "python/pytest"
def emit(action, test="", output=""):
    ev = {"Action": action, "Package": pkg}
    if test:
        ev["Test"] = test
    if output:
        ev["Output"] = output
    _praxis_ev_out.write(json.dumps(ev) + "\n")
    _praxis_ev_out.flush()

class PraxisPlugin:
    def __init__(self):
        self.count = 0
    def pytest_runtest_logstart(self, nodeid, location):
        self.count += 1
        emit("run", nodeid)
    def pytest_runtest_logreport(self, report):
        if report.when == "call":
            if report.passed:
                emit("pass", report.nodeid)
            elif report.failed:
                emit("output", report.nodeid, str(report.longrepr) + "\n")
                emit("fail", report.nodeid)
            elif report.skipped:
                emit("output", report.nodeid, str(report.longrepr) + "\n")
                emit("skip", report.nodeid)
        elif report.when == "setup" and report.skipped:
            emit("output", report.nodeid, str(report.longrepr) + "\n")
            emit("skip", report.nodeid)
        elif report.when in ("setup", "teardown") and report.failed:
            emit("output", report.nodeid, str(report.longrepr) + "\n")
            emit("fail", report.nodeid)

emit("start")
plugin = PraxisPlugin()
code = pytest.main(["-q", "--tb=short", "-o", "cache_dir=/tmp/praxis-pytest-cache"], plugins=[plugin])
if plugin.count == 0 or code == 5:
    emit("output", "", "ERROR: zero tests collected by pytest\n")
    emit("fail")
    sys.exit(5)
if code == 0:
    emit("pass")
    sys.exit(0)
emit("fail")
sys.exit(int(code) if int(code) != 0 else 1)
`

func runPythonValidation(ctx context.Context, candidateDir string, opts RunOptions, probe isolation.ProbeReport) (TestRunSummary, error) {
	start := time.Now()
	summary := TestRunSummary{
		FormatStatus: CheckNotExecuted,
		VetStatus:    CheckNotExecuted,
		TestStatus:   CheckNotExecuted,
		RaceStatus:   CheckNotExecuted,
		BuildStatus:  CheckNotExecuted,
	}

	// 1. Verifica virtualenv (quando informado) antes de qualquer execução.
	venvDir := strings.TrimSpace(opts.PythonVenvDir)
	if venvDir != "" {
		hostHome, _ := os.UserHomeDir()
		if _, err := VerifyPythonVenv(venvDir, hostHome); err != nil {
			summary.ExitCode = -1
			return summary, err
		}
	}

	// 2. Define framework explicitamente (sem fallback silencioso após falha).
	fw := opts.PythonFramework
	if fw == PythonFrameworkAuto {
		fw = DetectPythonFramework(candidateDir)
	}
	if fw != PythonFrameworkUnittest && fw != PythonFrameworkPytest {
		return summary, fmt.Errorf("%w: unsupported python test framework %q", ErrPythonEnvIncompatible, fw)
	}

	execu := tools.NewCommandExecutor([]string{"python3"})
	runPy := func(label string, sink io.Writer, args ...string) (tools.CommandResult, error) {
		res, err := execu.Run(ctx, tools.CommandRequest{
			ToolID:            "validator:python3:" + label,
			Executable:        "python3",
			Args:              args,
			WorkDir:           candidateDir,
			Timeout:           opts.Timeout,
			MaxOutputBytes:    opts.MaxOutputBytes,
			RequiredIsolation: opts.RequiredIsolation,
			IsolationProbe:    &probe,
			StdoutSink:        sink,
			PythonVenvDir:     venvDir,
		})
		summary.Commands = append(summary.Commands, CommandOutcome{
			Command:         "python3 [" + label + "]",
			ExitCode:        res.ExitCode,
			Duration:        res.Duration,
			Stdout:          res.Stdout,
			Stderr:          res.Stderr,
			StdoutTruncated: res.StdoutTruncated,
			StderrTruncated: res.StderrTruncated,
		})
		return res, err
	}

	// 3. Validação de sintaxe em memória dentro do Bubblewrap (-I -S -B: sem site/.pth, zero .pyc).
	synRes, synErr := runPy("syntax_ast", nil, "-I", "-S", "-B", "-c", pythonASTAuditScript, ".")
	if isInterruptedErr(synErr) {
		summary.VetStatus = CheckInterrupted
		summary.ExitCode = nonZero(synRes.ExitCode)
	} else if synErr != nil || synRes.ExitCode != 0 {
		summary.VetStatus = CheckFailed
		summary.ExitCode = nonZero(synRes.ExitCode)
	} else {
		var astOut PythonASTAuditResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(synRes.Stdout)), &astOut); err != nil || len(astOut.SyntaxErrors) > 0 {
			summary.VetStatus = CheckFailed
			summary.ExitCode = 1
		} else {
			summary.VetStatus = CheckPassed
			summary.VetOK = true
		}
	}

	// 4. Execução isolada dos testes Python sob Bubblewrap com parser incremental de eventos NDJSON.
	streamParser := NewGoTestStreamParser(opts.MaxStreamLine)
	var testRes tools.CommandResult
	var testErr error
	if fw == PythonFrameworkPytest {
		testRes, testErr = runPy("pytest", streamParser, "-B", "-c", pythonPytestNDJSONRunner)
		if testRes.ExitCode == 127 {
			summary.Duration = time.Since(start)
			summary.ExitCode = 127
			return summary, fmt.Errorf("%w: pytest not installed in isolated environment (no auto-install)", ErrPythonEnvIncompatible)
		}
	} else {
		testRes, testErr = runPy("unittest", streamParser, "-B", "-c", pythonUnittestNDJSONRunner)
	}
	parsed := streamParser.Finish()

	summary.StreamResult = &parsed
	summary.PassedNames = parsed.PassedNames
	summary.FailedNames = parsed.FailedNames
	summary.SkippedNames = parsed.SkippedNames
	summary.FailureDiagnostics = parsed.FailureDiagnostics
	summary.FailureDiagnosticsTruncated = parsed.FailureDiagnosticsTruncated
	summary.Passed = len(parsed.PassedNames)
	summary.Failed = len(parsed.FailedNames)
	summary.Skipped = len(parsed.SkippedNames)
	summary.Executed = summary.Passed + summary.Failed + summary.Skipped
	summary.RootTestsExecuted = parsed.RootTestsExecuted
	summary.SubtestsExecuted = parsed.SubtestsExecuted
	summary.StdoutPreviewTruncated = testRes.StdoutTruncated

	if isInterruptedErr(testErr) {
		summary.TestStatus = CheckInterrupted
		summary.StreamIncomplete = true
		summary.StreamDiagnostics = append(parsed.Diagnostics, fmt.Sprintf("python %s interrupted: %v", fw, testErr))
		summary.ExitCode = nonZero(testRes.ExitCode)
	} else if !parsed.StreamComplete {
		summary.TestStatus = CheckIncomplete
		summary.StreamIncomplete = true
		summary.StreamDiagnostics = append([]string(nil), parsed.Diagnostics...)
		summary.ExitCode = nonZero(testRes.ExitCode)
	} else if testErr != nil || testRes.ExitCode != 0 || summary.Failed > 0 || summary.Executed == 0 {
		summary.TestStatus = CheckFailed
		summary.ExitCode = nonZero(testRes.ExitCode)
	} else {
		summary.TestStatus = CheckPassed
	}

	summary.Duration = time.Since(start)
	return summary, nil
}
