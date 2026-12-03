package scheduler

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/project"
	"praxis/internal/provider"
	"praxis/internal/selector"
	"praxis/internal/task"
)

func testProj() project.Project {
	return project.Project{
		ID:              "proj-ops",
		Name:            "Ops Demo",
		RootPath:        "/tmp/ops",
		TargetBranch:    "main",
		Active:          true,
		MaxAuthLevel:    task.AuthLevelMerge, // N4
		AllowedScopes:   []string{"internal/", "docs/"},
		ProtectedScopes: []string{"secrets/"},
		DefaultTimeout:  60 * time.Second,
		GitRepo:         true,
	}
}

func TestOperationalGrant_ValidExpiredRevokedAndSecurityBoundaries(t *testing.T) {
	proj := testProj()
	now := time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC)

	valid := OperationalGrant{
		ID:                         "g-1",
		ProjectID:                  proj.ID,
		AuthorizedBy:               "vini",
		MaxAuthLevel:               task.AuthLevelMerge,
		AllowedScopes:              []string{"docs/"},
		AuthorizedProviders:        []string{"antigravity-cli"},
		SelectionPolicy:            selector.ProfileOvernight,
		AllowedTaskKinds:           []task.Kind{task.KindDeterministic, task.KindAgent},
		ExpiresAt:                  now.Add(12 * time.Hour),
		MaxRealAICalls:             10,
		MaxTasks:                   20,
		MaxDuration:                8 * time.Hour,
		MaxContextBytes:            128 * 1024,
		FinancialMode:              provider.FinancialModeSubscription,
		PaidFallbackAllowed:        false,
		ContractualCompatibilityOK: true,
		PromotionPolicy:            PromotionExplicitAutoLocal,
		CreatedAt:                  now,
	}
	valid.GrantHash = ComputeGrantHash(valid)

	// 1. Válida
	if err := ValidateGrant(valid, proj, now); err != nil {
		t.Fatalf("expected valid grant, got: %v", err)
	}
	agentTask := task.Task{ID: "t1", Kind: task.KindAgent, AuthLevel: task.AuthLevelDevLocal}
	if err := ValidateGrantForRealInference(valid, proj, agentTask, "antigravity-cli", "gemini-4-carbon-high", now); err != nil {
		t.Fatalf("expected real inference allowed by valid grant, got: %v", err)
	}

	// 2. Expirada
	if err := ValidateGrant(valid, proj, now.Add(13*time.Hour)); !errors.Is(err, ErrGrantExpired) {
		t.Fatalf("expected ErrGrantExpired, got: %v", err)
	}

	// 3. Revogada
	rev := valid
	rev.Revoked = true
	rev.RevokeReason = "manual revoke"
	if err := ValidateGrant(rev, proj, now); !errors.Is(err, ErrGrantRevoked) {
		t.Fatalf("expected ErrGrantRevoked, got: %v", err)
	}

	// 4. Ampliação de autorização acima do teto do projeto
	projN2 := proj
	projN2.MaxAuthLevel = task.AuthLevelDevLocal
	if err := ValidateGrant(valid, projN2, now); !errors.Is(err, ErrGrantPolicyDenied) {
		t.Fatalf("expected ErrGrantPolicyDenied when grant exceeds project ceiling, got: %v", err)
	}

	// 5. Fallback pago bloqueado
	badPaid := valid
	badPaid.PaidFallbackAllowed = true
	badPaid.GrantHash = ""
	if err := ValidateGrant(badPaid, proj, now); !errors.Is(err, ErrGrantPolicyDenied) {
		t.Fatalf("expected ErrGrantPolicyDenied for paid fallback, got: %v", err)
	}

	// 6. Auto-integração sem N4 bloqueada
	badPromo := valid
	badPromo.MaxAuthLevel = task.AuthLevelDevLocal
	badPromo.GrantHash = ""
	if err := ValidateGrant(badPromo, proj, now); !errors.Is(err, ErrGrantPolicyDenied) {
		t.Fatalf("expected ErrGrantPolicyDenied for auto_integration without N4, got: %v", err)
	}

	// 7. Falha financeira e ausência de confirmação contratual bloqueiam inferência real
	badFin := valid
	badFin.FinancialMode = provider.FinancialModeUnknown
	badFin.GrantHash = ComputeGrantHash(badFin)
	if err := ValidateGrantForRealInference(badFin, proj, agentTask, "antigravity-cli", "", now); !errors.Is(err, ErrGrantPolicyDenied) {
		t.Fatalf("expected financial block, got: %v", err)
	}
	noContract := valid
	noContract.ContractualCompatibilityOK = false
	noContract.GrantHash = ComputeGrantHash(noContract)
	if err := ValidateGrantForRealInference(noContract, proj, agentTask, "antigravity-cli", "", now); !errors.Is(err, ErrGrantPolicyDenied) {
		t.Fatalf("expected contractual block, got: %v", err)
	}
}

func TestScheduleWindow_CrossesMidnightAndOwnerProposedConfig(t *testing.T) {
	ownerJSON := `{
		"timezone": "America/Sao_Paulo",
		"window_start": "23:00",
		"window_end": "07:00",
		"minimum_quota_remaining_percent": 10,
		"max_ai_calls": 10,
		"concurrency": 1,
		"profile": "overnight",
		"promotion_policy": "explicitly_authorized_auto_integration",
		"paid_fallback": false,
		"automatic_ai_retry": false,
		"deterministic_recovery": true
	}`
	var cfg ScheduleConfig
	if err := json.Unmarshal([]byte(ownerJSON), &cfg); err != nil {
		t.Fatalf("unmarshal owner config: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate owner config: %v", err)
	}

	loc, _ := time.LoadLocation("America/Sao_Paulo")
	// 23:30 SP -> dentro da janela, mesma window_key de 02:00 do dia seguinte!
	t2330 := time.Date(2026, 12, 2, 23, 30, 0, 0, loc)
	t0200 := time.Date(2026, 12, 3, 2, 0, 0, 0, loc)
	t0655 := time.Date(2026, 12, 3, 6, 55, 0, 0, loc)
	t1200 := time.Date(2026, 12, 3, 12, 0, 0, 0, loc)

	e1 := cfg.EvaluateWindow(t2330, 10*time.Minute)
	e2 := cfg.EvaluateWindow(t0200, 10*time.Minute)
	if !e1.Allowed || !e2.Allowed || e1.WindowKey != e2.WindowKey {
		t.Fatalf("expected midnight-crossing window allowed with same WindowKey, got e1=%+v e2=%+v", e1, e2)
	}
	// 06:55 com taskTimeout=10m -> janela restante (5m) < timeout (10m) -> bloqueado!
	eEnd := cfg.EvaluateWindow(t0655, 10*time.Minute)
	if eEnd.Allowed || !strings.Contains(eEnd.Reason, "shorter than task timeout") {
		t.Fatalf("expected window-end timeout guard, got %+v", eEnd)
	}
	// 12:00 -> fora da janela
	eOut := cfg.EvaluateWindow(t1200, 5*time.Minute)
	if eOut.Allowed {
		t.Fatalf("expected outside window at 12:00, got %+v", eOut)
	}
}

func TestQuotaGate_ReserveExhaustionResetUnconfirmedAndResume(t *testing.T) {
	now := time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)
	validUntil := now.Add(15 * time.Minute)
	resetSoon := now.Add(1 * time.Hour)
	pct := func(v float64) *float64 { return &v }

	// 1. Abaixo da reserva mínima (8% < 10%) -> suspende grupo
	qLow := []provider.QuotaBucketObservation{
		{ProviderID: "antigravity-cli", QuotaGroup: "Gemini Models", Window: "weekly", RemainingPercent: pct(8.0), ResetAt: &resetSoon, ObservedAt: now, ValidUntil: &validUntil, Validity: provider.QuotaValidityValid},
	}
	rLow := EvaluateQuotaGate(now, "Gemini Models", qLow, 15*time.Minute, 10.0, 5*time.Minute)
	if rLow.Allowed || !rLow.SuspendGroup || !strings.Contains(rLow.Reason, "quota_below_reserve") {
		t.Fatalf("expected quota_below_reserve suspension, got %+v", rLow)
	}

	// 2. Reset previsto já passou (now = resetSoon + 10m), mas observação é anterior ao reset -> NÃO presume renovação!
	afterReset := resetSoon.Add(10 * time.Minute)
	rUnconf := EvaluateQuotaGate(afterReset, "Gemini Models", qLow, 2*time.Hour, 10.0, 5*time.Minute)
	if rUnconf.Allowed || !strings.Contains(rUnconf.Reason, "quota_reset_unconfirmed") {
		t.Fatalf("expected quota_reset_unconfirmed after reset without fresh observation, got %+v", rUnconf)
	}

	// 3. Nova observação após o reset confirmando 95% -> retoma!
	freshValid := afterReset.Add(15 * time.Minute)
	qFresh := []provider.QuotaBucketObservation{
		{ProviderID: "antigravity-cli", QuotaGroup: "Gemini Models", Window: "weekly", RemainingPercent: pct(95.0), ObservedAt: afterReset, ValidUntil: &freshValid, Validity: provider.QuotaValidityValid},
	}
	rOk := EvaluateQuotaGate(afterReset, "Gemini Models", qFresh, 15*time.Minute, 10.0, 5*time.Minute)
	if !rOk.Allowed {
		t.Fatalf("expected resume after confirmed fresh quota observation, got %+v", rOk)
	}
}

func TestProviderBinaryRotationDetection(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "agy")
	_ = os.WriteFile(bin, []byte("binary-v1"), 0o755)

	fp1, err := InspectProviderBinary("antigravity-cli", bin, "1.5.22", time.Now().UTC())
	if err != nil {
		t.Fatalf("InspectProviderBinary 1: %v", err)
	}
	if r := VerifyProviderBinaryConsistency(&fp1, fp1); !r.Consistent || r.Changed {
		t.Fatalf("expected consistent binary, got %+v", r)
	}

	// Simula atualização/rotação do executável agy durante sessão ativa!
	_ = os.WriteFile(bin, []byte("binary-v2-updated"), 0o755)
	fp2, err := InspectProviderBinary("antigravity-cli", bin, "1.5.23", time.Now().UTC())
	if err != nil {
		t.Fatalf("InspectProviderBinary 2: %v", err)
	}
	res := VerifyProviderBinaryConsistency(&fp1, fp2)
	if res.Consistent || !res.Changed || !res.SuspendNewInferences || !res.RequiresReauthorization {
		t.Fatalf("expected suspension and reauthorization on binary rotation, got %+v", res)
	}
}

func TestDailyReportRenderingFormats(t *testing.T) {
	rep := DailyReport{
		ReportID:            "daily-001",
		WindowKey:           "2026-12-02_23:00-07:00",
		GeneratedAt:         time.Date(2026, 12, 3, 7, 1, 0, 0, time.UTC),
		TasksPlanned:        4,
		TasksExecuted:       4,
		DeterministicTasks:  2,
		SimulatedAICalls:    1,
		CandidatesApproved:  1,
		TotalDuration:       "12s",
		InterruptionReasons: []string{"quota_below_reserve"},
		NextActions:         []string{"Review pending approvals"},
	}
	for _, fmtName := range []string{"text", "markdown", "json"} {
		out, err := RenderDailyReport(rep, fmtName)
		if err != nil || !strings.Contains(out, "daily-001") {
			t.Fatalf("RenderDailyReport(%s) failed: err=%v out=%s", fmtName, err, out)
		}
	}
}
