package provider

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func writeFakeAgyScript(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-agy")
	content := "#!/bin/sh\nset -eu\n" + body + "\n"
	if err := os.WriteFile(script, []byte(content), 0o700); err != nil {
		t.Fatalf("write fake agy script: %v", err)
	}
	return script
}

func mustSignedFinancialStatus(t *testing.T, auth *FinancialAuthority, now time.Time) FinancialStatus {
	t.Helper()
	st, err := auth.Issue(EvidenceSourceHostPolicy, "single-supervised-experiment", "owner confirmed Google AI Pro with useG1Credits=false", now, 5*time.Minute)
	if err != nil {
		t.Fatalf("issue financial status: %v", err)
	}
	return st
}

func TestAntigravityCLI_BuildArgsSyntaxAndSpecialChars(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	cfg := DefaultSafeAntigravityCLIConfig(nil)
	p := NewAntigravityCLIProvider(cfg)

	prompt := "Responda exatamente com: \"PRAXIS_OK\"\nLinha 2 com 'aspas', $HOME, `id` e ; echo nope"
	got := p.BuildArgs("gemini-4-hydrogen-low", 30*time.Second, `{"useG1Credits":false}`, nil, prompt)

	want := []string{
		"--model", "gemini-4-hydrogen-low",
		"--effort", "low",
		"--mode", "plan",
		"--sandbox",
		"--disable-slash-commands",
		"--print-timeout", "30s",
		"--output-format", "json",
		"--settings", `{"useG1Credits":false}`,
		"--print=" + prompt,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("BuildArgs mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
	if got[0] == "--print" {
		t.Fatalf("--print must not be passed as standalone flag before --model")
	}

	// Verifica via execução real em fake binary que o prompt especial chega como um único argv sem expansão de shell.
	now := time.Now().UTC()
	auth, _ := NewFinancialAuthority()
	fin := mustSignedFinancialStatus(t, auth, now)
	workDir := t.TempDir()
	argcFile := filepath.Join(t.TempDir(), "argc.txt")
	lastArgFile := filepath.Join(t.TempDir(), "last_arg.txt")

	script := writeFakeAgyScript(t, `
echo "$#" > "`+argcFile+`"
eval "last=\${$#}"
printf '%s' "$last" > "`+lastArgFile+`"
echo '{"result":"PRAXIS_OK","model":"gemini-4-hydrogen-low","tool_calls":[]}'
`)
	cfg.Authority = auth
	cfg.BinaryPath = script
	cfg.Now = func() time.Time { return now }
	p = NewAntigravityCLIProvider(cfg)

	if _, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID:       "special-prompt",
		Prompt:       prompt,
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      5 * time.Second,
		Financial:    fin,
	}, nil); err != nil {
		t.Fatalf("execute with special prompt failed: %v", err)
	}

	argcBytes, err := os.ReadFile(argcFile)
	if err != nil {
		t.Fatalf("read argc: %v", err)
	}
	if strings.TrimSpace(string(argcBytes)) != "15" {
		t.Fatalf("expected exactly 15 argv elements, got %q", strings.TrimSpace(string(argcBytes)))
	}
	lastBytes, err := os.ReadFile(lastArgFile)
	if err != nil {
		t.Fatalf("read last arg: %v", err)
	}
	if string(lastBytes) != "--print="+prompt {
		t.Fatalf("prompt altered or shell-expanded:\ngot:  %q\nwant: %q", string(lastBytes), "--print="+prompt)
	}
}

func TestAntigravityCLI_FailClosedWithoutAuthorityOrSignature(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	workDir := t.TempDir()
	script := writeFakeAgyScript(t, `echo '{"result":"PRAXIS_OK"}'`)

	cfg := DefaultSafeAntigravityCLIConfig(nil)
	cfg.BinaryPath = script
	p := NewAntigravityCLIProvider(cfg)

	_, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID:       "exp-1",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      5 * time.Second,
	}, nil)
	if KindOf(err) != ErrKindFinancialBlocked {
		t.Fatalf("expected ErrKindFinancialBlocked without authority, got %v", err)
	}

	auth, err := NewFinancialAuthority()
	if err != nil {
		t.Fatalf("new authority: %v", err)
	}
	cfg.Authority = auth
	p = NewAntigravityCLIProvider(cfg)

	simStatus := NewSimulatedFinancialStatus("sim", "local", time.Now().UTC(), time.Hour)
	_, err = p.Execute(context.Background(), ExecutionRequest{
		TaskID:       "exp-2",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      5 * time.Second,
		Financial:    simStatus,
	}, nil)
	if KindOf(err) != ErrKindFinancialBlocked {
		t.Fatalf("expected ErrKindFinancialBlocked for simulated status on CLI transport, got %v", err)
	}
}

func TestAntigravityCLI_BlocksRemovedModelsAndForbiddenFlags(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	now := time.Now().UTC()
	auth, _ := NewFinancialAuthority()
	fin := mustSignedFinancialStatus(t, auth, now)
	workDir := t.TempDir()
	script := writeFakeAgyScript(t, `echo '{"result":"PRAXIS_OK"}'`)

	cfg := DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = script
	cfg.Now = func() time.Time { return now }
	p := NewAntigravityCLIProvider(cfg)

	if _, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID: "m-empty", Prompt: "hi", Model: "", WorkspaceDir: workDir, Timeout: 5 * time.Second, Financial: fin,
	}, nil); KindOf(err) != ErrKindInvalidRequest {
		t.Fatalf("expected ErrKindInvalidRequest for empty model, got %v", err)
	}

	if _, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID: "m-removed", Prompt: "hi", Model: "gemini-3.8-flash-low", WorkspaceDir: workDir, Timeout: 5 * time.Second, Financial: fin,
	}, nil); KindOf(err) != ErrKindInvalidRequest {
		t.Fatalf("expected ErrKindInvalidRequest for removed gemini-3.8 model, got %v", err)
	}

	if _, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID: "flag-bad", Prompt: "hi", Model: "gemini-4-hydrogen-low", WorkspaceDir: workDir, Timeout: 5 * time.Second,
		ExtraArgs: []string{"--dangerously-skip-permissions"}, Financial: fin,
	}, nil); KindOf(err) != ErrKindForbiddenArg {
		t.Fatalf("expected ErrKindForbiddenArg, got %v", err)
	}
}

func TestAntigravityCLI_ExitCode2PreservesDiagnosticsAndZeroRetries(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	now := time.Now().UTC()
	auth, _ := NewFinancialAuthority()
	fin := mustSignedFinancialStatus(t, auth, now)
	workDir := t.TempDir()
	counterFile := filepath.Join(t.TempDir(), "count.txt")

	script := writeFakeAgyScript(t, `
echo "1" >> "`+counterFile+`"
echo 'partial stdout info'
echo 'Error: invalid flag combination' >&2
exit 2
`)

	cfg := DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = script
	cfg.Now = func() time.Time { return now }
	p := NewAntigravityCLIProvider(cfg)

	res, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID:       "exp-exit2",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      5 * time.Second,
		Financial:    fin,
	}, nil)
	if err == nil || KindOf(err) != ErrKindExecutionFailed {
		t.Fatalf("expected ErrKindExecutionFailed, got %v", err)
	}
	if res.Outcome != OutcomeFailed {
		t.Fatalf("expected OutcomeFailed, got %s", res.Outcome)
	}

	var meta CLIExecutionMetadata
	if uErr := json.Unmarshal([]byte(res.Note), &meta); uErr != nil {
		t.Fatalf("unmarshal failure metadata: %v", uErr)
	}
	if meta.ExitCode != 2 {
		t.Fatalf("expected exit_code=2, got %d", meta.ExitCode)
	}
	if meta.FailureStage != "subprocess" || meta.ErrorKind != ErrKindExecutionFailed {
		t.Fatalf("unexpected failure stage/kind: stage=%q kind=%q", meta.FailureStage, meta.ErrorKind)
	}
	if !strings.Contains(meta.StderrPreview, "Error: invalid flag combination") {
		t.Fatalf("expected stderr preserved, got %q", meta.StderrPreview)
	}
	if !strings.Contains(meta.StdoutPreview, "partial stdout info") {
		t.Fatalf("expected stdout preserved, got %q", meta.StdoutPreview)
	}
	if len(meta.SanitizedArgs) == 0 || meta.SanitizedArgs[len(meta.SanitizedArgs)-1] != "--print=Responda exatamente com: PRAXIS_OK" {
		t.Fatalf("expected sanitized_args with --print=..., got %#v", meta.SanitizedArgs)
	}
	if meta.Settings.ConfirmedExternally != "unknown" || !meta.Settings.AppliedLocally {
		t.Fatalf("unexpected settings enforcement status: %+v", meta.Settings)
	}

	rawCount, err := os.ReadFile(counterFile)
	if err != nil {
		t.Fatalf("read counter: %v", err)
	}
	if lines := strings.Split(strings.TrimSpace(string(rawCount)), "\n"); len(lines) != 1 {
		t.Fatalf("expected zero retries (1 invocation), got %d", len(lines))
	}
}

func TestAntigravityCLI_SanitizationAndTruncationOfDiagnostics(t *testing.T) {
	t.Parallel()
	raw := "Authorization: Bearer super_secret_tok_123\n" +
		"ya29.a0AfH6SM_fake_oauth_token_value\n" +
		"AIzaSyFakeGoogleApiKey1234567890\n" +
		"sk-FakeOpenAIKey1234567890abcd\n" +
		"Cookie: session=abc123; sid=xyz789\n" +
		"MY_SECRET_TOKEN=topsecretvalue\n" +
		`{"access_token":"secret_json_val","ok":true}`

	sanitized, truncated := SanitizeDiagnosticText(raw, 4096)
	if truncated {
		t.Fatalf("did not expect truncation within 4096 bytes")
	}
	for _, forbidden := range []string{
		"super_secret_tok_123",
		"a0AfH6SM_fake_oauth_token_value",
		"AIzaSyFakeGoogleApiKey1234567890",
		"sk-FakeOpenAIKey1234567890abcd",
		"session=abc123",
		"topsecretvalue",
		"secret_json_val",
	} {
		if strings.Contains(sanitized, forbidden) {
			t.Fatalf("sensitive material %q leaked in sanitized output:\n%s", forbidden, sanitized)
		}
	}

	// Verifica truncamento determinístico
	longText := strings.Repeat("a", 5000)
	cut, wasTrunc := SanitizeDiagnosticText(longText, 128)
	if !wasTrunc || !strings.HasSuffix(cut, "...[truncated]") {
		t.Fatalf("expected truncated preview with marker, got truncated=%t len=%d", wasTrunc, len(cut))
	}
}

func TestAntigravityCLI_ObservedModelAbsenceAndMismatchAndToolHonesty(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	now := time.Now().UTC()
	auth, _ := NewFinancialAuthority()
	fin := mustSignedFinancialStatus(t, auth, now)

	// Caso 1: modelo observado ausente e sem telemetria de ferramentas (workspace intacto)
	workDir1 := t.TempDir()
	script1 := writeFakeAgyScript(t, `echo '{"result":"PRAXIS_OK"}'`)
	cfg1 := DefaultSafeAntigravityCLIConfig(auth)
	cfg1.BinaryPath = script1
	cfg1.Now = func() time.Time { return now }
	p1 := NewAntigravityCLIProvider(cfg1)

	res1, err := p1.Execute(context.Background(), ExecutionRequest{
		TaskID:       "missing-model",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir1,
		Timeout:      5 * time.Second,
		Financial:    fin,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var meta1 CLIExecutionMetadata
	if err := json.Unmarshal([]byte(res1.Note), &meta1); err != nil {
		t.Fatalf("unmarshal meta1: %v", err)
	}
	if meta1.ObservedModel != "unknown" {
		t.Fatalf("expected observed_model=unknown when absent in provider output, got %q", meta1.ObservedModel)
	}
	if !meta1.WorkspaceClean || meta1.ToolInvocationsObserved != "unknown" || meta1.NoEditToolsExecutedState != "unknown" {
		t.Fatalf("expected workspace_clean=true with unknown tool telemetry, got %+v", meta1)
	}

	// Caso 2: modelo observado diferente do solicitado + lista vazia explícita de tool_calls
	workDir2 := t.TempDir()
	script2 := writeFakeAgyScript(t, `echo '{"result":"PRAXIS_OK","model":"gemini-4-neon-low","tool_calls":[]}'`)
	cfg2 := DefaultSafeAntigravityCLIConfig(auth)
	cfg2.BinaryPath = script2
	cfg2.Now = func() time.Time { return now }
	p2 := NewAntigravityCLIProvider(cfg2)

	res2, err := p2.Execute(context.Background(), ExecutionRequest{
		TaskID:       "mismatch-model",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir2,
		Timeout:      5 * time.Second,
		Financial:    fin,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var meta2 CLIExecutionMetadata
	if err := json.Unmarshal([]byte(res2.Note), &meta2); err != nil {
		t.Fatalf("unmarshal meta2: %v", err)
	}
	if meta2.RequestedModel != "gemini-4-hydrogen-low" || meta2.ObservedModel != "gemini-4-neon-low" {
		t.Fatalf("expected requested=hydrogen-low and observed=neon-low, got req=%q obs=%q", meta2.RequestedModel, meta2.ObservedModel)
	}
	if meta2.ToolInvocationsObserved != "none" || meta2.NoEditToolsExecutedState != "verified_no_tools" {
		t.Fatalf("expected verified_no_tools when tool_calls=[], got %+v", meta2)
	}
}

func TestAntigravityCLI_SuccessSanitizedEnvAndArgs(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	now := time.Now().UTC()
	auth, _ := NewFinancialAuthority()
	fin := mustSignedFinancialStatus(t, auth, now)
	workDir := t.TempDir()
	captureFile := filepath.Join(t.TempDir(), "captured.txt")

	script := writeFakeAgyScript(t, `
if [ -n "${GEMINI_API_KEY:-}" ] || [ -n "${OPENAI_API_KEY:-}" ] || [ -n "${GOOGLE_APPLICATION_CREDENTIALS:-}" ]; then
  echo "LEAKED_CREDENTIAL" >&2
  exit 99
fi
printf '%s\n' "$@" > "`+captureFile+`"
echo '{"result":"PRAXIS_OK","model":"gemini-4-hydrogen-low","tool_calls":[],"usage":{"input_tokens":12,"output_tokens":3}}'
`)

	cfg := DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = script
	cfg.HostEnv = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + workDir,
		"GEMINI_API_KEY=should-be-blocked",
		"OPENAI_API_KEY=should-be-blocked",
		"GOOGLE_APPLICATION_CREDENTIALS=/tmp/fake.json",
	}
	cfg.Now = func() time.Time { return now }
	p := NewAntigravityCLIProvider(cfg)

	var seenEvents []Event
	res, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID:       "exp-ok",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      10 * time.Second,
		Financial:    fin,
	}, func(ev Event) {
		seenEvents = append(seenEvents, ev)
	})
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
	if res.Outcome != OutcomeSucceeded || res.Output != "PRAXIS_OK" {
		t.Fatalf("unexpected result: outcome=%s output=%q", res.Outcome, res.Output)
	}
	if len(seenEvents) < 2 {
		t.Fatalf("expected structured events, got %d", len(seenEvents))
	}

	var meta CLIExecutionMetadata
	if err := json.Unmarshal([]byte(res.Note), &meta); err != nil {
		t.Fatalf("unmarshal metadata note: %v", err)
	}
	if meta.Simulated || meta.ExitCode != 0 || !meta.WorkspaceClean || !meta.JSONStructured {
		t.Fatalf("unexpected metadata: %+v", meta)
	}
	if meta.EnvBlockedCount != 3 || !strings.Contains(meta.UsageObserved, "input_tokens") {
		t.Fatalf("unexpected env/usage metadata: %+v", meta)
	}
	if meta.NoEditToolsExecutedState != "verified_no_tools" {
		t.Fatalf("expected verified_no_tools, got %q", meta.NoEditToolsExecutedState)
	}

	rawArgs, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatalf("read captured args: %v", err)
	}
	gotArgs := string(rawArgs)
	for _, want := range []string{"--model", "gemini-4-hydrogen-low", "--mode", "plan", "--sandbox", "--disable-slash-commands", "--output-format", "json", `{"useG1Credits":false}`, "--print=Responda exatamente com: PRAXIS_OK"} {
		if !strings.Contains(gotArgs, want) {
			t.Fatalf("expected arg %q in captured args:\n%s", want, gotArgs)
		}
	}
}

func TestAntigravityCLI_DetectsWorkspaceMutation(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	now := time.Now().UTC()
	auth, _ := NewFinancialAuthority()
	fin := mustSignedFinancialStatus(t, auth, now)
	workDir := t.TempDir()

	script := writeFakeAgyScript(t, `
touch unauthorized-edit.txt
echo '{"result":"PRAXIS_OK","model":"gemini-4-hydrogen-low","tool_calls":[]}'
`)
	cfg := DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = script
	cfg.Now = func() time.Time { return now }
	p := NewAntigravityCLIProvider(cfg)

	res, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID:       "exp-mutate",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      5 * time.Second,
		Financial:    fin,
	}, nil)
	if KindOf(err) != ErrKindInvalidResult {
		t.Fatalf("expected ErrKindInvalidResult on workspace mutation, got %v", err)
	}
	if res.Outcome != OutcomeInvalid {
		t.Fatalf("expected OutcomeInvalid, got %s", res.Outcome)
	}
}

func TestAntigravityCLI_TimeoutZeroRetriesAndCancellation(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	now := time.Now().UTC()
	auth, _ := NewFinancialAuthority()
	fin := mustSignedFinancialStatus(t, auth, now)
	workDir := t.TempDir()
	counterFile := filepath.Join(t.TempDir(), "invocations.txt")

	script := writeFakeAgyScript(t, `
echo "1" >> "`+counterFile+`"
sleep 5
`)
	cfg := DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = script
	cfg.Now = func() time.Time { return now }
	p := NewAntigravityCLIProvider(cfg)

	res, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID:       "exp-timeout",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      150 * time.Millisecond,
		Financial:    fin,
	}, nil)
	if KindOf(err) != ErrKindTimeout {
		t.Fatalf("expected ErrKindTimeout, got %v", err)
	}
	if res.Outcome != OutcomeTimeout {
		t.Fatalf("expected OutcomeTimeout, got %s", res.Outcome)
	}

	rawCount, err := os.ReadFile(counterFile)
	if err != nil {
		t.Fatalf("read invocation counter: %v", err)
	}
	if lines := strings.Split(strings.TrimSpace(string(rawCount)), "\n"); len(lines) != 1 {
		t.Fatalf("expected exactly 1 invocation (zero retries), got %d", len(lines))
	}
}

func TestAntigravityCLI_ProbeAndListModelsParsing(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	script := writeFakeAgyScript(t, `
if [ "$1" = "--version" ]; then
  echo "1.5.21"
  exit 0
fi
if [ "$1" = "models" ]; then
  printf '\r⠋ Fetching available models...\rgemini-4-hydrogen-low          Gemini 4 Hydrogen (Low)\ngemini-4-neon-medium           Gemini 4 Neon (Medium)\n'
  exit 0
fi
`)
	cfg := DefaultSafeAntigravityCLIConfig(nil)
	cfg.BinaryPath = script
	p := NewAntigravityCLIProvider(cfg)

	probe, err := p.Probe(context.Background())
	if err != nil {
		t.Fatalf("probe failed: %v", err)
	}
	if probe.Availability != AvailabilityAvailable || probe.Info.Version != "1.5.21" {
		t.Fatalf("unexpected probe result: %+v", probe)
	}
	if probe.Financial.State != FinancialUnverified {
		t.Fatalf("probe must report FinancialUnverified, got %s", probe.Financial.State)
	}

	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatalf("list models failed: %v", err)
	}
	if len(models) != 2 || models[0].ID != "gemini-4-hydrogen-low" {
		t.Fatalf("unexpected parsed models: %+v", models)
	}
}

func TestAntigravityCLI_RealFixtureSchemaAndTokenAccounting(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	fixturePath := filepath.Join("testdata", "agy_print_success.json")
	fixtureBytes, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixturePath, err)
	}

	now := time.Now().UTC()
	auth, _ := NewFinancialAuthority()
	fin := mustSignedFinancialStatus(t, auth, now)
	workDir := t.TempDir()

	script := writeFakeAgyScript(t, `cat "`+fixturePath+`"`)
	// Garante caminho absoluto da fixture para o script rodando em workDir
	absFixture, err := filepath.Abs(fixturePath)
	if err != nil {
		t.Fatalf("abs fixture: %v", err)
	}
	_ = fixtureBytes
	script = writeFakeAgyScript(t, `cat "`+absFixture+`"`)

	cfg := DefaultSafeAntigravityCLIConfig(auth)
	cfg.BinaryPath = script
	cfg.DisableSlashCmds = false // testa parsing limpo sem advertência de modo
	cfg.Now = func() time.Time { return now }
	p := NewAntigravityCLIProvider(cfg)

	res, err := p.Execute(context.Background(), ExecutionRequest{
		TaskID:       "fixture-real-schema",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      5 * time.Second,
		Financial:    fin,
	}, nil)
	if err != nil {
		t.Fatalf("execute with real fixture failed: %v", err)
	}
	if res.Output != "PRAXIS_OK" {
		t.Fatalf("expected trimmed PRAXIS_OK, got %q", res.Output)
	}

	var meta CLIExecutionMetadata
	if err := json.Unmarshal([]byte(res.Note), &meta); err != nil {
		t.Fatalf("unmarshal meta: %v", err)
	}
	if meta.ProviderStatus != "SUCCESS" || meta.NumTurns != 1 {
		t.Fatalf("expected status=SUCCESS and num_turns=1, got status=%q turns=%d", meta.ProviderStatus, meta.NumTurns)
	}
	if meta.ProviderDurationSeconds < 1.65 || meta.ProviderDurationSeconds > 1.66 {
		t.Fatalf("expected provider_duration_seconds ~1.651, got %v", meta.ProviderDurationSeconds)
	}
	if meta.TotalDuration == "" {
		t.Fatalf("expected non-empty total_duration observed by Praxis")
	}
	if !meta.Tokens.Available || meta.Tokens.InputTokens != 10805 || meta.Tokens.OutputTokens != 38 ||
		meta.Tokens.ThinkingTokens != 32 || meta.Tokens.CacheReadTokens != 0 || meta.Tokens.TotalTokens != 10843 {
		t.Fatalf("unexpected token accounting (must not double-count thinking_tokens): %+v", meta.Tokens)
	}
	if meta.ObservedModel != "unknown" {
		t.Fatalf("expected observed_model=unknown for real agy schema, got %q", meta.ObservedModel)
	}
	if meta.ToolInvocationsObserved != "unknown" || meta.NoEditToolsExecutedState != "unknown" {
		t.Fatalf("expected unknown tool telemetry for real agy schema, got tools=%q state=%q",
			meta.ToolInvocationsObserved, meta.NoEditToolsExecutedState)
	}
}

func TestAntigravityCLI_ModeIgnoredWarningAndBlocking(t *testing.T) {
	// Não usa t.Parallel() para evitar corrida Linux ETXTBSY entre writeFakeAgyScript e fork()/exec().
	now := time.Now().UTC()
	auth, _ := NewFinancialAuthority()
	fin := mustSignedFinancialStatus(t, auth, now)
	workDir := t.TempDir()

	// 1. Bloqueio estático pré-execução quando RequireEffectiveMode=true e --mode plan + --disable-slash-commands
	counterFile := filepath.Join(t.TempDir(), "calls.txt")
	script := writeFakeAgyScript(t, `
echo "1" >> "`+counterFile+`"
echo 'warning: --mode plan has no effect while slash command expansion is disabled.' >&2
echo '{"status":"SUCCESS","response":"PRAXIS_OK\n","num_turns":1}'
`)
	cfgBlock := DefaultSafeAntigravityCLIConfig(auth)
	cfgBlock.BinaryPath = script
	cfgBlock.RequireEffectiveMode = true
	cfgBlock.Now = func() time.Time { return now }
	pBlock := NewAntigravityCLIProvider(cfgBlock)

	resBlock, err := pBlock.Execute(context.Background(), ExecutionRequest{
		TaskID:       "mode-blocked",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      5 * time.Second,
		Financial:    fin,
	}, nil)
	if KindOf(err) != ErrKindInvalidRequest {
		t.Fatalf("expected ErrKindInvalidRequest when required mode is known to be ignored, got %v", err)
	}
	var metaBlock CLIExecutionMetadata
	if uErr := json.Unmarshal([]byte(resBlock.Note), &metaBlock); uErr != nil {
		t.Fatalf("unmarshal blocked meta: %v", uErr)
	}
	if metaBlock.Mode.Requested != "plan" || metaBlock.Mode.Effective != "ignored" || len(metaBlock.ConfigIncompatibilities) == 0 {
		t.Fatalf("expected mode ignored classification, got mode=%+v incompat=%+v", metaBlock.Mode, metaBlock.ConfigIncompatibilities)
	}
	if _, statErr := os.Stat(counterFile); !os.IsNotExist(statErr) {
		t.Fatalf("subprocess should not have been invoked when statically blocked")
	}

	// 2. Detecção dinâmica em stderr quando DisableSlashCmds=false mas o fornecedor ainda adverte que --mode foi ignorado
	cfgDyn := DefaultSafeAntigravityCLIConfig(auth)
	cfgDyn.BinaryPath = script
	cfgDyn.DisableSlashCmds = false
	cfgDyn.RequireEffectiveMode = true
	cfgDyn.Now = func() time.Time { return now }
	pDyn := NewAntigravityCLIProvider(cfgDyn)

	resDyn, err := pDyn.Execute(context.Background(), ExecutionRequest{
		TaskID:       "mode-dyn-blocked",
		Prompt:       "Responda exatamente com: PRAXIS_OK",
		Model:        "gemini-4-hydrogen-low",
		WorkspaceDir: workDir,
		Timeout:      5 * time.Second,
		Financial:    fin,
	}, nil)
	if KindOf(err) != ErrKindInvalidResult || resDyn.Outcome != OutcomeInvalid {
		t.Fatalf("expected OutcomeInvalid/ErrKindInvalidResult on dynamic mode-ignored warning, got outcome=%s err=%v", resDyn.Outcome, err)
	}
	var metaDyn CLIExecutionMetadata
	if uErr := json.Unmarshal([]byte(resDyn.Note), &metaDyn); uErr != nil {
		t.Fatalf("unmarshal dyn meta: %v", uErr)
	}
	if metaDyn.Mode.Effective != "ignored" || len(metaDyn.ConfigIncompatibilities) == 0 {
		t.Fatalf("expected dynamic mode ignored classification, got mode=%+v incompat=%+v", metaDyn.Mode, metaDyn.ConfigIncompatibilities)
	}
}

func TestAntigravityCLI_ConfinedRealFixtureRegression(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("testdata", "agy_print_confined_success.json"))
	if err != nil {
		t.Fatalf("read confined fixture: %v", err)
	}
	if strings.Contains(string(raw), "conversation_id") {
		t.Fatalf("sanitized confined fixture must not contain conversation_id")
	}

	parsed := parseCLIPrintOutput(string(raw))
	if !parsed.jsonStructured || parsed.text != "PRAXIS_OK" || parsed.providerStatus != "SUCCESS" {
		t.Fatalf("unexpected parsed confined fixture: %+v", parsed)
	}
	if parsed.numTurns != 1 || parsed.providerDurationSeconds != 1.839263056 {
		t.Fatalf("unexpected turns/duration: turns=%d dur=%f", parsed.numTurns, parsed.providerDurationSeconds)
	}
	if !parsed.tokens.Available ||
		parsed.tokens.InputTokens != 11352 ||
		parsed.tokens.OutputTokens != 66 ||
		parsed.tokens.ThinkingTokens != 60 ||
		parsed.tokens.CacheReadTokens != 0 ||
		parsed.tokens.TotalTokens != 11418 {
		t.Fatalf("unexpected confined fixture tokens: %+v", parsed.tokens)
	}
	if parsed.observedModel != "unknown" || parsed.toolInvocationsObserved != "unknown" {
		t.Fatalf("expected honest unknown model/tools for real confined schema, got model=%q tools=%q",
			parsed.observedModel, parsed.toolInvocationsObserved)
	}
}
