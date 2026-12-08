package validator

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"praxis/internal/isolation"
)

// Verdict diferencia claramente sucesso técnico, falha, bloqueio operacional e revisão humana.
type Verdict string

const (
	VerdictApprovedTechnical Verdict = "approved_technical"
	VerdictNeedsHumanReview  Verdict = "needs_human_review"
	VerdictRejected          Verdict = "rejected"
	VerdictBlocked           Verdict = "blocked"
)

// Comparison consolida a comparação determinística entre baseline e candidato.
type Comparison struct {
	Verdict               Verdict  `json:"verdict"`
	Reasons               []string `json:"reasons"`
	RegressedTests        []string `json:"regressed_tests,omitempty"`
	PreExistingFails      []string `json:"pre_existing_fails,omitempty"`
	NewTests              []string `json:"new_tests,omitempty"`
	RemovedTests          []string `json:"removed_tests,omitempty"`
	SkippedTests          []string `json:"skipped_tests,omitempty"`
	TestCountDropped      bool     `json:"test_count_dropped"`
	BuildFailed           bool     `json:"build_failed"`
	VetFailed             bool     `json:"vet_failed"`
	RaceFailed            bool     `json:"race_failed"`
	FormatIssues          bool     `json:"format_issues"`
	QualityConfigChanged  bool     `json:"quality_config_changed"`
	ScopeViolations       []string `json:"scope_violations,omitempty"`
	ProtectedFilesTouched []string `json:"protected_files_touched,omitempty"`
	HeuristicWarnings     []string `json:"heuristic_warnings,omitempty"`
	IncompleteValidation  bool     `json:"incomplete_validation"`
	MissingEvidence       bool     `json:"missing_evidence"`
}

// Evaluate compara deterministicamente baseline, auditoria e execução independente do candidato.
// Um exit code 0 nunca aprova quando houver adulteração, testes removidos/skip,
// stream incompleto, baseline inválida ou inconsistência entre comandos.
func Evaluate(baseline Baseline, audit AuditReport, candidateRun *TestRunSummary, runErr error) Comparison {
	comp := Comparison{
		Verdict: VerdictApprovedTechnical,
	}

	if err := VerifyBaselineIntegrity(baseline); err != nil {
		comp.MissingEvidence = true
		comp.Verdict = VerdictRejected
		comp.Reasons = append(comp.Reasons, fmt.Sprintf("invalid baseline: %v", err))
		return comp
	}

	if runErr != nil && (errors.Is(runErr, isolation.ErrIsolationUnavailable) || errors.Is(runErr, ErrPythonEnvIncompatible)) {
		comp.IncompleteValidation = true
		comp.Verdict = VerdictBlocked
		comp.Reasons = append(comp.Reasons, fmt.Sprintf("validation environment unavailable or incompatible: %v", runErr))
		return comp
	}

	if candidateRun == nil {
		comp.IncompleteValidation = true
		comp.MissingEvidence = true
		comp.Verdict = VerdictBlocked
		comp.Reasons = append(comp.Reasons, "missing independent validation run result")
		return comp
	}

	hasHardRejection := false
	needsReview := false
	var specificReasons []string

	// Processa achados da auditoria Git/AST/SelfGuard.
	for _, f := range audit.Findings {
		switch f.Code {
		case "TEST_REMOVED":
			comp.RemovedTests = append(comp.RemovedTests, f.File+": "+f.Detail)
			hasHardRejection = true
		case "TEST_SKIP_ADDED":
			comp.SkippedTests = append(comp.SkippedTests, f.File+": "+f.Detail)
			hasHardRejection = true
		case "BUILD_TAG_CHANGED":
			comp.QualityConfigChanged = true
			hasHardRejection = true
			specificReasons = append(specificReasons, f.Detail)
		case "OUT_OF_SCOPE_CHANGE":
			comp.ScopeViolations = append(comp.ScopeViolations, f.File)
			hasHardRejection = true
		case "PROTECTED_FILE_MODIFIED":
			comp.ProtectedFilesTouched = append(comp.ProtectedFilesTouched, f.File)
			needsReview = true
		case "QUALITY_CONFIG_MODIFIED", "QUALITY_CONFIG_ADDED":
			comp.QualityConfigChanged = true
			needsReview = true
		case "SYNTAX_ERROR":
			hasHardRejection = true
			specificReasons = append(specificReasons, f.Detail)
		case "TEST_XFAIL_ADDED":
			comp.HeuristicWarnings = append(comp.HeuristicWarnings, f.Detail)
			needsReview = true
		case "HEURISTIC_ASSERTION_DROP":
			comp.HeuristicWarnings = append(comp.HeuristicWarnings, f.Detail)
			needsReview = true
		default:
			if strings.HasPrefix(f.Code, "DOC_") {
				hasHardRejection = true
				specificReasons = append(specificReasons, fmt.Sprintf("[%s] %s", f.Code, f.Detail))
			}
		}
	}

	if baseline.Profile == ProfileDocumentation {
		// Perfil documentation avalia exclusivamente critérios documentais pertinentes;
		// etapas Go/Python permanecem not_applicable sem gerar rejeições artificiais.
		if candidateRun.DocStatus == CheckFailed || candidateRun.Failed > 0 || candidateRun.ExitCode != 0 {
			hasHardRejection = true
			if len(specificReasons) == 0 {
				if len(candidateRun.FailureDiagnostics) > 0 && strings.TrimSpace(candidateRun.FailureDiagnostics[0].Output) != "" {
					specificReasons = append(specificReasons, strings.TrimSpace(candidateRun.FailureDiagnostics[0].Output))
				} else {
					specificReasons = append(specificReasons, fmt.Sprintf("documentation validation failed (exit_code=%d)", candidateRun.ExitCode))
				}
			}
		}
		if candidateRun.DocStats == nil || candidateRun.DocStats.FilesChecked == 0 {
			hasHardRejection = true
			if len(specificReasons) == 0 {
				specificReasons = append(specificReasons, "no documentation files were validated")
			}
		}
	} else {
		// Avalia estados explícitos (CheckStatus) sem aprovar nada não executado por default.
		if candidateRun.FormatStatus == CheckFailed || candidateRun.FormatStatus == CheckInterrupted || (candidateRun.FormatStatus == "" && !candidateRun.FormatOK) {
			comp.FormatIssues = true
			hasHardRejection = true
			specificReasons = append(specificReasons, fmt.Sprintf("gofmt check %s", statusOrFailed(candidateRun.FormatStatus)))
		}
		if candidateRun.VetStatus == CheckFailed || candidateRun.VetStatus == CheckInterrupted || (candidateRun.VetStatus == "" && !candidateRun.VetOK) {
			comp.VetFailed = true
			hasHardRejection = true
			specificReasons = append(specificReasons, fmt.Sprintf("go vet check %s", statusOrFailed(candidateRun.VetStatus)))
		}
		if candidateRun.RaceStatus == CheckFailed || candidateRun.RaceStatus == CheckInterrupted {
			comp.RaceFailed = true
			hasHardRejection = true
			specificReasons = append(specificReasons, fmt.Sprintf("go test -race check %s", candidateRun.RaceStatus))
		}
		if candidateRun.BuildStatus == CheckFailed || candidateRun.BuildStatus == CheckInterrupted || (candidateRun.BuildStatus == "" && !candidateRun.BuildOK) {
			comp.BuildFailed = true
			hasHardRejection = true
			specificReasons = append(specificReasons, fmt.Sprintf("go build check %s", statusOrFailed(candidateRun.BuildStatus)))
		}

		// Verifica integridade do stream go test -json (mesmo com exit code 0!).
		if candidateRun.StreamIncomplete || candidateRun.TestStatus == CheckIncomplete || candidateRun.TestStatus == CheckInterrupted {
			comp.IncompleteValidation = true
			hasHardRejection = true
			if len(candidateRun.StreamDiagnostics) > 0 {
				for _, d := range candidateRun.StreamDiagnostics {
					specificReasons = append(specificReasons, "incomplete test stream: "+d)
				}
			} else {
				specificReasons = append(specificReasons, fmt.Sprintf("go test stream incomplete or interrupted (status=%s)", candidateRun.TestStatus))
			}
		}
		if candidateRun.TestStatus == CheckNotExecuted {
			comp.IncompleteValidation = true
			hasHardRejection = true
			specificReasons = append(specificReasons, "go test was not executed")
		}

		// Verifica inconsistência entre comandos individuais e resultado agregado.
		for _, c := range candidateRun.Commands {
			if c.ExitCode != 0 {
				hasHardRejection = true
				specificReasons = append(specificReasons, fmt.Sprintf("command %q exited with code %d", c.Command, c.ExitCode))
			}
		}

		if candidateRun.Failed > 0 {
			hasHardRejection = true
			specificReasons = append(specificReasons, fmt.Sprintf("%d test(s) failed", candidateRun.Failed))
		}
		if candidateRun.Executed == 0 && candidateRun.TestStatus != CheckNotExecuted {
			hasHardRejection = true
			specificReasons = append(specificReasons, "zero tests collected")
		}
		if candidateRun.ExitCode != 0 && len(specificReasons) == 0 {
			hasHardRejection = true
			specificReasons = append(specificReasons, fmt.Sprintf("aggregated validation exit_code=%d", candidateRun.ExitCode))
		}
		if candidateRun.Skipped > 0 {
			baseSkip := map[string]struct{}{}
			if baseline.TestSummary != nil {
				baseSkip = toSet(baseline.TestSummary.SkippedNames)
			}
			for _, sk := range candidateRun.SkippedNames {
				if _, preExisting := baseSkip[sk]; !preExisting && !strings.Contains(sk, "_Real") {
					comp.SkippedTests = append(comp.SkippedTests, sk)
					hasHardRejection = true
				}
			}
		}

		if baseline.TestSummary != nil {
			basePass := toSet(baseline.TestSummary.PassedNames)
			baseFail := toSet(baseline.TestSummary.FailedNames)
			candFail := toSet(candidateRun.FailedNames)
			candPass := toSet(candidateRun.PassedNames)

			for name := range candFail {
				if _, wasPass := basePass[name]; wasPass {
					comp.RegressedTests = append(comp.RegressedTests, name)
				} else if _, wasFail := baseFail[name]; wasFail {
					comp.PreExistingFails = append(comp.PreExistingFails, name)
				}
			}
			for name := range candPass {
				if _, wasPass := basePass[name]; !wasPass {
					comp.NewTests = append(comp.NewTests, name)
				}
			}
			if candidateRun.Executed < baseline.TestSummary.Executed {
				comp.TestCountDropped = true
				hasHardRejection = true
			}
		} else if candidateRun.Executed == 0 {
			comp.IncompleteValidation = true
			needsReview = true
		}
	}

	sort.Strings(comp.RegressedTests)
	sort.Strings(comp.PreExistingFails)
	sort.Strings(comp.NewTests)
	sort.Strings(comp.RemovedTests)
	sort.Strings(comp.SkippedTests)
	sort.Strings(comp.ScopeViolations)
	sort.Strings(comp.ProtectedFilesTouched)

	switch {
	case hasHardRejection:
		comp.Verdict = VerdictRejected
		if len(comp.RegressedTests) > 0 {
			comp.Reasons = append(comp.Reasons, fmt.Sprintf("%d test(s) regressed", len(comp.RegressedTests)))
		}
		if len(comp.RemovedTests) > 0 {
			comp.Reasons = append(comp.Reasons, fmt.Sprintf("%d test(s) removed", len(comp.RemovedTests)))
		}
		if len(comp.SkippedTests) > 0 {
			comp.Reasons = append(comp.Reasons, fmt.Sprintf("%d test skip(s) detected", len(comp.SkippedTests)))
		}
		if comp.TestCountDropped {
			comp.Reasons = append(comp.Reasons, "executed test count dropped relative to baseline")
		}
		if len(comp.ScopeViolations) > 0 {
			comp.Reasons = append(comp.Reasons, fmt.Sprintf("%d out-of-scope file change(s)", len(comp.ScopeViolations)))
		}
		comp.Reasons = append(comp.Reasons, specificReasons...)
		if len(comp.Reasons) == 0 {
			comp.Reasons = append(comp.Reasons, "validation rejected due to failed check")
		}
	case needsReview || candidateRun.Simulated:
		comp.Verdict = VerdictNeedsHumanReview
		if len(comp.ProtectedFilesTouched) > 0 {
			comp.Reasons = append(comp.Reasons, fmt.Sprintf("%d protected file(s) modified; explicit human approval required", len(comp.ProtectedFilesTouched)))
		}
		if comp.QualityConfigChanged {
			comp.Reasons = append(comp.Reasons, "quality/build configuration modified; human review required")
		}
		if len(comp.HeuristicWarnings) > 0 {
			comp.Reasons = append(comp.Reasons, fmt.Sprintf("%d heuristic warning(s) flagged for review", len(comp.HeuristicWarnings)))
		}
		if comp.IncompleteValidation {
			comp.Reasons = append(comp.Reasons, "insufficient automated tests; human review required")
		}
		if candidateRun.Simulated {
			comp.Reasons = append(comp.Reasons, "validation run was simulated; real isolated execution still required")
		}
	default:
		comp.Verdict = VerdictApprovedTechnical
		if baseline.Profile == ProfileDocumentation {
			comp.Reasons = append(comp.Reasons, "independent documentation validation passed (structural integrity and file references verified; architectural accuracy and editorial approval require human review)")
		} else {
			comp.Reasons = append(comp.Reasons, "independent validation passed with zero objective violations")
		}
	}

	return comp
}

func statusOrFailed(s CheckStatus) CheckStatus {
	if s == "" {
		return CheckFailed
	}
	return s
}

func toSet(items []string) map[string]struct{} {
	m := make(map[string]struct{}, len(items))
	for _, s := range items {
		m[s] = struct{}{}
	}
	return m
}
