package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/provider"
	"praxis/internal/scheduler"
	"praxis/internal/storage"
)

func TestPhase24_OvernightOperationalDemoEndToEnd(t *testing.T) {
	base := setIsolatedXDG(t)
	dbPath := filepath.Join(base, "data", "praxis.db")
	supRoot, _ := filepath.Abs(filepath.Join("..", ".."))

	repo := initCLITestRepo(t, map[string][]byte{
		"go.mod":       []byte("module example.com/overnight24\n\ngo 1.24\n"),
		"main.go":      []byte("package main\nfunc main() {}\n"),
		"docs/perf.md": []byte("# Performance Notes\nBaseline.\n"),
	})

	runCLI := func(args ...string) string {
		t.Helper()
		var out, errBuf bytes.Buffer
		code := Run(args, &out, &errBuf, os.Getenv)
		if code != ExitOK {
			t.Fatalf("praxis %v failed (%d):\nstdout: %s\nstderr: %s", args, code, out.String(), errBuf.String())
		}
		return out.String()
	}

	// Configura o agendador com exatamente o JSON proposto pelo proprietário!
	schedCfgPath := filepath.Join(base, "schedule.json")
	_ = os.WriteFile(schedCfgPath, []byte(`{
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
	}`), 0o600)
	runCLI("schedule", "configure", "-config-file", schedCfgPath)

	// 1. Cadastro de projeto descartável (N4 para exercitar política de concessão)
	runCLI("project", "add",
		"-id", "night-proj", "-name", "Overnight Demo", "-path", repo, "-git",
		"-profile", "documentation", "-max-auth", "4",
		"-scopes", "docs/perf.md,main.go,go.mod",
		"-tools", "git.repo.inventory,doc.references,go.symbols,git.diff.summary",
		"-provider", "antigravity-cli",
	)

	// 2. Cadastro de concessão limitada
	grantOut := runCLI("grant", "create",
		"-id", "grant-night-01", "-project", "night-proj", "-authorized-by", "vini",
		"-max-auth", "4", "-scopes", "docs/perf.md", "-providers", "antigravity-cli",
		"-expires-in", "12h", "-max-ai-calls", "10", "-max-tasks", "20", "-max-duration", "8h",
		"-financial-mode", "existing_subscription",
		"-promotion-policy", "explicitly_authorized_auto_integration",
		"-contractual-confirmed",
		"-json",
	)
	if !strings.Contains(grantOut, `"grant_hash":`) {
		t.Fatalf("expected grant_hash in grant create: %s", grantOut)
	}
	if showG := runCLI("grant", "show", "-id", "grant-night-01", "-json"); !strings.Contains(showG, "grant-night-01") {
		t.Fatalf("grant show failed: %s", showG)
	}

	// Popula catálogo + cota saudável inicial (28% > 10%) + histórico observado simulado
	modelsFile := filepath.Join(base, "models.txt")
	quotaOkFile := filepath.Join(base, "quota_ok.json")
	quotaLowFile := filepath.Join(base, "quota_low.json")
	quotaFreshFile := filepath.Join(base, "quota_fresh.json")
	_ = os.WriteFile(modelsFile, []byte("gemini-4-carbon-high  Gemini 4 Carbon (High)\n"), 0o600)
	_ = os.WriteFile(quotaOkFile, []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Carbon","buckets":[{"id":"g-w","window":"weekly","remaining_fraction":0.28,"reset_time":"2026-12-08T11:18:41Z"}]}]}}}`), 0o600)
	_ = os.WriteFile(quotaLowFile, []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Carbon","buckets":[{"id":"g-w","window":"weekly","remaining_fraction":0.05,"reset_time":"2026-12-08T11:18:41Z"}]}]}}}`), 0o600)
	_ = os.WriteFile(quotaFreshFile, []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Carbon","buckets":[{"id":"g-w","window":"weekly","remaining_fraction":0.85,"reset_time":"2026-12-15T11:18:41Z"}]}]}}}`), 0o600)

	runCLI("provider", "refresh", "-provider", "antigravity-cli", "-models-file", modelsFile, "-quota-file", quotaOkFile, "-version", "1.5.22")
	store, _ := storage.Open(context.Background(), dbPath, storage.Options{})
	_ = store.RecordModelPerformance(context.Background(), provider.ModelPerformanceRecord{
		TaskID: "seed-night", ProjectID: "night-proj", ProviderID: "antigravity-cli",
		RequestedModel: "gemini-4-carbon-high", ObservedModel: "gemini-4-carbon-high", IdentityConfirmed: true,
		TotalTokens: 14000, TokensObserved: true, DurationMS: 25000, TechnicalVerdict: "approved_technical", Attempts: 1, RecordedAt: time.Now().UTC(),
	})
	_ = store.Close()

	// 3–5. Objetivo de alto nível -> planejamento automático -> aprovação -> materialização na fila
	runCLI("plan", "create",
		"-id", "plan-night-01", "-project", "night-proj",
		"-objective", "Investigar problemas de desempenho, implementar melhorias justificadas por medições e validar ausência de regressões.",
		"-scope", "docs/perf.md", "-op-profile", "overnight", "-financial-mode", "existing_subscription",
	)
	runCLI("plan", "approve", "-id", "plan-night-01", "-approved-by", "vini")
	runCLI("plan", "enqueue", "-id", "plan-night-01")

	// Dry-run dentro da janela noturna (23:30 America/Sao_Paulo = 02:30Z)
	nightNow := "2026-12-03T02:30:00Z"
	dryOut := runCLI("schedule", "run", "-dry-run", "-now", nightNow, "-grant", "grant-night-01", "-simulated-agent", "-json")
	if !strings.Contains(dryOut, `"allowed": true`) {
		t.Fatalf("expected schedule window allowed at 23:30 SP: %s", dryOut)
	}

	// 6–8. Execução de ferramentas determinísticas + agente simulado + validação independente
	qOut := runCLI("schedule", "run", "-now", nightNow, "-grant", "grant-night-01", "-simulated-agent", "-supervisor-root", supRoot, "-json")
	var rep QueueRunReport
	if err := json.Unmarshal([]byte(qOut), &rep); err != nil {
		t.Fatalf("unmarshal schedule run: %v\n%s", err, qOut)
	}
	if len(rep.Processed) != 3 {
		t.Fatalf("expected 3 tasks executed (2 deterministic + 1 simulated AI; 4th awaiting integration), got %d", len(rep.Processed))
	}

	// 9–10. Simulação SEPARADA de integração local autorizada -> avança linhagem e libera st-4-diff-check!
	origHeadBytes, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	origHead := strings.TrimSpace(string(origHeadBytes))
	_ = os.WriteFile(filepath.Join(repo, "docs/perf.md"), []byte("# Performance Notes\nSimulated authorized integration.\n"), 0o644)
	_, _ = exec.Command("git", "-C", repo, "add", "docs/perf.md").CombinedOutput()
	cCmd := exec.Command("git", "-C", repo, "commit", "-m", "chore(demo): simulated local integration")
	cCmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@t")
	_, _ = cCmd.CombinedOutput()
	newHeadBytes, _ := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	newHead := strings.TrimSpace(string(newHeadBytes))

	store, _ = storage.Open(context.Background(), dbPath, storage.Options{})
	unblocked, err := store.AdvancePlanBaselineAfterIntegration(context.Background(), "plan-night-01", "plan-night-01--st-3-optimize", origHead, newHead, "simulated_operational_grant:grant-night-01", time.Now().UTC())
	if err != nil || len(unblocked) != 1 {
		t.Fatalf("expected st-4-diff-check unblocked after authorized integration, got %v err=%v", unblocked, err)
	}
	_ = store.Close()

	// 11. Pausa por cota (5% < reserva mínima de 10%) -> dry-run bloqueia nova tarefa de agente!
	runCLI("provider", "refresh", "-provider", "antigravity-cli", "-quota-file", quotaLowFile, "-version", "1.5.22")
	runCLI("schedule", "pause", "-reason", "quota_below_reserve")
	if stPaused := runCLI("schedule", "status", "-now", nightNow, "-json"); !strings.Contains(stPaused, `"allowed": false`) {
		t.Fatalf("expected paused schedule blocked: %s", stPaused)
	}

	// 12–13. Reinicialização do supervisor + retomada após observação de cota renovada (85%) -> executa st-4-diff-check!
	runCLI("provider", "refresh", "-provider", "antigravity-cli", "-quota-file", quotaFreshFile, "-version", "1.5.22")
	runCLI("schedule", "resume")
	qResume := runCLI("schedule", "run", "-now", nightNow, "-grant", "grant-night-01", "-simulated-agent", "-supervisor-root", supRoot, "-json")
	if !strings.Contains(qResume, "plan-night-01--st-4-diff-check") || !strings.Contains(qResume, `"final_state": "succeeded"`) {
		t.Fatalf("expected st-4-diff-check to succeed after resume and lineage update: %s", qResume)
	}

	// 14. Encerramento da janela (07:30 America/Sao_Paulo = 10:30Z) -> bloqueia novas execuções
	morningNow := "2026-12-03T10:30:00Z"
	endOut := runCLI("schedule", "run", "-dry-run", "-now", morningNow, "-json")
	if !strings.Contains(endOut, `"allowed": false`) || !strings.Contains(endOut, "outside operational window") {
		t.Fatalf("expected outside operational window at 07:30 SP: %s", endOut)
	}

	// 15. Relatório matinal consolidado (Markdown + JSON + show)
	repJSON := runCLI("report", "daily", "-window", "2026-12-02_23:00-07:00", "-format", "json")
	var daily scheduler.DailyReport
	if err := json.Unmarshal([]byte(repJSON), &daily); err != nil {
		t.Fatalf("unmarshal daily report: %v\n%s", err, repJSON)
	}
	if daily.TasksPlanned != 4 || daily.TasksExecuted != 4 || daily.DeterministicTasks != 3 || len(daily.IntegratedCommits) != 1 {
		t.Fatalf("unexpected overnight daily report summary: %+v", daily)
	}
	repMD := runCLI("report", "show", "-id", daily.ReportID, "-format", "markdown")
	if !strings.Contains(repMD, "# Praxis — Relatório Operacional") {
		t.Fatalf("unexpected markdown report: %s", repMD)
	}

	// Revogação de concessão
	revOut := runCLI("grant", "revoke", "-id", "grant-night-01", "-reason", "end of demo", "-json")
	if !strings.Contains(revOut, `"revoked": true`) {
		t.Fatalf("expected revoked grant: %s", revOut)
	}
}
