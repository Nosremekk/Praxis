package validator

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"praxis/internal/provider"
)

const (
	DefaultMaxStreamLineBytes         = 512 * 1024 // 512 KiB por evento JSON individual
	DefaultMaxFailureDiagBytesPerTest = 4 * 1024   // 4 KiB sanitizados por teste reprovado
	DefaultMaxFailureDiagTotalBytes   = 32 * 1024  // 32 KiB total de diagnósticos de falha preservados
	DefaultMaxTrackedFailureDiags     = 32         // máximo de falhas detalhadas preservadas
)

// TestFailureDiagnostic preserva a mensagem sanitizada de um teste ou pacote reprovado
// independentemente do truncamento do preview geral de stdout.
type TestFailureDiagnostic struct {
	Package   string `json:"package"`
	Test      string `json:"test,omitempty"`
	Key       string `json:"key"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated,omitempty"`
}

type goTestStreamEvent struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
	Output  string `json:"Output"`
}

// StreamParseResult consolida o resultado semântico completo do processamento
// incremental de `go test -json`, sem reter o stdout integral em memória.
type StreamParseResult struct {
	PassedNames                 []string                `json:"passed_names,omitempty"`
	FailedNames                 []string                `json:"failed_names,omitempty"`
	SkippedNames                []string                `json:"skipped_names,omitempty"`
	FailureDiagnostics          []TestFailureDiagnostic `json:"failure_diagnostics,omitempty"`
	FailureDiagnosticsTruncated bool                    `json:"failure_diagnostics_truncated,omitempty"`
	RootTestsExecuted           int                     `json:"root_tests_executed"`
	SubtestsExecuted            int                     `json:"subtests_executed"`
	BenchmarksSeen              int                     `json:"benchmarks_seen"`
	PackagesPassed              []string                `json:"packages_passed,omitempty"`
	PackagesFailed              []string                `json:"packages_failed,omitempty"`
	PackagesWithoutTests        []string                `json:"packages_without_tests,omitempty"`
	MissingTerminalTests        []string                `json:"missing_terminal_tests,omitempty"`
	MissingTerminalPackages     []string                `json:"missing_terminal_packages,omitempty"`
	InvalidJSONLines            int                     `json:"invalid_json_lines"`
	OversizedLines              int                     `json:"oversized_lines"`
	IncompleteTrailingLine      bool                    `json:"incomplete_trailing_line"`
	TotalLines                  int                     `json:"total_lines"`
	TotalBytes                  int64                   `json:"total_bytes"`
	StreamComplete              bool                    `json:"stream_complete"`
	Diagnostics                 []string                `json:"diagnostics,omitempty"`
}

type boundedDiagBuf struct {
	buf       strings.Builder
	limit     int
	truncated bool
}

func (b *boundedDiagBuf) WriteString(s string) {
	if s == "" {
		return
	}
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		b.truncated = true
		return
	}
	if len(s) > rem {
		b.buf.WriteString(s[:rem])
		b.truncated = true
		return
	}
	b.buf.WriteString(s)
}

// GoTestStreamParser processa incrementalmente eventos NDJSON de `go test -json`
// implementando io.Writer com uso de memória proporcional apenas à linha atual,
// aos testes atualmente em execução (com limite rígido por teste) e ao conjunto
// de identificadores únicos de testes/pacotes.
type GoTestStreamParser struct {
	maxLineBytes       int
	maxDiagPerTest     int
	maxDiagTotal       int
	maxTrackedFailures int
	curLine            bytes.Buffer
	lineTooLong        bool

	totalLines       int
	totalBytes       int64
	invalidJSONLines int
	oversizedLines   int

	startedTests  map[string]struct{}
	terminalTests map[string]struct{}
	passedTests   map[string]struct{}
	failedTests   map[string]struct{}
	skippedTests  map[string]struct{}
	benchmarks    map[string]struct{}

	activeTestOutput map[string]*boundedDiagBuf
	activePkgOutput  map[string]*boundedDiagBuf
	failureDiags     map[string]TestFailureDiagnostic
	failureDiagBytes int
	failureDiagTrunc bool

	startedPkgs  map[string]struct{}
	terminalPkgs map[string]struct{}
	passedPkgs   map[string]struct{}
	failedPkgs   map[string]struct{}
	noTestPkgs   map[string]struct{}
}

// NewGoTestStreamParser cria um parser incremental com limites seguros por linha e por diagnóstico.
func NewGoTestStreamParser(maxLineBytes int) *GoTestStreamParser {
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultMaxStreamLineBytes
	}
	return &GoTestStreamParser{
		maxLineBytes:       maxLineBytes,
		maxDiagPerTest:     DefaultMaxFailureDiagBytesPerTest,
		maxDiagTotal:       DefaultMaxFailureDiagTotalBytes,
		maxTrackedFailures: DefaultMaxTrackedFailureDiags,
		startedTests:       make(map[string]struct{}),
		terminalTests:      make(map[string]struct{}),
		passedTests:        make(map[string]struct{}),
		failedTests:        make(map[string]struct{}),
		skippedTests:       make(map[string]struct{}),
		benchmarks:         make(map[string]struct{}),
		activeTestOutput:   make(map[string]*boundedDiagBuf),
		activePkgOutput:    make(map[string]*boundedDiagBuf),
		failureDiags:       make(map[string]TestFailureDiagnostic),
		startedPkgs:        make(map[string]struct{}),
		terminalPkgs:       make(map[string]struct{}),
		passedPkgs:         make(map[string]struct{}),
		failedPkgs:         make(map[string]struct{}),
		noTestPkgs:         make(map[string]struct{}),
	}
}

// Write consome chunks arbitrários (inclusive JSON dividido entre leituras).
func (p *GoTestStreamParser) Write(data []byte) (int, error) {
	p.totalBytes += int64(len(data))
	rest := data

	for len(rest) > 0 {
		idx := bytes.IndexByte(rest, '\n')
		if idx < 0 {
			p.appendFragment(rest)
			break
		}
		p.appendFragment(rest[:idx])
		p.flushLine()
		rest = rest[idx+1:]
	}
	return len(data), nil
}

func (p *GoTestStreamParser) appendFragment(frag []byte) {
	if p.lineTooLong {
		return
	}
	if p.curLine.Len()+len(frag) > p.maxLineBytes {
		p.lineTooLong = true
		p.curLine.Reset()
		return
	}
	_, _ = p.curLine.Write(frag)
}

func (p *GoTestStreamParser) flushLine() {
	if p.lineTooLong {
		p.totalLines++
		p.oversizedLines++
		p.lineTooLong = false
		p.curLine.Reset()
		return
	}
	raw := bytes.TrimSpace(p.curLine.Bytes())
	p.curLine.Reset()
	if len(raw) == 0 {
		return
	}
	p.totalLines++
	p.processJSONLine(raw)
}

func (p *GoTestStreamParser) processJSONLine(raw []byte) {
	var ev goTestStreamEvent
	if err := json.Unmarshal(raw, &ev); err != nil || ev.Action == "" {
		p.invalidJSONLines++
		return
	}

	// Eventos de pacote (Test == "").
	if ev.Test == "" {
		if ev.Package == "" {
			return
		}
		switch ev.Action {
		case "start":
			p.startedPkgs[ev.Package] = struct{}{}
		case "output":
			if strings.Contains(ev.Output, "[no test files]") || strings.Contains(ev.Output, "[no tests to run]") {
				p.noTestPkgs[ev.Package] = struct{}{}
			}
			p.appendActiveOutput(p.activePkgOutput, ev.Package, ev.Output)
		case "pass":
			p.terminalPkgs[ev.Package] = struct{}{}
			p.passedPkgs[ev.Package] = struct{}{}
			delete(p.activePkgOutput, ev.Package)
		case "fail":
			p.terminalPkgs[ev.Package] = struct{}{}
			p.failedPkgs[ev.Package] = struct{}{}
			p.recordPackageFailureDiag(ev.Package)
			delete(p.activePkgOutput, ev.Package)
		case "skip":
			p.terminalPkgs[ev.Package] = struct{}{}
			p.noTestPkgs[ev.Package] = struct{}{}
			delete(p.activePkgOutput, ev.Package)
		}
		return
	}

	key := ev.Package + "::" + ev.Test
	if strings.HasPrefix(ev.Test, "Benchmark") {
		p.benchmarks[key] = struct{}{}
		return
	}

	switch ev.Action {
	case "run":
		p.startedTests[key] = struct{}{}
	case "output":
		p.appendActiveOutput(p.activeTestOutput, key, ev.Output)
	case "pass":
		p.terminalTests[key] = struct{}{}
		p.passedTests[key] = struct{}{}
		delete(p.activeTestOutput, key)
	case "fail":
		p.terminalTests[key] = struct{}{}
		p.failedTests[key] = struct{}{}
		p.recordTestFailureDiag(ev.Package, ev.Test, key)
		delete(p.activeTestOutput, key)
	case "skip":
		p.terminalTests[key] = struct{}{}
		p.skippedTests[key] = struct{}{}
		delete(p.activeTestOutput, key)
	}
}

func (p *GoTestStreamParser) appendActiveOutput(store map[string]*boundedDiagBuf, key, out string) {
	if out == "" {
		return
	}
	b, ok := store[key]
	if !ok {
		b = &boundedDiagBuf{limit: p.maxDiagPerTest}
		store[key] = b
	}
	b.WriteString(out)
}

func (p *GoTestStreamParser) recordTestFailureDiag(pkg, test, key string) {
	if len(p.failureDiags) >= p.maxTrackedFailures {
		p.failureDiagTrunc = true
		return
	}
	raw := ""
	wasTrunc := false
	if b, ok := p.activeTestOutput[key]; ok {
		raw = strings.TrimSpace(b.buf.String())
		wasTrunc = b.truncated
	}
	p.storeSanitizedFailureDiag(pkg, test, key, raw, wasTrunc)
}

func (p *GoTestStreamParser) recordPackageFailureDiag(pkg string) {
	// Só grava diagnóstico de pacote se nenhum teste individual daquele pacote já registrou falha.
	prefix := pkg + "::"
	for k := range p.failedTests {
		if strings.HasPrefix(k, prefix) {
			return
		}
	}
	if len(p.failureDiags) >= p.maxTrackedFailures {
		p.failureDiagTrunc = true
		return
	}
	raw := ""
	wasTrunc := false
	if b, ok := p.activePkgOutput[pkg]; ok {
		raw = strings.TrimSpace(b.buf.String())
		wasTrunc = b.truncated
	}
	if raw == "" {
		return
	}
	p.storeSanitizedFailureDiag(pkg, "", pkg, raw, wasTrunc)
}

func (p *GoTestStreamParser) storeSanitizedFailureDiag(pkg, test, key, raw string, wasTrunc bool) {
	remTotal := p.maxDiagTotal - p.failureDiagBytes
	if remTotal <= 0 {
		p.failureDiagTrunc = true
		return
	}
	maxForThis := p.maxDiagPerTest
	if remTotal < maxForThis {
		maxForThis = remTotal
	}
	sanitized, sanTrunc := provider.SanitizeDiagnosticText(raw, maxForThis)
	trunc := wasTrunc || sanTrunc
	if trunc {
		p.failureDiagTrunc = true
	}
	p.failureDiagBytes += len(sanitized)
	p.failureDiags[key] = TestFailureDiagnostic{
		Package:   pkg,
		Test:      test,
		Key:       key,
		Output:    sanitized,
		Truncated: trunc,
	}
}

// Finish encerra o stream, detecta última linha incompleta ou eventos terminais ausentes
// e retorna a síntese determinística completa.
func (p *GoTestStreamParser) Finish() StreamParseResult {
	res := StreamParseResult{
		InvalidJSONLines: p.invalidJSONLines,
		OversizedLines:   p.oversizedLines,
		TotalLines:       p.totalLines,
		TotalBytes:       p.totalBytes,
		BenchmarksSeen:   len(p.benchmarks),
	}

	if p.lineTooLong {
		res.OversizedLines++
		res.IncompleteTrailingLine = true
	} else if len(bytes.TrimSpace(p.curLine.Bytes())) > 0 {
		// Última linha sem newline: tenta decodificar; se inválida, marca incompleta.
		raw := bytes.TrimSpace(p.curLine.Bytes())
		var ev goTestStreamEvent
		if err := json.Unmarshal(raw, &ev); err != nil || ev.Action == "" {
			res.IncompleteTrailingLine = true
			res.InvalidJSONLines++
		} else {
			res.TotalLines++
			p.processJSONLine(raw)
		}
	}
	p.curLine.Reset()

	res.PassedNames = sortedKeys(p.passedTests)
	res.FailedNames = sortedKeys(p.failedTests)
	res.SkippedNames = sortedKeys(p.skippedTests)
	res.FailureDiagnosticsTruncated = p.failureDiagTrunc
	if len(p.failureDiags) > 0 {
		keys := make([]string, 0, len(p.failureDiags))
		for k := range p.failureDiags {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		res.FailureDiagnostics = make([]TestFailureDiagnostic, 0, len(keys))
		for _, k := range keys {
			res.FailureDiagnostics = append(res.FailureDiagnostics, p.failureDiags[k])
		}
	}
	res.PackagesPassed = sortedKeys(p.passedPkgs)
	res.PackagesFailed = sortedKeys(p.failedPkgs)
	res.PackagesWithoutTests = sortedKeys(p.noTestPkgs)

	for key := range p.terminalTests {
		parts := strings.SplitN(key, "::", 2)
		if len(parts) == 2 && strings.Contains(parts[1], "/") {
			res.SubtestsExecuted++
		} else {
			res.RootTestsExecuted++
		}
	}

	for key := range p.startedTests {
		if _, done := p.terminalTests[key]; !done {
			res.MissingTerminalTests = append(res.MissingTerminalTests, key)
		}
	}
	sort.Strings(res.MissingTerminalTests)

	for pkg := range p.startedPkgs {
		if _, done := p.terminalPkgs[pkg]; !done {
			res.MissingTerminalPackages = append(res.MissingTerminalPackages, pkg)
		}
	}
	sort.Strings(res.MissingTerminalPackages)

	res.StreamComplete = true
	if res.TotalLines == 0 {
		res.StreamComplete = false
		res.Diagnostics = append(res.Diagnostics, "no go test -json events received")
	}
	if res.IncompleteTrailingLine {
		res.StreamComplete = false
		res.Diagnostics = append(res.Diagnostics, "go test -json stream ended with incomplete trailing line")
	}
	if res.InvalidJSONLines > 0 {
		res.StreamComplete = false
		res.Diagnostics = append(res.Diagnostics, fmt.Sprintf("%d invalid JSON line(s) in go test -json output", res.InvalidJSONLines))
	}
	if res.OversizedLines > 0 {
		res.StreamComplete = false
		res.Diagnostics = append(res.Diagnostics, fmt.Sprintf("%d oversized line(s) exceeded %d bytes", res.OversizedLines, p.maxLineBytes))
	}
	if len(res.MissingTerminalTests) > 0 {
		res.StreamComplete = false
		res.Diagnostics = append(res.Diagnostics, fmt.Sprintf("%d test(s) missing terminal pass/fail/skip event", len(res.MissingTerminalTests)))
	}
	if len(res.MissingTerminalPackages) > 0 {
		res.StreamComplete = false
		res.Diagnostics = append(res.Diagnostics, fmt.Sprintf("%d package(s) missing terminal pass/fail/skip event", len(res.MissingTerminalPackages)))
	}

	return res
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
