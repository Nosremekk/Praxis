package selector

import (
	"strings"
	"testing"
	"time"

	"praxis/internal/provider"
	"praxis/internal/task"
)

func floatPtr(v float64) *float64 { return &v }

func TestClassifyTask_T0ToT4AndUncertainty(t *testing.T) {
	// T0 determinística
	c0 := ClassifyTask(TaskClassificationInput{TaskKind: task.KindDeterministic, Title: "Inventory"})
	if c0.Category != CategoryT0 || c0.NeedsAI {
		t.Fatalf("expected T0 without AI, got %+v", c0)
	}

	// T1 documentação
	c1 := ClassifyTask(TaskClassificationInput{
		TaskKind:          task.KindAgent,
		Title:             "Update README",
		Objective:         "Document installation steps",
		Scope:             []string{"docs/guide.md"},
		ValidationProfile: "documentation",
	})
	if c1.Category != CategoryT1 || !c1.NeedsAI {
		t.Fatalf("expected T1, got %+v", c1)
	}

	// T2 implementação localizada
	c2 := ClassifyTask(TaskClassificationInput{
		TaskKind:          task.KindAgent,
		Title:             "Add helper",
		Objective:         "Add formatting helper in internal/version",
		Scope:             []string{"internal/version/version.go"},
		ValidationProfile: "go",
	})
	if c2.Category != CategoryT2 {
		t.Fatalf("expected T2, got %+v", c2)
	}

	// T3 arquitetura complexa
	c3 := ClassifyTask(TaskClassificationInput{
		TaskKind:          task.KindAgent,
		Title:             "Refactor scheduler architecture",
		Objective:         "Investigate concurrency and migration integration",
		Scope:             []string{"internal/engine/engine.go"},
		ValidationProfile: "go",
		RiskLevel:         "high",
	})
	if c3.Category != CategoryT3 {
		t.Fatalf("expected T3, got %+v", c3)
	}

	// T4 segurança / crítico
	c4 := ClassifyTask(TaskClassificationInput{
		TaskKind:          task.KindAgent,
		Title:             "Audit financial guard",
		Objective:         "Harden sandbox authorization fail-closed check",
		Scope:             []string{"internal/authz/authz.go"},
		ValidationProfile: "go",
		RiskLevel:         "critical",
	})
	if c4.Category != CategoryT4 {
		t.Fatalf("expected T4, got %+v", c4)
	}

	// Classificação incerta
	cUnc := ClassifyTask(TaskClassificationInput{TaskKind: task.KindAgent})
	if !cUnc.Uncertain || len(cUnc.UncertaintyReasons) == 0 {
		t.Fatalf("expected uncertain classification for empty signals, got %+v", cUnc)
	}

	// Override explícito
	cOv := ClassifyTask(TaskClassificationInput{TaskKind: task.KindAgent, UserOverride: CategoryT3})
	if cOv.Category != CategoryT3 || !cOv.OverrideApplied {
		t.Fatalf("expected explicit override to T3, got %+v", cOv)
	}
}

func TestSelectModel_MandatorySecurityAndQuotaScenarios(t *testing.T) {
	now := time.Date(2026, 12, 2, 19, 0, 0, 0, time.UTC)
	validUntil := now.Add(10 * time.Minute)
	resetTime := now.Add(2 * time.Hour)

	catalog := []provider.CatalogModel{
		{ProviderID: "antigravity-cli", ModelID: "gemini-4-carbon-high", QuotaGroup: "Gemini Models", AvailabilityState: provider.ModelStateUsable},
		{ProviderID: "antigravity-cli", ModelID: "gemini-4-hydrogen-low", QuotaGroup: "Gemini Models", AvailabilityState: provider.ModelStateUsable},
		{ProviderID: "antigravity-cli", ModelID: "claude-opus-5-5-high", QuotaGroup: "Claude and GPT models", AvailabilityState: provider.ModelStateUsable},
		{ProviderID: "antigravity-cli", ModelID: "claude-sonnet-5-5-medium", QuotaGroup: "Claude and GPT models", AvailabilityState: provider.ModelStateUsable},
		{ProviderID: "antigravity-cli", ModelID: "announced-only-model", QuotaGroup: "Gemini Models", AvailabilityState: provider.ModelStateAnnounced},
		{ProviderID: "antigravity-cli", ModelID: "removed-old-model", QuotaGroup: "Gemini Models", AvailabilityState: provider.ModelStateRemoved},
	}

	quotas := []provider.QuotaBucketObservation{
		{ProviderID: "antigravity-cli", QuotaGroup: "Gemini Models", Window: "weekly", RemainingPercent: floatPtr(28.2), ResetAt: &resetTime, ObservedAt: now, ValidUntil: &validUntil, Validity: provider.QuotaValidityValid},
		{ProviderID: "antigravity-cli", QuotaGroup: "Claude and GPT models", Window: "weekly", RemainingPercent: floatPtr(0.0), ResetAt: &resetTime, ObservedAt: now, ValidUntil: &validUntil, Validity: provider.QuotaValidityValid},
		{ProviderID: "antigravity-cli", QuotaGroup: "Claude and GPT models", Window: "5h", RemainingPercent: floatPtr(100.0), Disabled: true, ObservedAt: now, ValidUntil: &validUntil, Validity: provider.QuotaValidityValid},
	}

	perf := map[string]provider.ModelEfficiencySummary{
		"antigravity-cli/gemini-4-carbon-high": {
			ProviderID: "antigravity-cli", ModelID: "gemini-4-carbon-high",
			ConfirmedRuns: 6, ApprovedTechnicalRuns: 6, ApprovalRate: 1.0,
			AvgDurationMS: 45000, AvgTotalTokensPerApproved: 12000, AvgAttemptsPerApproved: 1.0,
		},
		"antigravity-cli/gemini-4-hydrogen-low": {
			ProviderID: "antigravity-cli", ModelID: "gemini-4-hydrogen-low",
			ConfirmedRuns: 5, ApprovedTechnicalRuns: 3, ApprovalRate: 0.6,
			AvgDurationMS: 12000, AvgTotalTokensPerApproved: 18000, AvgAttemptsPerApproved: 1.67,
		},
	}

	basePolicy := DefaultSelectionPolicy()
	basePolicy.FinancialMode = provider.FinancialModeSubscription

	// 1. T0 sem seleção de IA
	d0 := SelectModel(SelectionInput{
		Now:            now,
		Classification: ClassifyTask(TaskClassificationInput{TaskKind: task.KindDeterministic}),
		Catalog:        catalog,
		Policy:         basePolicy,
	})
	if d0.NeedsAI || d0.RecommendedModel != "" {
		t.Fatalf("T0 must not select any AI model: %+v", d0)
	}

	// 2. Cotas compartilhadas esgotadas excluem TODOS os modelos do grupo Claude + anunciado/removido excluídos + determinismo
	in := SelectionInput{
		Now:            now,
		Classification: ClassifyTask(TaskClassificationInput{TaskKind: task.KindAgent, Title: "Architecture refactor", RiskLevel: "high", ValidationProfile: "go"}),
		Catalog:        catalog,
		Quotas:         quotas,
		Performance:    perf,
		Policy:         basePolicy,
		AuthLevel:      task.AuthLevelDevLocal,
		MaxAuthLevel:   task.AuthLevelDevLocal,
	}
	d1 := SelectModel(in)
	d2 := SelectModel(in)
	if d1.DecisionHash != d2.DecisionHash || d1.RecommendedModel != "gemini-4-carbon-high" {
		t.Fatalf("expected deterministic selection of gemini-4-carbon-high, got d1=%+v d2=%+v", d1, d2)
	}
	excludedMap := map[string]string{}
	for _, ex := range d1.ExcludedModels {
		excludedMap[ex.ModelID] = strings.Join(ex.Reasons, ",")
	}
	for _, shared := range []string{"claude-opus-5-5-high", "claude-sonnet-5-5-medium"} {
		if !strings.Contains(excludedMap[shared], "quota_group_exhausted") {
			t.Fatalf("expected shared quota exhaustion for %s, got %q", shared, excludedMap[shared])
		}
	}
	if !strings.Contains(excludedMap["announced-only-model"], "announced_only") {
		t.Fatalf("expected announced-only exclusion, got %q", excludedMap["announced-only-model"])
	}
	if !strings.Contains(excludedMap["removed-old-model"], "model_removed") {
		t.Fatalf("expected removed exclusion, got %q", excludedMap["removed-old-model"])
	}

	// 3. Conflito entre sufixo de modelo e esforço
	inConflict := in
	inConflict.Policy.ExplicitEffort = "low"
	inConflict.ExplicitModel = "gemini-4-carbon-high"
	dConf := SelectModel(inConflict)
	if len(dConf.BlockingConditions) == 0 || dConf.RecommendedModel != "" {
		t.Fatalf("expected fail-closed block on model/effort conflict, got %+v", dConf)
	}

	// 4. Modelo explícito indisponível (sem substituição silenciosa!)
	inExp := in
	inExp.ExplicitModel = "claude-opus-5-5-high"
	dExp := SelectModel(inExp)
	if len(dExp.BlockingConditions) == 0 || !strings.Contains(dExp.BlockingConditions[0], "explicit_model_unavailable") {
		t.Fatalf("expected explicit_model_unavailable block, got %+v", dExp)
	}

	// 5. Bloqueio financeiro e ausência de fallback pago
	for _, badMode := range []provider.FinancialAccessMode{
		provider.FinancialModeUnknown,
		provider.FinancialModeAdditionalCredits,
		provider.FinancialModePayAsYouGoAPI,
		provider.FinancialModePaidFallback,
	} {
		inFin := in
		inFin.Policy.FinancialMode = badMode
		dFin := SelectModel(inFin)
		if len(dFin.BlockingConditions) == 0 || dFin.RecommendedModel != "" {
			t.Fatalf("expected financial block for mode %q, got %+v", badMode, dFin)
		}
	}
	inPaidFb := in
	inPaidFb.Policy.AllowPaidFallback = true
	dPaidFb := SelectModel(inPaidFb)
	if len(dPaidFb.BlockingConditions) == 0 || !strings.Contains(strings.Join(dPaidFb.BlockingConditions, ";"), "paid_fallback_forbidden") {
		t.Fatalf("expected paid_fallback_forbidden block, got %+v", dPaidFb)
	}

	// 6. Cota desatualizada (stale)
	staleTime := now.Add(-2 * time.Hour)
	staleExp := now.Add(-1 * time.Hour)
	inStale := in
	inStale.Quotas = []provider.QuotaBucketObservation{
		{ProviderID: "antigravity-cli", QuotaGroup: "Gemini Models", Window: "weekly", RemainingPercent: floatPtr(50), ObservedAt: staleTime, ValidUntil: &staleExp, Validity: provider.QuotaValidityValid},
	}
	dStale := SelectModel(inStale)
	if len(dStale.BlockingConditions) == 0 || dStale.RecommendedModel != "" {
		t.Fatalf("expected block when quota is stale, got %+v", dStale)
	}

	// 7. Reset desconhecido registrado explicitamente nas notas sem inventar horário
	inNoReset := in
	inNoReset.Quotas = []provider.QuotaBucketObservation{
		{ProviderID: "antigravity-cli", QuotaGroup: "Gemini Models", Window: "weekly", RemainingPercent: floatPtr(50), ResetAt: nil, ObservedAt: now, ValidUntil: &validUntil, Validity: provider.QuotaValidityValid},
	}
	dNoReset := SelectModel(inNoReset)
	foundResetUnknown := false
	for _, em := range dNoReset.EligibleModels {
		for _, n := range em.Notes {
			if n == "quota_reset_unknown" {
				foundResetUnknown = true
			}
		}
	}
	if !foundResetUnknown {
		t.Fatalf("expected quota_reset_unknown note when ResetAt is nil, got %+v", dNoReset.EligibleModels)
	}

	// 8. Formato de cota incompatível bloqueia decisões dependentes de cota
	inIncompat := in
	inIncompat.QuotaSnapshotStatus = "incompatible"
	dIncompat := SelectModel(inIncompat)
	if len(dIncompat.BlockingConditions) == 0 || !strings.Contains(dIncompat.BlockingConditions[0], "quota_format_incompatible") {
		t.Fatalf("expected quota_format_incompatible block, got %+v", dIncompat)
	}

	// 9. Dados insuficientes (modelos novos sem histórico confirmado não recebem pontuação inventada)
	inNoHist := in
	inNoHist.Performance = nil
	dNoHist := SelectModel(inNoHist)
	if len(dNoHist.BlockingConditions) == 0 || !strings.Contains(dNoHist.BlockingConditions[0], "insufficient_model_evidence") || !dNoHist.RequiresHumanApproval {
		t.Fatalf("expected insufficient_model_evidence block + human approval, got %+v", dNoHist)
	}

	// 10. Perfil Overnight prioriza qualidade validada/baixo retrabalho aceitando maior duração
	inOvernight := in
	inOvernight.Policy.Profile = ProfileOvernight
	dOver := SelectModel(inOvernight)
	if dOver.RecommendedModel != "gemini-4-carbon-high" {
		t.Fatalf("expected Overnight to pick higher approval / lower rework model despite longer duration, got %+v", dOver)
	}
}
