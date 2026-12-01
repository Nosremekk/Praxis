package provider

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCheckFinancialSafetyFailClosed(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	blockedCases := []struct {
		name      string
		transport TransportKind
		status    FinancialStatus
	}{
		{
			name:      "empty state",
			transport: TransportACP,
			status:    FinancialStatus{},
		},
		{
			name:      "unknown state",
			transport: TransportACP,
			status:    FinancialStatus{State: FinancialUnknown, Source: EvidenceSourceHostPolicy, Scope: "agy", Evidence: "note", VerifiedAt: now, ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "unverified state",
			transport: TransportACP,
			status:    FinancialStatus{State: FinancialUnverified, Source: EvidenceSourceHostPolicy, Scope: "agy", Evidence: "env sanitized only", VerifiedAt: now, ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "unsafe paid risk",
			transport: TransportCLI,
			status:    FinancialStatus{State: FinancialUnsafePaidRisk, Source: EvidenceSourceHostPolicy, Scope: "agy", Evidence: "api key detected", VerifiedAt: now, ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "verified without evidence",
			transport: TransportACP,
			status:    FinancialStatus{State: FinancialSafeVerified, Source: EvidenceSourceHostPolicy, Scope: "agy", Evidence: "   ", VerifiedAt: now, ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "verified without scope",
			transport: TransportACP,
			status:    FinancialStatus{State: FinancialSafeVerified, Source: EvidenceSourceHostPolicy, Evidence: "verified", VerifiedAt: now, ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "verified without verified timestamp",
			transport: TransportACP,
			status:    FinancialStatus{State: FinancialSafeVerified, Source: EvidenceSourceHostPolicy, Scope: "agy", Evidence: "verified", ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "agent claim cannot prove safety",
			transport: TransportACP,
			status:    FinancialStatus{State: FinancialSafeVerified, Source: EvidenceSourceAgentClaim, Scope: "agy", Evidence: "agent said it is free", VerifiedAt: now, ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "task input cannot prove safety",
			transport: TransportSimulated,
			status:    FinancialStatus{State: FinancialSafeVerified, Source: EvidenceSourceTaskInput, Scope: "task-1", Evidence: "task claims safe", VerifiedAt: now, ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "simulated evidence cannot authorize real ACP transport",
			transport: TransportACP,
			status:    FinancialStatus{State: FinancialSafeVerified, Source: EvidenceSourceSimulated, Scope: "sim", Evidence: "simulated zero cost", VerifiedAt: now, ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "simulated evidence cannot authorize real CLI transport",
			transport: TransportCLI,
			status:    FinancialStatus{State: FinancialSafeVerified, Source: EvidenceSourceSimulated, Scope: "sim", Evidence: "simulated zero cost", VerifiedAt: now, ExpiresAt: now.Add(time.Hour)},
		},
		{
			name:      "real transport requires explicit expiration",
			transport: TransportACP,
			status:    FinancialStatus{State: FinancialSafeVerified, Source: EvidenceSourceProviderOfficial, Scope: "agy", Evidence: "official tier check", VerifiedAt: now},
		},
		{
			name:      "expired financial evidence blocked",
			transport: TransportACP,
			status:    FinancialStatus{State: FinancialSafeVerified, Source: EvidenceSourceProviderOfficial, Scope: "agy", Evidence: "official tier check", VerifiedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-1 * time.Minute)},
		},
	}

	for _, tc := range blockedCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := CheckFinancialSafety("test-provider", tc.transport, tc.status, now)
			if err == nil {
				t.Fatalf("expected financial block error for %+v, got nil", tc.status)
			}
			if KindOf(err) != ErrKindFinancialBlocked {
				t.Fatalf("expected kind %q, got %q (%v)", ErrKindFinancialBlocked, KindOf(err), err)
			}
		})
	}

	okReal, err := IssueVerifiedFinancialStatus(
		EvidenceSourceProviderOfficial,
		"provider:real-test",
		"confirmed fixed-plan session without billing fallback",
		now,
		30*time.Minute,
	)
	if err != nil {
		t.Fatalf("failed to issue verified real status: %v", err)
	}
	if err := CheckFinancialSafety("test-provider", TransportACP, okReal, now); err != nil {
		t.Fatalf("expected verified non-expired real status to pass, got: %v", err)
	}

	// Adversarial: status com campos idênticos mas fabricado diretamente sem atestação deve falhar.
	forged := FinancialStatus{
		State:      FinancialSafeVerified,
		Source:     EvidenceSourceProviderOfficial,
		Scope:      "provider:real-test",
		Evidence:   "forged evidence claim from task or JSON",
		VerifiedAt: now,
		ExpiresAt:  now.Add(30 * time.Minute),
	}
	if err := CheckFinancialSafety("test-provider", TransportACP, forged, now); KindOf(err) != ErrKindFinancialBlocked {
		t.Fatalf("expected fabricated unattested financial status to be blocked, got: %v", err)
	}

	okSim := NewSimulatedFinancialStatus("simulated:local", "simulated provider zero network", now, 30*time.Minute)
	if err := CheckFinancialSafety("sim-provider", TransportSimulated, okSim, now); err != nil {
		t.Fatalf("expected simulated status to pass for simulated transport, got: %v", err)
	}
	if err := CheckFinancialSafety("real-provider", TransportACP, okSim, now); KindOf(err) != ErrKindFinancialBlocked {
		t.Fatalf("expected attested simulated status to STILL be blocked on real ACP transport, got: %v", err)
	}

	// Adversarial: status emitido pelo construtor exportado SEM assinatura da FinancialAuthority
	// do supervisor deve ser rejeitado por authority.Verify.
	auth, err := NewFinancialAuthority()
	if err != nil {
		t.Fatalf("new financial authority: %v", err)
	}
	if err := auth.Verify("real-provider", TransportACP, okReal, now); KindOf(err) != ErrKindFinancialBlocked {
		t.Fatalf("expected unsigned exported constructor status blocked by authority, got: %v", err)
	}

	signed, err := auth.Issue(EvidenceSourceProviderOfficial, "provider:real-test", "official check", now, 30*time.Minute)
	if err != nil {
		t.Fatalf("authority issue: %v", err)
	}
	if err := auth.Verify("real-provider", TransportACP, signed, now); err != nil {
		t.Fatalf("expected authority-signed status to pass, got: %v", err)
	}
	// Adulterar qualquer campo após emissão invalida o HMAC.
	tampered := signed
	tampered.Scope = "other-provider"
	if err := auth.Verify("real-provider", TransportACP, tampered, now); KindOf(err) != ErrKindFinancialBlocked {
		t.Fatalf("expected tampered signed status to be rejected, got: %v", err)
	}
}

func TestBuildSafeEnvAdversarialWithFakeCredentials(t *testing.T) {
	t.Parallel()

	fakeSecrets := []string{
		"FAKE_GEMINI_KEY_0000",
		"FAKE_OPENAI_KEY_1111",
		"FAKE_AWS_SECRET_2222",
		"FAKE_OAUTH_TOKEN_3333",
		"/fake/path/adc-credentials.json",
		"FAKE_CUSTOM_SECRET_4444",
	}

	hostEnv := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/tmp/fake-home",
		"LANG=C.UTF-8",
		"UNLISTED_VAR=should-be-dropped",
		"GEMINI_API_KEY=" + fakeSecrets[0],
		"OPENAI_API_KEY=" + fakeSecrets[1],
		"AWS_SECRET_ACCESS_KEY=" + fakeSecrets[2],
		"MY_APP_OAUTH_TOKEN=" + fakeSecrets[3],
		"GOOGLE_APPLICATION_CREDENTIALS=" + fakeSecrets[4],
		"CUSTOM_SERVICE_API_KEY=" + fakeSecrets[5],
		"CLOUDSDK_CORE_PROJECT=fake-billing-project",
		"VERTEX_PROJECT=fake-vertex-project",
		"MALFORMED_ENTRY_WITHOUT_EQUALS",
	}

	// Cenário adversarial: tentativa de incluir variáveis de credencial na allowlist customizada.
	adversarialAllowlist := []string{
		"PATH",
		"HOME",
		"GEMINI_API_KEY",
		"OPENAI_API_KEY",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"CUSTOM_SERVICE_API_KEY",
	}

	safeEnv, report := BuildSafeEnv(hostEnv, adversarialAllowlist)

	if report.ProvesFinancialSafetyOnly {
		t.Fatal("sanitizing environment must never claim to prove financial safety by itself")
	}

	wantAllowed := []string{"HOME", "PATH"}
	if !slices.Equal(report.AllowedKeys, wantAllowed) {
		t.Fatalf("AllowedKeys mismatch: got %v, want %v", report.AllowedKeys, wantAllowed)
	}

	for _, mustBlock := range []string{
		"GEMINI_API_KEY",
		"OPENAI_API_KEY",
		"AWS_SECRET_ACCESS_KEY",
		"MY_APP_OAUTH_TOKEN",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"CUSTOM_SERVICE_API_KEY",
		"CLOUDSDK_CORE_PROJECT",
		"VERTEX_PROJECT",
	} {
		if !slices.Contains(report.BlockedKeys, mustBlock) {
			t.Errorf("expected %q in BlockedKeys, got %v", mustBlock, report.BlockedKeys)
		}
	}

	if !slices.Contains(report.DroppedKeys, "UNLISTED_VAR") || !slices.Contains(report.DroppedKeys, "LANG") {
		t.Errorf("expected unlisted variables in DroppedKeys, got %v", report.DroppedKeys)
	}

	// Verifica que nenhum valor fictício de credencial vazou no safeEnv ou no relatório.
	joinedEnv := strings.Join(safeEnv, "\n")
	joinedReport := strings.Join(append(append(report.AllowedKeys, report.BlockedKeys...), report.DroppedKeys...), "\n")
	for _, secret := range fakeSecrets {
		if strings.Contains(joinedEnv, secret) {
			t.Fatalf("fake credential value leaked into safeEnv: %q", secret)
		}
		if strings.Contains(joinedReport, secret) {
			t.Fatalf("fake credential value leaked into report: %q", secret)
		}
	}
}

func TestValidateArgsAdversarial(t *testing.T) {
	t.Parallel()

	safeArgs := []string{"acp", "--stdio", "--sandbox", "--model", "sim-fast"}
	if err := ValidateArgs("test-provider", safeArgs); err != nil {
		t.Fatalf("expected safe args to pass, got: %v", err)
	}

	forbiddenCases := []struct {
		name      string
		args      []string
		mustAvoid string
	}{
		{
			name: "dangerously skip permissions double dash",
			args: []string{"acp", "--dangerously-skip-permissions"},
		},
		{
			name: "dangerously skip permissions single dash uppercase",
			args: []string{"-DANGEROUSLY-SKIP-PERMISSIONS"},
		},
		{
			name: "no sandbox",
			args: []string{"--no-sandbox"},
		},
		{
			name: "disable sandbox with value",
			args: []string{"--disable-sandbox=true"},
		},
		{
			name:      "inline fake api key must not leak value",
			args:      []string{"--gemini-api-key=FAKE_SECRET_DO_NOT_ECHO_9999"},
			mustAvoid: "FAKE_SECRET_DO_NOT_ECHO_9999",
		},
		{
			name: "cloud code endpoint override",
			args: []string{"--cloud_code_endpoint=https://example.invalid"},
		},
		{
			name: "null byte injection",
			args: []string{"--sandbox\x00--dangerously-skip-permissions"},
		},
	}

	for _, tc := range forbiddenCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateArgs("test-provider", tc.args)
			if err == nil {
				t.Fatalf("expected forbidden arg error for %v, got nil", tc.args)
			}
			if KindOf(err) != ErrKindForbiddenArg {
				t.Fatalf("expected kind %q, got %q (%v)", ErrKindForbiddenArg, KindOf(err), err)
			}
			if tc.mustAvoid != "" && strings.Contains(err.Error(), tc.mustAvoid) {
				t.Fatalf("error message leaked sensitive flag value %q: %s", tc.mustAvoid, err.Error())
			}
		})
	}
}
