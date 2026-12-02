package selfcycle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/provider"
)

func TestBuildMetaFromOutcome_SyntheticProviderFailureDiagnostics(t *testing.T) {
	t.Parallel()

	errExit1 := errors.New("exit status 1")

	cases := []struct {
		name            string
		stdout          string
		stderr          string
		wsState         string
		wantKind        provider.ErrorKind
		wantMsgContains string
		wantTokenState  string
		wantTokenAvail  bool
		wantWSState     string
		wantWSClean     bool
	}{
		{
			name:            "1_structured_auth_error",
			stdout:          `{"status":"ERROR","error":{"code":"UNAUTHENTICATED","message":"login required for session"}}`,
			stderr:          "",
			wsState:         "clean",
			wantKind:        provider.ErrKindAuthRequired,
			wantMsgContains: "login required for session",
			wantTokenState:  "not_observed",
			wantTokenAvail:  false,
			wantWSState:     "clean",
			wantWSClean:     true,
		},
		{
			name:            "2_quota_error",
			stdout:          `{"status":"ERROR","code":"RESOURCE_EXHAUSTED","message":"quota limit exceeded for model group"}`,
			stderr:          "",
			wsState:         "clean",
			wantKind:        provider.ErrKindQuotaExhausted,
			wantMsgContains: "quota limit exceeded",
			wantTokenState:  "not_observed",
			wantTokenAvail:  false,
			wantWSState:     "clean",
			wantWSClean:     true,
		},
		{
			name:            "3_model_unavailable",
			stdout:          `{"status":"ERROR","error":"model not found: synthetic-model-x"}`,
			stderr:          "",
			wsState:         "clean",
			wantKind:        provider.ErrKindModelUnavailable,
			wantMsgContains: "model not found",
			wantTokenState:  "not_observed",
			wantTokenAvail:  false,
			wantWSState:     "clean",
			wantWSClean:     true,
		},
		{
			name:            "4_invalid_argument",
			stdout:          "",
			stderr:          "flag provided but not defined: --nonexistent-flag\n",
			wsState:         "clean",
			wantKind:        provider.ErrKindInvalidArgument,
			wantMsgContains: "flag provided but not defined",
			wantTokenState:  "not_observed",
			wantTokenAvail:  false,
			wantWSState:     "clean",
			wantWSClean:     true,
		},
		{
			name:            "5_sandbox_init_failure",
			stdout:          "",
			stderr:          "sandbox init failed: user namespace permission denied\n",
			wsState:         "clean",
			wantKind:        provider.ErrKindSandboxInitFailed,
			wantMsgContains: "sandbox init failed",
			wantTokenState:  "not_observed",
			wantTokenAvail:  false,
			wantWSState:     "clean",
			wantWSClean:     true,
		},
		{
			name:            "6_failure_without_diagnostic_message",
			stdout:          `{"status":"ERROR"}`,
			stderr:          "",
			wsState:         "clean",
			wantKind:        provider.ErrKindExecutionFailed,
			wantMsgContains: "",
			wantTokenState:  "not_observed",
			wantTokenAvail:  false,
			wantWSState:     "clean",
			wantWSClean:     true,
		},
		{
			name:            "7_credentials_sanitized_and_prompt_not_leaked",
			stdout:          `{"status":"ERROR","message":"request failed with Authorization: Bearer secret_tok_1234567890 and AIzaSyDummyKey12345678901234567890","prompt":"SENSITIVE_PROMPT_TEXT","response":"SENSITIVE_RESPONSE_TEXT"}`,
			stderr:          "Cookie: session=topsecret_cookie_value\nOAUTH_TOKEN=ya29.a0AfH6SMB_secret_oauth_token_value\n",
			wsState:         "modified",
			wantKind:        provider.ErrKindExecutionFailed,
			wantMsgContains: "[REDACTED]",
			wantTokenState:  "not_observed",
			wantTokenAvail:  false,
			wantWSState:     "modified",
			wantWSClean:     false,
		},
		{
			name:            "8_workspace_unverified_unknown",
			stdout:          `{"status":"ERROR","reason":"backend aborted early"}`,
			stderr:          "",
			wsState:         "",
			wantKind:        provider.ErrKindExecutionFailed,
			wantMsgContains: "backend aborted early",
			wantTokenState:  "not_observed",
			wantTokenAvail:  false,
			wantWSState:     "unknown",
			wantWSClean:     false,
		},
		{
			name:            "9_provider_failure_with_reported_zero_tokens",
			stdout:          `{"status":"ERROR","message":"turn aborted before generation","usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0}}`,
			stderr:          "",
			wsState:         "clean",
			wantKind:        provider.ErrKindExecutionFailed,
			wantMsgContains: "turn aborted before generation",
			wantTokenState:  "reported_zero",
			wantTokenAvail:  true,
			wantWSState:     "clean",
			wantWSClean:     true,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			outcome := isolation.ExecutionOutcome{
				ExitCode:  1,
				Stdout:    tc.stdout,
				Stderr:    tc.stderr,
				CleanedUp: true,
				Metrics:   isolation.ResourceMetrics{WallDuration: 2 * time.Second},
			}
			meta := buildMetaFromOutcome("antigravity-cli", "1.5.22", "accept-edits", "gemini-4-carbon-high", outcome, errExit1, tc.wsState)

			if meta.ErrorKind != tc.wantKind {
				t.Fatalf("ErrorKind: want %q, got %q", tc.wantKind, meta.ErrorKind)
			}
			if meta.FailureStage != "backend_run" {
				t.Fatalf("FailureStage: want backend_run, got %q", meta.FailureStage)
			}
			if tc.wantMsgContains != "" && !strings.Contains(meta.ProviderErrorMessage, tc.wantMsgContains) {
				t.Fatalf("ProviderErrorMessage %q does not contain %q", meta.ProviderErrorMessage, tc.wantMsgContains)
			}
			if tc.wantMsgContains == "" && meta.ProviderErrorMessage != "" {
				t.Fatalf("expected empty ProviderErrorMessage, got %q", meta.ProviderErrorMessage)
			}
			if meta.TokenUsageState != tc.wantTokenState || meta.Tokens.Available != tc.wantTokenAvail {
				t.Fatalf("token state mismatch: state=%q avail=%t (want state=%q avail=%t)", meta.TokenUsageState, meta.Tokens.Available, tc.wantTokenState, tc.wantTokenAvail)
			}
			if meta.WorkspaceState != tc.wantWSState || meta.WorkspaceClean != tc.wantWSClean {
				t.Fatalf("workspace state mismatch: state=%q clean=%t (want state=%q clean=%t)", meta.WorkspaceState, meta.WorkspaceClean, tc.wantWSState, tc.wantWSClean)
			}

			// Garante sanitização estrita de segredos e ausência de vazamento de prompt/response no caso 7.
			if tc.name == "7_credentials_sanitized_and_prompt_not_leaked" {
				for _, secret := range []string{"secret_tok_1234567890", "AIzaSyDummyKey", "topsecret_cookie_value", "ya29.a0AfH6SMB", "SENSITIVE_PROMPT_TEXT", "SENSITIVE_RESPONSE_TEXT"} {
					if strings.Contains(meta.ProviderErrorMessage, secret) || strings.Contains(meta.StderrPreview, secret) {
						t.Fatalf("secret %q leaked into diagnostic output", secret)
					}
					for k, v := range meta.ProviderErrorFields {
						if strings.Contains(k, "prompt") || strings.Contains(k, "response") || strings.Contains(v, secret) {
							t.Fatalf("sensitive field/value leaked in ProviderErrorFields[%q]=%q", k, v)
						}
					}
				}
			}
		})
	}
}

func TestSaveProviderFailureDiagnostic_PersistsSanitizedEvidence0600(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "evidence")
	meta := provider.CLIExecutionMetadata{
		ProviderID:           "antigravity-cli",
		ExitCode:             1,
		FailureStage:         "backend_run",
		ErrorKind:            provider.ErrKindAuthRequired,
		ProviderErrorMessage: "login required",
		WorkspaceState:       "clean",
		WorkspaceClean:       true,
		TokenUsageState:      "not_observed",
	}
	path, err := saveProviderFailureDiagnostic(dir, "inaomi-doc-001", meta)
	if err != nil {
		t.Fatalf("saveProviderFailureDiagnostic failed: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat diagnostic file: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on diagnostic file, got %o", fi.Mode().Perm())
	}
}

func TestSyncExportBackToWorktree_CreatesNewDocsDirectoryAndFile(t *testing.T) {
	t.Parallel()
	worktree := initDisposableGameMakerRepo(t)
	exportDir := t.TempDir()
	if err := exportWorkspaceWithoutGit(worktree, exportDir); err != nil {
		t.Fatalf("exportWorkspaceWithoutGit: %v", err)
	}
	// Simula agente criando novo diretório docs/ e arquivo docs/architecture.md no workspace exportado.
	newDoc := filepath.Join(exportDir, "docs", "architecture.md")
	if err := os.MkdirAll(filepath.Dir(newDoc), 0o755); err != nil {
		t.Fatalf("mkdir docs: %v", err)
	}
	content := "# Arquitetura Técnica — INAOMI\n\n## Visão Geral do Projeto\nProjeto em `Inaomi..yyp`.\n"
	if err := os.WriteFile(newDoc, []byte(content), 0o644); err != nil {
		t.Fatalf("write newDoc: %v", err)
	}
	if err := syncExportBackToWorktree(exportDir, worktree); err != nil {
		t.Fatalf("syncExportBackToWorktree: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(worktree, "docs", "architecture.md"))
	if err != nil {
		t.Fatalf("expected docs/architecture.md synced back to worktree: %v", err)
	}
	if string(got) != content {
		t.Fatalf("synced content mismatch")
	}
}

func TestSaveSanitizedProviderResponse_RedactsSecretsAndPersists0600(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "evidence")
	stdout := `{"status":"SUCCESS","response":"Doc criado. Token vazado: Authorization: Bearer secret_token_999999999"}`
	path, err := saveSanitizedProviderResponse(dir, "inaomi-doc-004", stdout, "", provider.CLIExecutionMetadata{
		ProviderID:     "antigravity-cli",
		ProviderStatus: "SUCCESS",
		ExitCode:       0,
		WorkspaceState: "modified",
	})
	if err != nil {
		t.Fatalf("saveSanitizedProviderResponse: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 file at %s, err=%v", path, err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "secret_token_999999999") || !strings.Contains(string(raw), "[REDACTED]") {
		t.Fatalf("expected secret redacted in saved response, got: %s", string(raw))
	}
}
