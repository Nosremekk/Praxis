package provider

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestResolveModelEffort_AndBuildArgs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		model          string
		requested      string
		wantEff        string
		wantMode       string
		wantErr        bool
		wantEffortFlag bool
	}{
		{"hydrogen_low_default", "gemini-4-hydrogen-low", "", "", "omitted", false, false},
		{"carbon_medium_default", "gemini-4-carbon-medium", "", "", "omitted", false, false},
		{"carbon_high_default", "gemini-4-carbon-high", "", "", "omitted", false, false},
		{"neon_high_default", "gemini-4-neon-high", "", "", "omitted", false, false},
		{"neon_xhigh_default", "gemini-4-neon-xhigh", "", "", "omitted", false, false},
		{"orchestrator_no_suffix_default", "gemini-pro-orchestrator", "", "", "omitted", false, false},
		{"orchestrator_no_suffix_explicit", "gemini-pro-orchestrator", "medium", "medium", "explicit", false, true},
		{"future_unknown_model_default", "future-model-v9", "", "", "omitted", false, false},
		{"future_unknown_model_explicit", "future-model-v9", "high", "high", "explicit", false, true},
		{"future_unknown_model_suffix_redundant", "future-model-v9-high", "high", "", "omitted_redundant", false, false},
		{"carbon_high_explicit_redundant", "gemini-4-carbon-high", "high", "", "omitted_redundant", false, false},
		{"carbon_high_explicit_conflict", "gemini-4-carbon-high", "low", "", "conflict", true, false},
		{"neon_xhigh_explicit_conflict", "gemini-4-neon-xhigh", "medium", "", "conflict", true, false},
		{"invalid_effort_value", "gemini-pro-orchestrator", "turbo", "", "invalid", true, false},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			eff, mode, err := ResolveModelEffort(tc.model, tc.requested)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for model=%q effort=%q, got nil", tc.model, tc.requested)
				}
				var pe *ProviderError
				if !errors.As(err, &pe) || pe.Kind != ErrKindInvalidArgument {
					t.Fatalf("expected ErrKindInvalidArgument, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if eff != tc.wantEff || mode != tc.wantMode {
				t.Fatalf("got eff=%q mode=%q, want eff=%q mode=%q", eff, mode, tc.wantEff, tc.wantMode)
			}

			p := NewAntigravityCLIProvider(AntigravityCLIConfig{
				Mode:             "accept-edits",
				Effort:           tc.requested,
				EnableSandbox:    true,
				DisableG1Credits: true,
			})
			args := p.BuildArgs(tc.model, 600*time.Second, `{"useG1Credits":false}`, nil, "prompt")
			hasEffort := slices.Contains(args, "--effort")
			if hasEffort != tc.wantEffortFlag {
				t.Fatalf("BuildArgs(%q, %q) has --effort=%t, want %t (args=%v)", tc.model, tc.requested, hasEffort, tc.wantEffortFlag, args)
			}
		})
	}
}

func TestClassifyProviderDiagnosticError_ModelEffortConflictIsInvalidArgument(t *testing.T) {
	t.Parallel()
	observed := `{"status":"ERROR","error":"invalid model selection (--model \"gemini-4-carbon-high\" --effort \"low\"): --model gemini-4-carbon-high conflicts with --effort=low"}`
	got := ClassifyProviderDiagnosticError(errors.New("exit status 1"), observed, "")
	if got != ErrKindInvalidArgument {
		t.Fatalf("expected ErrKindInvalidArgument for model/effort conflict, got %q", got)
	}
}
