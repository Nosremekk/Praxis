package validator

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestGoTestStreamParserLargeStreamsAndEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("over 64KiB with pass and fail events after preview limit", func(t *testing.T) {
		t.Parallel()
		p := NewGoTestStreamParser(0)
		padding := strings.Repeat("a", 500)

		_, _ = p.Write([]byte(`{"Action":"start","Package":"pkg/big"}` + "\n"))
		// Gera > 100 KiB de eventos output para ultrapassar amplamente 64 KiB.
		for i := 0; i < 220; i++ {
			line := fmt.Sprintf(`{"Action":"output","Package":"pkg/big","Test":"TestPadding","Output":%q}`+"\n", padding)
			_, _ = p.Write([]byte(line))
		}
		// Eventos pass e fail chegam BEM DEPOIS de 64 KiB!
		_, _ = p.Write([]byte(`{"Action":"run","Package":"pkg/big","Test":"TestAfter64KPass"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"pass","Package":"pkg/big","Test":"TestAfter64KPass"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"run","Package":"pkg/big","Test":"TestAfter64KFail"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"fail","Package":"pkg/big","Test":"TestAfter64KFail"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"fail","Package":"pkg/big"}` + "\n"))

		res := p.Finish()
		if res.TotalBytes <= 64*1024 {
			t.Fatalf("expected > 64KiB stream, got %d bytes", res.TotalBytes)
		}
		if !res.StreamComplete {
			t.Fatalf("expected complete stream, got diagnostics: %v", res.Diagnostics)
		}
		if len(res.PassedNames) != 1 || res.PassedNames[0] != "pkg/big::TestAfter64KPass" {
			t.Fatalf("missed pass event after 64KiB: %v", res.PassedNames)
		}
		if len(res.FailedNames) != 1 || res.FailedNames[0] != "pkg/big::TestAfter64KFail" {
			t.Fatalf("missed fail event after 64KiB: %v", res.FailedNames)
		}
	})

	t.Run("over 1MiB stream processed incrementally", func(t *testing.T) {
		t.Parallel()
		p := NewGoTestStreamParser(0)
		chunk := strings.Repeat("x", 1024)
		_, _ = p.Write([]byte(`{"Action":"start","Package":"pkg/mega"}` + "\n"))
		for i := 0; i < 1100; i++ {
			line := fmt.Sprintf(`{"Action":"output","Package":"pkg/mega","Output":%q}`+"\n", chunk)
			_, _ = p.Write([]byte(line))
		}
		_, _ = p.Write([]byte(`{"Action":"run","Package":"pkg/mega","Test":"TestEnd"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"pass","Package":"pkg/mega","Test":"TestEnd"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"pass","Package":"pkg/mega"}` + "\n"))

		res := p.Finish()
		if res.TotalBytes <= 1024*1024 {
			t.Fatalf("expected > 1MiB stream, got %d", res.TotalBytes)
		}
		if !res.StreamComplete || len(res.PassedNames) != 1 {
			t.Fatalf("expected complete 1MiB parse with 1 pass, got %+v", res)
		}
	})

	t.Run("JSON split across writes, parallel subtests, benchmarks, and no-test packages", func(t *testing.T) {
		t.Parallel()
		p := NewGoTestStreamParser(0)
		full := strings.Join([]string{
			`{"Action":"start","Package":"pkg/empty"}`,
			`{"Action":"output","Package":"pkg/empty","Output":"?   \tpkg/empty\t[no test files]\n"}`,
			`{"Action":"skip","Package":"pkg/empty"}`,
			`{"Action":"start","Package":"pkg/par"}`,
			`{"Action":"run","Package":"pkg/par","Test":"TestParent"}`,
			`{"Action":"run","Package":"pkg/par","Test":"TestParent/sub1"}`,
			`{"Action":"run","Package":"pkg/par","Test":"TestParent/sub2"}`,
			`{"Action":"pass","Package":"pkg/par","Test":"TestParent/sub2"}`,
			`{"Action":"pass","Package":"pkg/par","Test":"TestParent/sub1"}`,
			`{"Action":"pass","Package":"pkg/par","Test":"TestParent"}`,
			`{"Action":"output","Package":"pkg/par","Test":"BenchmarkFast","Output":"ok"}`,
			`{"Action":"pass","Package":"pkg/par"}`,
		}, "\n") + "\n"

		// Escreve em pedaços de 7 bytes para dividir JSONs arbitrariamente entre leituras.
		for i := 0; i < len(full); i += 7 {
			end := i + 7
			if end > len(full) {
				end = len(full)
			}
			_, _ = p.Write([]byte(full[i:end]))
		}

		res := p.Finish()
		if !res.StreamComplete {
			t.Fatalf("expected complete stream, got %v", res.Diagnostics)
		}
		if res.RootTestsExecuted != 1 || res.SubtestsExecuted != 2 || res.BenchmarksSeen != 1 {
			t.Fatalf("unexpected breakdown: root=%d sub=%d bench=%d", res.RootTestsExecuted, res.SubtestsExecuted, res.BenchmarksSeen)
		}
		if len(res.PackagesWithoutTests) != 1 || res.PackagesWithoutTests[0] != "pkg/empty" {
			t.Fatalf("expected pkg/empty without tests, got %v", res.PackagesWithoutTests)
		}
	})

	t.Run("incomplete trailing line and missing terminal events fail completeness", func(t *testing.T) {
		t.Parallel()
		p := NewGoTestStreamParser(0)
		_, _ = p.Write([]byte(`{"Action":"start","Package":"pkg/cut"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"run","Package":"pkg/cut","Test":"TestHung"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"pass","Package":"pkg/cut","Test":"TestTrun`)) // sem fechar JSON/newline

		res := p.Finish()
		if res.StreamComplete {
			t.Fatal("expected incomplete stream to be flagged")
		}
		if !res.IncompleteTrailingLine || len(res.MissingTerminalTests) != 1 || len(res.MissingTerminalPackages) != 1 {
			t.Fatalf("expected incomplete trailing line + missing terminal test/pkg, got %+v", res)
		}
	})

	t.Run("oversized single line is detected and bounded", func(t *testing.T) {
		t.Parallel()
		p := NewGoTestStreamParser(64)
		_, _ = p.Write([]byte(`{"Action":"output","Package":"pkg/x","Output":"` + strings.Repeat("z", 128) + `"}` + "\n"))
		res := p.Finish()
		if res.StreamComplete || res.OversizedLines != 1 {
			t.Fatalf("expected 1 oversized line and incomplete stream, got %+v", res)
		}
	})

	t.Run("failure diagnostics preserved after preview limit with parallel subtests, sanitization, and truncation", func(t *testing.T) {
		t.Parallel()
		p := NewGoTestStreamParser(0)
		p.maxDiagPerTest = 180 // limite pequeno para exercitar truncamento explícito
		p.maxDiagTotal = 420

		// Mais de 64 KiB de eventos de testes aprovados antes da falha (ultrapassa preview geral).
		padding := strings.Repeat("ok-log-line-", 45)
		_, _ = p.Write([]byte(`{"Action":"start","Package":"pkg/diag"}` + "\n"))
		for i := 0; i < 160; i++ {
			name := fmt.Sprintf("TestPass%03d", i)
			_, _ = p.Write([]byte(fmt.Sprintf(`{"Action":"run","Package":"pkg/diag","Test":%q}`+"\n", name)))
			_, _ = p.Write([]byte(fmt.Sprintf(`{"Action":"output","Package":"pkg/diag","Test":%q,"Output":%q}`+"\n", name, padding)))
			_, _ = p.Write([]byte(fmt.Sprintf(`{"Action":"pass","Package":"pkg/diag","Test":%q}`+"\n", name)))
		}

		// Testes paralelos e subtestes intercalados após 64 KiB, incluindo segredo e saída longa.
		_, _ = p.Write([]byte(`{"Action":"run","Package":"pkg/diag","Test":"TestPar/sub_ok"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"run","Package":"pkg/diag","Test":"TestPar/sub_secret"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"run","Package":"pkg/diag","Test":"TestPar/sub_long"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"output","Package":"pkg/diag","Test":"TestPar/sub_ok","Output":"should be discarded on pass\n"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"output","Package":"pkg/diag","Test":"TestPar/sub_secret","Output":"    foo_test.go:42: auth failed with Bearer super_secret_tok_999\n"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"output","Package":"pkg/diag","Test":"TestPar/sub_long","Output":"` + strings.Repeat("LONG_FAIL_DETAIL_", 25) + `\n"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"pass","Package":"pkg/diag","Test":"TestPar/sub_ok"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"fail","Package":"pkg/diag","Test":"TestPar/sub_secret"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"fail","Package":"pkg/diag","Test":"TestPar/sub_long"}` + "\n"))
		_, _ = p.Write([]byte(`{"Action":"fail","Package":"pkg/diag"}` + "\n"))

		res := p.Finish()
		if res.TotalBytes <= 64*1024 {
			t.Fatalf("expected > 64KiB stream, got %d bytes", res.TotalBytes)
		}
		if !res.StreamComplete {
			t.Fatalf("expected complete stream, got %v", res.Diagnostics)
		}
		if len(res.FailureDiagnostics) != 2 {
			t.Fatalf("expected 2 failure diagnostics (only failed tests), got %+v", res.FailureDiagnostics)
		}
		if !res.FailureDiagnosticsTruncated {
			t.Fatalf("expected FailureDiagnosticsTruncated=true due to long failure output")
		}

		byKey := make(map[string]TestFailureDiagnostic, len(res.FailureDiagnostics))
		for _, d := range res.FailureDiagnostics {
			byKey[d.Key] = d
		}
		dLong, ok := byKey["pkg/diag::TestPar/sub_long"]
		if !ok || !dLong.Truncated || !strings.Contains(dLong.Output, "LONG_FAIL_DETAIL_") {
			t.Fatalf("expected truncated long failure diagnostic, got %+v", dLong)
		}
		dSec, ok := byKey["pkg/diag::TestPar/sub_secret"]
		if !ok || strings.Contains(dSec.Output, "super_secret_tok_999") || !strings.Contains(dSec.Output, "Bearer [REDACTED]") {
			t.Fatalf("expected sanitized secret in failure diagnostic, got %+v", dSec)
		}
		if len(p.activeTestOutput) != 0 {
			t.Fatalf("expected activeTestOutput drained after terminal events, remaining=%d", len(p.activeTestOutput))
		}

		md, err := RenderMarkdown(ValidationReport{
			RunID:      "val-diag-test",
			TaskID:     "t-diag",
			Objective:  "test markdown failure diagnostics",
			BaseCommit: "abc123",
			CandidateRun: &TestRunSummary{
				Executed:                    163,
				Passed:                      161,
				Failed:                      2,
				FormatStatus:                CheckPassed,
				VetStatus:                   CheckPassed,
				TestStatus:                  CheckFailed,
				RaceStatus:                  CheckNotExecuted,
				BuildStatus:                 CheckNotExecuted,
				StdoutPreviewTruncated:      true,
				FailureDiagnostics:          res.FailureDiagnostics,
				FailureDiagnosticsTruncated: res.FailureDiagnosticsTruncated,
			},
			Comparison: Comparison{Verdict: VerdictRejected, Reasons: []string{"2 test(s) failed"}},
		})
		if err != nil {
			t.Fatalf("RenderMarkdown: %v", err)
		}
		if !strings.Contains(md, "Diagnósticos de Testes Reprovados") || !strings.Contains(md, "pkg/diag::TestPar/sub_secret") || strings.Contains(md, "super_secret_tok_999") {
			t.Fatalf("unexpected rendered markdown diagnostics:\n%s", md)
		}
	})
}

func TestEvaluateExplicitStatusesAndInconsistencyDetection(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	repo := initGoFixtureRepo(t)
	baseline, err := CaptureBaseline(ctx, BaselineOptions{TaskID: "t-stat", ProjectID: "sample", RepoDir: repo})
	if err != nil {
		t.Fatalf("capture baseline: %v", err)
	}
	audit, err := AuditCandidate(ctx, baseline, repo, nil)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}

	// 1. Exit code 0 com stream incompleto DEVE ser rejeitado com motivo específico.
	incompleteRun := &TestRunSummary{
		Executed:          2,
		Passed:            2,
		FormatStatus:      CheckPassed,
		VetStatus:         CheckPassed,
		TestStatus:        CheckIncomplete,
		RaceStatus:        CheckNotExecuted,
		BuildStatus:       CheckNotExecuted,
		FormatOK:          true,
		VetOK:             true,
		ExitCode:          0,
		StreamIncomplete:  true,
		StreamDiagnostics: []string{"1 test(s) missing terminal pass/fail/skip event"},
	}
	compInc := Evaluate(baseline, audit, incompleteRun, nil)
	if compInc.Verdict != VerdictRejected {
		t.Fatalf("expected VerdictRejected for exit 0 with incomplete stream, got %+v", compInc)
	}
	if !strings.Contains(strings.Join(compInc.Reasons, " "), "missing terminal") {
		t.Fatalf("expected specific stream reason, got %v", compInc.Reasons)
	}

	// 2. Race não executado (CheckNotExecuted) não recebe RaceOK=true, mas permite aprovação técnica quando demais checks passaram.
	cleanNoRace := &TestRunSummary{
		Executed:     2,
		Passed:       2,
		FormatStatus: CheckPassed,
		VetStatus:    CheckPassed,
		TestStatus:   CheckPassed,
		RaceStatus:   CheckNotExecuted,
		BuildStatus:  CheckNotExecuted,
		FormatOK:     true,
		VetOK:        true,
		RaceOK:       false,
		BuildOK:      false,
		ExitCode:     0,
	}
	compOK := Evaluate(baseline, audit, cleanNoRace, nil)
	if compOK.Verdict != VerdictApprovedTechnical {
		t.Fatalf("expected approved_technical when optional race/build not_executed and required checks passed, got %+v", compOK)
	}
	if cleanNoRace.RaceOK {
		t.Fatal("not_executed race check must never have RaceOK=true")
	}

	// 3. Inconsistência: comando individual com exit != 0 rejeita mesmo se agregado disser exit 0.
	inconsistent := &TestRunSummary{
		Executed:     2,
		Passed:       2,
		FormatStatus: CheckPassed,
		VetStatus:    CheckPassed,
		TestStatus:   CheckPassed,
		RaceStatus:   CheckNotExecuted,
		BuildStatus:  CheckNotExecuted,
		FormatOK:     true,
		VetOK:        true,
		ExitCode:     0,
		Commands: []CommandOutcome{
			{Command: "go vet ./...", ExitCode: 2},
		},
	}
	compIncons := Evaluate(baseline, audit, inconsistent, nil)
	if compIncons.Verdict != VerdictRejected || !strings.Contains(strings.Join(compIncons.Reasons, " "), "exited with code 2") {
		t.Fatalf("expected rejection on individual command exit mismatch, got %+v", compIncons)
	}
}
