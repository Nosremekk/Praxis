package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"praxis/internal/provider"
	"praxis/internal/storage"
)

func TestPhase22_OperationalDemoAndCLIIntegration(t *testing.T) {
	base := setIsolatedXDG(t)
	dbPath := filepath.Join(base, "data", "praxis.db")
	supRoot, _ := filepath.Abs(filepath.Join("..", ".."))

	repo := initCLITestRepo(t, map[string][]byte{
		"go.mod":       []byte("module example.com/demo22\n\ngo 1.24\n"),
		"main.go":      []byte("package main\nfunc main() {}\n"),
		"docs/arch.md": []byte("# Architecture\nInitial doc.\n"),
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

	// Fixtures locais no formato real observado de `agy models` e `agy usage --json` (zero inferência!)
	modelsV1Path := filepath.Join(base, "models_v1.txt")
	modelsV2Path := filepath.Join(base, "models_v2.txt")
	quotaPath := filepath.Join(base, "quota.json")

	_ = os.WriteFile(modelsV1Path, []byte(strings.Join([]string{
		"gemini-4-carbon-high           Gemini 4 Carbon (High)",
		"gemini-4-hydrogen-low          Gemini 4 Hydrogen (Low)",
		"gemini-legacy-old              Gemini Legacy (Old)",
		"claude-opus-5-5-high           Claude Opus 5.5 (High)",
	}, "\n")+"\n"), 0o600)

	_ = os.WriteFile(modelsV2Path, []byte(strings.Join([]string{
		"gemini-4-carbon-high           Gemini 4 Carbon (High)",
		"gemini-4-hydrogen-low          Gemini 4 Hydrogen (Low)",
		"gemini-4-neon-high             Gemini 4 Neon (High)",
		"claude-opus-5-5-high           Claude Opus 5.5 (High)",
	}, "\n")+"\n"), 0o600)

	_ = os.WriteFile(quotaPath, []byte(`{
		"status":"SUCCESS",
		"command":{"name":"usage","data":{"groups":[
			{"name":"Gemini Models","description":"Models within this group: Gemini 4 Neon, Gemini 4 Carbon, Gemini 4 Hydrogen, Gemini Legacy","buckets":[
				{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.282,"reset_time":"2026-12-08T11:18:41Z"},
				{"id":"gemini-5h","window":"5h","remaining_fraction":0.300,"reset_time":"2026-12-02T22:34:28Z"}
			]},
			{"name":"Claude and GPT models","description":"Models within this group: Claude Opus 5.5","buckets":[
				{"id":"3p-weekly","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-06T17:42:47Z"},
				{"id":"3p-5h","window":"5h","disabled":true,"remaining_fraction":1}
			]}
		]}}
	}`), 0o600)

	// 1. Descoberta inicial (modelos + cotas)
	ref1 := runCLI("provider", "refresh", "-provider", "antigravity-cli", "-models-file", modelsV1Path, "-quota-file", quotaPath, "-version", "1.5.22", "-json")
	if !strings.Contains(ref1, `"models_count": 4`) || !strings.Contains(ref1, `"quota_buckets": 4`) {
		t.Fatalf("unexpected initial refresh: %s", ref1)
	}

	// 2 & 3. Aparecimento de modelo novo (gemini-4-neon-high) e remoção de antigo (gemini-legacy-old)
	ref2 := runCLI("provider", "refresh", "-provider", "antigravity-cli", "-models-file", modelsV2Path, "-version", "1.5.22", "-json")
	if !strings.Contains(ref2, "gemini-4-neon-high") || !strings.Contains(ref2, "gemini-legacy-old") {
		t.Fatalf("expected added/removed diff in refresh 2: %s", ref2)
	}
	listWithRemoved := runCLI("model", "list", "-include-removed", "-json")
	if !strings.Contains(listWithRemoved, `"availability_state": "removed"`) {
		t.Fatalf("expected removed model preserved in history: %s", listWithRemoved)
	}

	// 8. Seleção com dados insuficientes (antes de haver histórico de desempenho observado)
	recNoData := runCLI("model", "recommend",
		"-title", "Document architecture", "-scope", "docs/arch.md", "-profile", "documentation",
		"-financial-mode", "existing_subscription", "-json")
	if !strings.Contains(recNoData, "insufficient_model_evidence") {
		t.Fatalf("expected insufficient_model_evidence before observed history: %s", recNoData)
	}

	// Registra histórico observado confirmado no SQLite (sem inferência real!)
	store, err := storage.Open(context.Background(), dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		ts := now.Add(time.Duration(i) * time.Second)
		_ = store.RecordModelPerformance(context.Background(), provider.ModelPerformanceRecord{
			TaskID: fmt.Sprintf("hist-carbon-%d", i), ProjectID: "demo", ProviderID: "antigravity-cli",
			RequestedModel: "gemini-4-carbon-high", ObservedModel: "gemini-4-carbon-high", IdentityConfirmed: true,
			TotalTokens: 15000, TokensObserved: true, DurationMS: 40000, TechnicalVerdict: "approved_technical", Attempts: 1, RecordedAt: ts,
		})
		_ = store.RecordModelPerformance(context.Background(), provider.ModelPerformanceRecord{
			TaskID: fmt.Sprintf("hist-hydro-%d", i), ProjectID: "demo", ProviderID: "antigravity-cli",
			RequestedModel: "gemini-4-hydrogen-low", ObservedModel: "gemini-4-hydrogen-low", IdentityConfirmed: true,
			TotalTokens: 12000, TokensObserved: true, DurationMS: 12000, TechnicalVerdict: "approved_technical", Attempts: 1, RecordedAt: ts,
		})
	}
	_ = store.RecordModelPerformance(context.Background(), provider.ModelPerformanceRecord{
		TaskID: "hist-hydro-fail", ProjectID: "demo", ProviderID: "antigravity-cli",
		RequestedModel: "gemini-4-hydrogen-low", ObservedModel: "gemini-4-hydrogen-low", IdentityConfirmed: true,
		TotalTokens: 14000, TokensObserved: true, DurationMS: 15000, TechnicalVerdict: "rejected", Attempts: 2, RecordedAt: now,
	})
	_ = store.Close()

	// 4. Recomendação para documentação (T1, perfil economy)
	recDoc := runCLI("model", "recommend",
		"-title", "Update README", "-scope", "docs/arch.md", "-profile", "documentation",
		"-op-profile", "economy", "-financial-mode", "existing_subscription", "-json")
	if !strings.Contains(recDoc, `"category": "T1"`) || !strings.Contains(recDoc, `"recommended_model":`) {
		t.Fatalf("unexpected T1 recommendation: %s", recDoc)
	}

	// 5. Recomendação para arquitetura complexa (T3, perfil overnight -> escolhe maior taxa de aprovação / menor retrabalho)
	recArch := runCLI("model", "recommend",
		"-title", "Refactor distributed scheduler architecture", "-risk", "high", "-profile", "go",
		"-op-profile", "overnight", "-financial-mode", "existing_subscription", "-json")
	if !strings.Contains(recArch, `"category": "T3"`) || !strings.Contains(recArch, `"recommended_model": "gemini-4-carbon-high"`) {
		t.Fatalf("unexpected T3 overnight recommendation: %s", recArch)
	}

	// 6. Bloqueio por cota esgotada (Claude em 0%)
	recExhausted := runCLI("model", "recommend",
		"-title", "Implement feature", "-profile", "go",
		"-explicit-model", "claude-opus-5-5-high", "-financial-mode", "existing_subscription", "-json")
	if !strings.Contains(recExhausted, "explicit_model_unavailable") || !strings.Contains(recExhausted, "quota_group_exhausted") {
		t.Fatalf("expected quota exhaustion block for claude-opus-5-5-high: %s", recExhausted)
	}

	// 7. Execução determinística sem IA (T0)
	recT0 := runCLI("model", "recommend", "-kind", "deterministic", "-title", "Inventory", "-json")
	if !strings.Contains(recT0, `"category": "T0"`) || !strings.Contains(recT0, `"needs_ai": false`) {
		t.Fatalf("expected T0 without AI: %s", recT0)
	}

	// Verifica comandos adicionais CLI: provider list, model show, model history, quota status
	if out := runCLI("provider", "list", "-json"); !strings.Contains(out, "antigravity-cli") {
		t.Fatalf("provider list missing antigravity-cli: %s", out)
	}
	if out := runCLI("model", "show", "-provider", "antigravity-cli", "-id", "gemini-4-carbon-high", "-json"); !strings.Contains(out, `"confirmed_runs": 3`) {
		t.Fatalf("model show unexpected: %s", out)
	}
	if out := runCLI("model", "history", "-model", "gemini-4-carbon-high", "-json"); !strings.Contains(out, "hist-carbon") {
		t.Fatalf("model history unexpected: %s", out)
	}
	if out := runCLI("quota", "status", "-provider", "antigravity-cli", "-json"); !strings.Contains(out, "Gemini Models") {
		t.Fatalf("quota status unexpected: %s", out)
	}

	// Integração na fila: entrega verificável do ContextBundle + seleção + ExecutionFingerprint
	runCLI("project", "add", "-id", "p22", "-name", "Demo22", "-path", repo, "-git",
		"-profile", "documentation", "-max-auth", "2", "-scopes", "docs/,main.go,go.mod", "-provider", "antigravity-cli")
	runCLI("task", "add", "-id", "t22-doc", "-project", "p22", "-kind", "agent",
		"-title", "Document architecture", "-prompt", "Write docs/arch.md",
		"-auth", "2", "-scope", "docs/arch.md", "-profile", "documentation")

	qOut := runCLI("queue", "run", "-once", "-simulated-agent", "-supervisor-root", supRoot, "-json")
	var rep QueueRunReport
	if err := json.Unmarshal([]byte(qOut), &rep); err != nil {
		t.Fatalf("unmarshal QueueRunReport: %v\n%s", err, qOut)
	}
	if len(rep.Processed) != 1 {
		t.Fatalf("expected 1 processed task, got %+v", rep)
	}
	it := rep.Processed[0]
	if !it.ContextDelivered || it.ContextBundleHash == "" || it.SelectionDecisionHash == "" || it.ExecutionFingerprint == "" {
		t.Fatalf("expected verifiable context delivery, selection hash, and execution fingerprint, got: %+v", it)
	}
	if it.SelectedModel == "" {
		t.Fatalf("expected deterministic model selection in queue, got: %+v", it)
	}
}
