package validator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/tools"
)

// CheckStatus distingue explicitamente cada resultado de verificação independente.
// Nenhuma verificação não executada pode receber CheckPassed.
type CheckStatus string

const (
	CheckPassed        CheckStatus = "passed"
	CheckFailed        CheckStatus = "failed"
	CheckNotExecuted   CheckStatus = "not_executed"
	CheckNotApplicable CheckStatus = "not_applicable"
	CheckInterrupted   CheckStatus = "interrupted"
	CheckIncomplete    CheckStatus = "incomplete"
	CheckSimulated     CheckStatus = "simulated"
)

// CommandOutcome registra a execução independente de um comando oficial de validação.
type CommandOutcome struct {
	Command         string        `json:"command"`
	ExitCode        int           `json:"exit_code"`
	Duration        time.Duration `json:"duration"`
	Stdout          string        `json:"stdout,omitempty"`
	Stderr          string        `json:"stderr,omitempty"`
	StdoutTruncated bool          `json:"stdout_truncated,omitempty"`
	StderrTruncated bool          `json:"stderr_truncated,omitempty"`
}

// TestRunSummary consolida resultados objetivos da execução oficial independente.
// Todos os status começam como CheckNotExecuted; FormatOK/VetOK/RaceOK/BuildOK
// só são true quando o respectivo comando foi efetivamente executado e aprovado.
type TestRunSummary struct {
	Executed                    int                     `json:"executed"`
	Passed                      int                     `json:"passed"`
	Failed                      int                     `json:"failed"`
	Skipped                     int                     `json:"skipped"`
	RootTestsExecuted           int                     `json:"root_tests_executed,omitempty"`
	SubtestsExecuted            int                     `json:"subtests_executed,omitempty"`
	BenchmarksSeen              int                     `json:"benchmarks_seen,omitempty"`
	PassedNames                 []string                `json:"passed_names,omitempty"`
	FailedNames                 []string                `json:"failed_names,omitempty"`
	SkippedNames                []string                `json:"skipped_names,omitempty"`
	FailureDiagnostics          []TestFailureDiagnostic `json:"failure_diagnostics,omitempty"`
	FailureDiagnosticsTruncated bool                    `json:"failure_diagnostics_truncated,omitempty"`
	PackagesWithoutTests        []string                `json:"packages_without_tests,omitempty"`
	FormatStatus                CheckStatus             `json:"format_status"`
	VetStatus                   CheckStatus             `json:"vet_status"`
	TestStatus                  CheckStatus             `json:"test_status"`
	RaceStatus                  CheckStatus             `json:"race_status"`
	BuildStatus                 CheckStatus             `json:"build_status"`
	DocStatus                   CheckStatus             `json:"doc_status,omitempty"`
	FormatOK                    bool                    `json:"format_ok"`
	VetOK                       bool                    `json:"vet_ok"`
	RaceOK                      bool                    `json:"race_ok"`
	BuildOK                     bool                    `json:"build_ok"`
	ExitCode                    int                     `json:"exit_code"`
	Simulated                   bool                    `json:"simulated"`
	StreamIncomplete            bool                    `json:"stream_incomplete,omitempty"`
	StdoutPreviewTruncated      bool                    `json:"stdout_preview_truncated,omitempty"`
	StreamDiagnostics           []string                `json:"stream_diagnostics,omitempty"`
	Duration                    time.Duration           `json:"duration"`
	Commands                    []CommandOutcome        `json:"commands,omitempty"`
	StreamResult                *StreamParseResult      `json:"stream_result,omitempty"`
	DocStats                    *DocValidationStats     `json:"doc_stats,omitempty"`
}

// RunOptions configura a execução independente de comandos oficiais no candidato.
type RunOptions struct {
	Profile           ValidationProfile // padrão: ProfileGo
	RequiredIsolation isolation.Level
	IsolationProbe    *isolation.ProbeReport
	Timeout           time.Duration
	MaxOutputBytes    int
	MaxStreamLine     int
	RunRace           bool
	PythonVenvDir     string              // opcional (perfil Python): virtualenv autorizado montado :ro
	PythonFramework   PythonTestFramework // opcional (perfil Python): unittest ou pytest (auto via config se vazio)
	BaseCommit        string              // opcional (perfil documentation): commit base para diff
	DocPolicy         DocValidationPolicy // opcional (perfil documentation): política documental do supervisor
}

// RunOfficialValidation executa comandos oficiais definidos pela política do supervisor
// (nunca scripts do candidato), processando go test -json incrementalmente sem depender
// da prévia truncada de stdout. Bloqueia sem fallback se RequiredIsolation estiver indisponível.
func RunOfficialValidation(ctx context.Context, candidateDir string, opts RunOptions) (TestRunSummary, error) {
	start := time.Now()
	if opts.RequiredIsolation == "" {
		opts.RequiredIsolation = isolation.LevelSandbox
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 60 * time.Second
	}
	if opts.MaxOutputBytes <= 0 {
		opts.MaxOutputBytes = tools.DefaultMaxOutputBytes
	}

	profile, err := NormalizeProfile(opts.Profile)
	if err != nil {
		return TestRunSummary{
			FormatStatus: CheckNotExecuted,
			VetStatus:    CheckNotExecuted,
			TestStatus:   CheckNotExecuted,
			RaceStatus:   CheckNotExecuted,
			BuildStatus:  CheckNotExecuted,
			ExitCode:     -1,
		}, err
	}
	// Perfil documentation é puramente determinístico em processo (zero execução de código do projeto alvo).
	if profile == ProfileDocumentation {
		return runDocumentationValidation(ctx, candidateDir, opts)
	}

	var probe isolation.ProbeReport
	if opts.IsolationProbe != nil {
		probe = *opts.IsolationProbe
	} else {
		probe = isolation.Probe(ctx)
	}
	if err := isolation.Require(probe, opts.RequiredIsolation); err != nil {
		return TestRunSummary{
			FormatStatus: CheckNotExecuted,
			VetStatus:    CheckNotExecuted,
			TestStatus:   CheckNotExecuted,
			RaceStatus:   CheckNotExecuted,
			BuildStatus:  CheckNotExecuted,
			ExitCode:     -1,
		}, err
	}

	if profile == ProfilePython {
		return runPythonValidation(ctx, candidateDir, opts, probe)
	}

	execu := tools.NewCommandExecutor([]string{"go", "gofmt"})
	summary := TestRunSummary{
		FormatStatus: CheckNotExecuted,
		VetStatus:    CheckNotExecuted,
		TestStatus:   CheckNotExecuted,
		RaceStatus:   CheckNotExecuted,
		BuildStatus:  CheckNotExecuted,
	}

	runStep := func(bin string, sink io.Writer, args ...string) (tools.CommandResult, error) {
		res, err := execu.Run(ctx, tools.CommandRequest{
			ToolID:            "validator:" + bin,
			Executable:        bin,
			Args:              args,
			WorkDir:           candidateDir,
			Timeout:           opts.Timeout,
			MaxOutputBytes:    opts.MaxOutputBytes,
			RequiredIsolation: opts.RequiredIsolation,
			IsolationProbe:    &probe,
			StdoutSink:        sink,
		})
		summary.Commands = append(summary.Commands, CommandOutcome{
			Command:         bin + " " + strings.Join(args, " "),
			ExitCode:        res.ExitCode,
			Duration:        res.Duration,
			Stdout:          res.Stdout,
			Stderr:          res.Stderr,
			StdoutTruncated: res.StdoutTruncated,
			StderrTruncated: res.StderrTruncated,
		})
		return res, err
	}

	// 1. Verificação de formatação sem modificar o candidato.
	fmtRes, fmtErr := runStep("gofmt", nil, "-l", ".")
	if isInterruptedErr(fmtErr) {
		summary.FormatStatus = CheckInterrupted
		summary.ExitCode = nonZero(fmtRes.ExitCode)
	} else if fmtErr != nil || fmtRes.ExitCode != 0 || strings.TrimSpace(fmtRes.Stdout) != "" {
		summary.FormatStatus = CheckFailed
		summary.ExitCode = nonZero(fmtRes.ExitCode)
	} else {
		summary.FormatStatus = CheckPassed
		summary.FormatOK = true
	}

	// 2. Análise estática go vet ./...
	vetRes, vetErr := runStep("go", nil, "vet", "./...")
	if isInterruptedErr(vetErr) {
		summary.VetStatus = CheckInterrupted
		summary.ExitCode = nonZero(vetRes.ExitCode)
	} else if vetErr != nil || vetRes.ExitCode != 0 {
		summary.VetStatus = CheckFailed
		summary.ExitCode = nonZero(vetRes.ExitCode)
	} else {
		summary.VetStatus = CheckPassed
		summary.VetOK = true
	}

	// 3. Execução determinística go test -json -count=1 ./... com parser incremental.
	streamParser := NewGoTestStreamParser(opts.MaxStreamLine)
	testRes, testErr := runStep("go", streamParser, "test", "-json", "-count=1", "./...")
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
	summary.BenchmarksSeen = parsed.BenchmarksSeen
	summary.PackagesWithoutTests = parsed.PackagesWithoutTests
	summary.StdoutPreviewTruncated = testRes.StdoutTruncated

	if isInterruptedErr(testErr) {
		summary.TestStatus = CheckInterrupted
		summary.StreamIncomplete = true
		summary.StreamDiagnostics = append(parsed.Diagnostics, fmt.Sprintf("go test interrupted: %v", testErr))
		summary.ExitCode = nonZero(testRes.ExitCode)
	} else if !parsed.StreamComplete {
		summary.TestStatus = CheckIncomplete
		summary.StreamIncomplete = true
		summary.StreamDiagnostics = append([]string(nil), parsed.Diagnostics...)
		if testRes.ExitCode != 0 {
			summary.ExitCode = testRes.ExitCode
		}
	} else if testErr != nil || testRes.ExitCode != 0 || summary.Failed > 0 {
		summary.TestStatus = CheckFailed
		summary.ExitCode = nonZero(testRes.ExitCode)
	} else {
		summary.TestStatus = CheckPassed
	}

	// 4. Detector de race (SOMENTE se explicitamente habilitado; caso contrário permanece CheckNotExecuted).
	if opts.RunRace {
		if diag := checkRaceDetectorPrerequisites(); diag != "" {
			summary.RaceStatus = CheckFailed
			summary.ExitCode = nonZero(summary.ExitCode)
			summary.StreamDiagnostics = append(summary.StreamDiagnostics, diag)
		} else {
			raceRes, raceErr := runStep("go", nil, "test", "-race", "-count=1", "./...")
			if isInterruptedErr(raceErr) {
				summary.RaceStatus = CheckInterrupted
				summary.ExitCode = nonZero(raceRes.ExitCode)
			} else if raceErr != nil || raceRes.ExitCode != 0 {
				summary.RaceStatus = CheckFailed
				summary.ExitCode = nonZero(raceRes.ExitCode)
			} else {
				summary.RaceStatus = CheckPassed
				summary.RaceOK = true
			}
		}
	}

	// 5. Compilação de cmd/praxis quando presente no repositório candidato.
	if _, err := os.Stat(filepath.Join(candidateDir, "cmd", "praxis")); err == nil {
		buildRes, buildErr := runStep("go", nil, "build", "-o", os.DevNull, "./cmd/praxis")
		if isInterruptedErr(buildErr) {
			summary.BuildStatus = CheckInterrupted
			summary.ExitCode = nonZero(buildRes.ExitCode)
		} else if buildErr != nil || buildRes.ExitCode != 0 {
			summary.BuildStatus = CheckFailed
			summary.ExitCode = nonZero(buildRes.ExitCode)
		} else {
			summary.BuildStatus = CheckPassed
			summary.BuildOK = true
		}
	}

	summary.Duration = time.Since(start)
	return summary, nil
}

// ParseGoTestJSON mantém compatibilidade para parsing direto de strings JSON completas.
func ParseGoTestJSON(raw string) (passed, failed, skipped []string) {
	p := NewGoTestStreamParser(0)
	_, _ = p.Write([]byte(raw))
	res := p.Finish()
	return res.PassedNames, res.FailedNames, res.SkippedNames
}

func isInterruptedErr(err error) bool {
	return errors.Is(err, tools.ErrCommandTimeout) || errors.Is(err, tools.ErrCommandCanceled)
}

func nonZero(code int) int {
	if code == 0 {
		return 1
	}
	return code
}

// checkRaceDetectorPrerequisites verifica explicitamente se CGO e um compilador C estão
// disponíveis quando RunRace=true, evitando falha opaca ou omissão silenciosa do detector -race.
func checkRaceDetectorPrerequisites() string {
	if strings.TrimSpace(os.Getenv("CGO_ENABLED")) == "0" {
		return "race detector unavailable: CGO_ENABLED=0 (requires CGO_ENABLED=1 and a C compiler such as gcc or clang)"
	}
	for _, cc := range []string{"cc", "gcc", "clang"} {
		if _, err := exec.LookPath(cc); err == nil {
			return ""
		}
	}
	return "race detector unavailable: no C compiler (cc, gcc, clang) found in PATH"
}
