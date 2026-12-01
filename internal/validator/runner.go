package validator

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/tools"
)

// CommandOutcome registra a execução independente de um comando oficial de validação.
type CommandOutcome struct {
	Command  string        `json:"command"`
	ExitCode int           `json:"exit_code"`
	Duration time.Duration `json:"duration"`
	Stdout   string        `json:"stdout,omitempty"`
	Stderr   string        `json:"stderr,omitempty"`
}

// TestRunSummary consolida resultados objetivos da execução oficial independente.
type TestRunSummary struct {
	Executed     int              `json:"executed"`
	Passed       int              `json:"passed"`
	Failed       int              `json:"failed"`
	Skipped      int              `json:"skipped"`
	PassedNames  []string         `json:"passed_names,omitempty"`
	FailedNames  []string         `json:"failed_names,omitempty"`
	SkippedNames []string         `json:"skipped_names,omitempty"`
	FormatOK     bool             `json:"format_ok"`
	VetOK        bool             `json:"vet_ok"`
	RaceOK       bool             `json:"race_ok"`
	BuildOK      bool             `json:"build_ok"`
	ExitCode     int              `json:"exit_code"`
	Simulated    bool             `json:"simulated"`
	Duration     time.Duration    `json:"duration"`
	Commands     []CommandOutcome `json:"commands,omitempty"`
}

// RunOptions configura a execução independente de comandos oficiais no candidato.
type RunOptions struct {
	RequiredIsolation isolation.Level
	IsolationProbe    *isolation.ProbeReport
	Timeout           time.Duration
	MaxOutputBytes    int
	RunRace           bool
}

// RunOfficialValidation executa comandos oficiais definidos pela política do supervisor
// (nunca scripts do candidato). Bloqueia sem fallback se RequiredIsolation estiver indisponível.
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

	var probe isolation.ProbeReport
	if opts.IsolationProbe != nil {
		probe = *opts.IsolationProbe
	} else {
		probe = isolation.Probe(ctx)
	}
	if err := isolation.Require(probe, opts.RequiredIsolation); err != nil {
		return TestRunSummary{ExitCode: -1}, err
	}

	execu := tools.NewCommandExecutor([]string{"go", "gofmt"})
	summary := TestRunSummary{
		FormatOK: true,
		VetOK:    true,
		RaceOK:   true,
		BuildOK:  true,
	}

	runStep := func(bin string, args ...string) (tools.CommandResult, error) {
		res, err := execu.Run(ctx, tools.CommandRequest{
			ToolID:            "validator:" + bin,
			Executable:        bin,
			Args:              args,
			WorkDir:           candidateDir,
			Timeout:           opts.Timeout,
			MaxOutputBytes:    opts.MaxOutputBytes,
			RequiredIsolation: opts.RequiredIsolation,
			IsolationProbe:    &probe,
		})
		summary.Commands = append(summary.Commands, CommandOutcome{
			Command:  bin + " " + strings.Join(args, " "),
			ExitCode: res.ExitCode,
			Duration: res.Duration,
			Stdout:   res.Stdout,
			Stderr:   res.Stderr,
		})
		return res, err
	}

	// 1. Verificação de formatação sem modificar o candidato.
	fmtRes, fmtErr := runStep("gofmt", "-l", ".")
	if fmtErr != nil || strings.TrimSpace(fmtRes.Stdout) != "" {
		summary.FormatOK = false
		if summary.ExitCode == 0 {
			summary.ExitCode = 1
		}
	}

	// 2. Análise estática go vet ./...
	vetRes, vetErr := runStep("go", "vet", "./...")
	if vetErr != nil || vetRes.ExitCode != 0 {
		summary.VetOK = false
		summary.ExitCode = nonZero(vetRes.ExitCode)
	}

	// 3. Execução determinística go test -json -count=1 ./...
	testRes, testErr := runStep("go", "test", "-json", "-count=1", "./...")
	passed, failed, skipped := ParseGoTestJSON(testRes.Stdout)
	summary.PassedNames = passed
	summary.FailedNames = failed
	summary.SkippedNames = skipped
	summary.Passed = len(passed)
	summary.Failed = len(failed)
	summary.Skipped = len(skipped)
	summary.Executed = summary.Passed + summary.Failed + summary.Skipped
	if testErr != nil || testRes.ExitCode != 0 {
		summary.ExitCode = nonZero(testRes.ExitCode)
	}

	// 4. Detector de race opcional/configurável.
	if opts.RunRace {
		raceRes, raceErr := runStep("go", "test", "-race", "-count=1", "./...")
		if raceErr != nil || raceRes.ExitCode != 0 {
			summary.RaceOK = false
			summary.ExitCode = nonZero(raceRes.ExitCode)
		}
	}

	// 5. Compilação de cmd/praxis quando presente no repositório candidato.
	if _, err := os.Stat(filepath.Join(candidateDir, "cmd", "praxis")); err == nil {
		buildRes, buildErr := runStep("go", "build", "-o", os.DevNull, "./cmd/praxis")
		if buildErr != nil || buildRes.ExitCode != 0 {
			summary.BuildOK = false
			summary.ExitCode = nonZero(buildRes.ExitCode)
		}
	}

	summary.Duration = time.Since(start)
	return summary, nil
}

type goTestEvent struct {
	Action  string `json:"Action"`
	Package string `json:"Package"`
	Test    string `json:"Test"`
}

// ParseGoTestJSON extrai testes passados, reprovados e ignorados do stream JSON do go test.
func ParseGoTestJSON(raw string) (passed, failed, skipped []string) {
	passSet := make(map[string]struct{})
	failSet := make(map[string]struct{})
	skipSet := make(map[string]struct{})

	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		var ev goTestEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil || ev.Test == "" {
			continue
		}
		key := ev.Package + "::" + ev.Test
		switch ev.Action {
		case "pass":
			passSet[key] = struct{}{}
		case "fail":
			failSet[key] = struct{}{}
		case "skip":
			skipSet[key] = struct{}{}
		}
	}

	for k := range passSet {
		passed = append(passed, k)
	}
	for k := range failSet {
		failed = append(failed, k)
	}
	for k := range skipSet {
		skipped = append(skipped, k)
	}
	sort.Strings(passed)
	sort.Strings(failed)
	sort.Strings(skipped)
	return passed, failed, skipped
}

func nonZero(code int) int {
	if code == 0 {
		return 1
	}
	return code
}

func fmtSummaryStatus(s *TestRunSummary) string {
	if s == nil {
		return "unavailable"
	}
	return fmt.Sprintf("executed=%d passed=%d failed=%d skipped=%d exit=%d simulated=%v",
		s.Executed, s.Passed, s.Failed, s.Skipped, s.ExitCode, s.Simulated)
}
