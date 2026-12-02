package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"praxis/internal/provider"
)

func TestSQLiteV4_CatalogSnapshotsQuotaAndPerformancePersistence(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "praxis.db")

	store, err := Open(ctx, dbPath, Options{InstanceID: "test-v4-1"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if ver, err := store.SchemaVersion(ctx); err != nil || ver < 4 {
		t.Fatalf("expected schema version >= 4, got ver=%d err=%v", ver, err)
	}

	t1 := time.Date(2026, 12, 2, 18, 0, 0, 0, time.UTC)
	rawModelsV1 := "\r⠋ Fetching available models...\rgemini-4-carbon-high  Gemini 4 Carbon (High)\ngemini-4-old-low  Gemini 4 Old (Low)\nclaude-opus-5-5-high  Claude Opus 5.5 (High)\n"
	snap1 := provider.ParseAntigravityModelsDiscovery("antigravity-cli", "1.5.22", rawModelsV1, t1)
	if snap1.ParseStatus != "ok" || len(snap1.Models) != 3 {
		t.Fatalf("unexpected snap1: %+v", snap1)
	}
	diff1, err := store.ApplyModelDiscoverySnapshot(ctx, snap1)
	if err != nil || len(diff1.Added) != 3 {
		t.Fatalf("ApplyModelDiscoverySnapshot v1: diff=%+v err=%v", diff1, err)
	}

	// Observação de cotas vincula quota_group automaticamente a partir de MemberHints
	rawUsage := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Carbon, Gemini 4 Old","buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.28,"reset_time":"2026-12-08T11:18:41Z"}]},{"name":"Claude and GPT models","description":"Models within this group: Claude Opus 5.5","buckets":[{"id":"3p-weekly","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-06T17:42:47Z"}]}]}}}`
	qSnap := provider.ParseAntigravityUsageJSON("antigravity-cli", "1.5.22", rawUsage, t1, 15*time.Minute)
	if qSnap.ParseStatus != "ok" || len(qSnap.Buckets) != 2 {
		t.Fatalf("unexpected qSnap: %+v", qSnap)
	}
	if err := store.SaveQuotaSnapshot(ctx, qSnap); err != nil {
		t.Fatalf("SaveQuotaSnapshot: %v", err)
	}

	// Snapshot 2: modelo antigo removido, modelo novo adicionado, display modificado
	t2 := t1.Add(1 * time.Minute)
	rawModelsV2 := "gemini-4-carbon-high  Gemini 4 Carbon (High v2)\ngemini-4-neon-high  Gemini 4 Neon (High)\nclaude-opus-5-5-high  Claude Opus 5.5 (High)\n"
	snap2 := provider.ParseAntigravityModelsDiscovery("antigravity-cli", "1.5.23", rawModelsV2, t2)
	diff2, err := store.ApplyModelDiscoverySnapshot(ctx, snap2)
	if err != nil {
		t.Fatalf("ApplyModelDiscoverySnapshot v2: %v", err)
	}
	if len(diff2.Added) != 1 || diff2.Added[0] != "gemini-4-neon-high" {
		t.Fatalf("expected added gemini-4-neon-high, got %+v", diff2.Added)
	}
	if len(diff2.Removed) != 1 || diff2.Removed[0] != "gemini-4-old-low" {
		t.Fatalf("expected removed gemini-4-old-low, got %+v", diff2.Removed)
	}
	if len(diff2.Modified) != 1 || diff2.Modified[0] != "gemini-4-carbon-high" {
		t.Fatalf("expected modified gemini-4-carbon-high, got %+v", diff2.Modified)
	}

	// Saída inválida / formato desconhecido preserva catálogo sem corromper
	badSnap := provider.ParseAntigravityUsageJSON("antigravity-cli", "1.5.23", `{invalid-json`, t2, 15*time.Minute)
	if badSnap.ParseStatus != "incompatible" {
		t.Fatalf("expected incompatible status for invalid json, got %+v", badSnap)
	}
	if err := store.SaveQuotaSnapshot(ctx, badSnap); err != nil {
		t.Fatalf("SaveQuotaSnapshot bad: %v", err)
	}

	// Desempenho: modelo solicitado != observado ou unknown NÃO conta como identidade confirmada
	_ = store.RecordModelPerformance(ctx, provider.ModelPerformanceRecord{
		TaskID: "t-unconf", ProjectID: "p1", ProviderID: "antigravity-cli",
		RequestedModel: "gemini-4-carbon-high", ObservedModel: "unknown", IdentityConfirmed: true, // deve ser forçado para false!
		TotalTokens: 10000, TokensObserved: true, TechnicalVerdict: "approved_technical", Attempts: 1, RecordedAt: t1,
	})
	_ = store.RecordModelPerformance(ctx, provider.ModelPerformanceRecord{
		TaskID: "t-conf", ProjectID: "p1", ProviderID: "antigravity-cli",
		RequestedModel: "gemini-4-carbon-high", ObservedModel: "gemini-4-carbon-high", IdentityConfirmed: true,
		TotalTokens: 20000, TokensObserved: true, DurationMS: 30000, TechnicalVerdict: "approved_technical", Attempts: 1, RecordedAt: t2,
	})

	// Reinicialização do banco: verifica persistência durável
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := Open(ctx, dbPath, Options{InstanceID: "test-v4-2"})
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer reopened.Close()

	// Modelo removido continua preservado no histórico
	oldM, ok, err := reopened.GetModel(ctx, "antigravity-cli", "gemini-4-old-low")
	if err != nil || !ok || oldM.AvailabilityState != provider.ModelStateRemoved || oldM.RemovedAt == nil {
		t.Fatalf("expected preserved removed model history, got %+v ok=%v err=%v", oldM, ok, err)
	}
	// Quota group preservado após reinício
	carbon, ok, _ := reopened.GetModel(ctx, "antigravity-cli", "gemini-4-carbon-high")
	if !ok || carbon.QuotaGroup != "Gemini Models" {
		t.Fatalf("expected quota_group Gemini Models persisted, got %+v", carbon)
	}
	// Eficiência contabiliza apenas identidade confirmada
	eff, err := reopened.SummarizeModelEfficiency(ctx, "antigravity-cli", "gemini-4-carbon-high")
	if err != nil || eff.ConfirmedRuns != 1 || eff.UnconfirmedIdentityRunCount != 1 || eff.AvgTotalTokensPerApproved != 20000 {
		t.Fatalf("unexpected efficiency summary: %+v err=%v", eff, err)
	}
}
