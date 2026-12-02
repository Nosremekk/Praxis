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
	"praxis/internal/storage"
)

func TestPhase23_OperationalDemoAndEndToEndPlanExecution(t *testing.T) {
	base := setIsolatedXDG(t)
	dbPath := filepath.Join(base, "data", "praxis.db")
	supRoot, _ := filepath.Abs(filepath.Join("..", ".."))

	repo := initCLITestRepo(t, map[string][]byte{
		"go.mod":       []byte("module example.com/perf23\n\ngo 1.24\n"),
		"main.go":      []byte("package main\nfunc main() {}\n"),
		"docs/perf.md": []byte("# Performance Notes\nBaseline notes.\n"),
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

	// Prepara catálogo simulado + cotas + histórico observado (zero inferência real!)
	modelsFile := filepath.Join(base, "models.txt")
	quotaFile := filepath.Join(base, "quota.json")
	_ = os.WriteFile(modelsFile, []byte("gemini-4-carbon-high  Gemini 4 Carbon (High)\nclaude-opus-5-5-high  Claude Opus 5.5 (High)\n"), 0o600)
	_ = os.WriteFile(quotaFile, []byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
		{"name":"Gemini Models","description":"Models within this group: Gemini 4 Carbon","buckets":[{"id":"g-w","window":"weekly","remaining_fraction":0.30,"reset_time":"2026-12-08T11:18:41Z"}]},
		{"name":"Claude and GPT models","description":"Models within this group: Claude Opus 5.5","buckets":[{"id":"c-w","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-06T17:42:47Z"}]}
	]}}}`), 0o600)

	runCLI("provider", "refresh", "-provider", "antigravity-cli", "-models-file", modelsFile, "-quota-file", quotaFile, "-version", "1.5.22")

	store, err := storage.Open(context.Background(), dbPath, storage.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = store.RecordModelPerformance(context.Background(), provider.ModelPerformanceRecord{
		TaskID: "seed-1", ProjectID: "perf23", ProviderID: "antigravity-cli",
		RequestedModel: "gemini-4-carbon-high", ObservedModel: "gemini-4-carbon-high", IdentityConfirmed: true,
		TotalTokens: 15000, TokensObserved: true, DurationMS: 30000, TechnicalVerdict: "approved_technical", Attempts: 1, RecordedAt: time.Now().UTC(),
	})
	_ = store.Close()

	// Cadastra projeto descartável (perfil documentation para validar ciclo simulado completo de ponta a ponta sem alterar main)
	runCLI("project", "add",
		"-id", "perf23",
		"-name", "Perf Demo 23",
		"-path", repo,
		"-git",
		"-profile", "documentation",
		"-max-auth", "2",
		"-scopes", "docs/perf.md,main.go,go.mod",
		"-tools", "git.repo.inventory,doc.references,go.symbols,git.diff.summary",
		"-provider", "antigravity-cli",
	)

	// 1–7. Criação do plano a partir de objetivo de alto nível (sem escrever prompt manual!)
	objective := "Investigar problemas de desempenho, implementar melhorias justificadas por medições e validar ausência de regressões."
	createOut := runCLI("plan", "create",
		"-id", "plan-perf-demo",
		"-project", "perf23",
		"-objective", objective,
		"-scope", "docs/perf.md",
		"-op-profile", "overnight",
		"-financial-mode", "existing_subscription",
		"-json",
	)
	if !strings.Contains(createOut, `"template_id": "performance_investigation"`) ||
		!strings.Contains(createOut, `"requested_model": "gemini-4-carbon-high"`) ||
		!strings.Contains(createOut, "[TRUSTED_SUPERVISOR_INSTRUCTIONS]") {
		t.Fatalf("unexpected plan create output:\n%s", createOut)
	}

	// Visualizar, listar e validar o plano
	if showOut := runCLI("plan", "show", "-id", "plan-perf-demo", "-json"); !strings.Contains(showOut, "st-4-diff-check") {
		t.Fatalf("plan show missing subtasks: %s", showOut)
	}
	if listOut := runCLI("plan", "list", "-project", "perf23", "-json"); !strings.Contains(listOut, "plan-perf-demo") {
		t.Fatalf("plan list missing plan: %s", listOut)
	}
	if valOut := runCLI("plan", "validate", "-id", "plan-perf-demo", "-json"); !strings.Contains(valOut, `"valid": true`) {
		t.Fatalf("plan validate failed: %s", valOut)
	}

	// 8. Aprovação do plano (com aviso explícito de que não autoriza inferência/finanças/promoção)
	appOut := runCLI("plan", "approve", "-id", "plan-perf-demo", "-approved-by", "vini", "-json")
	if !strings.Contains(appOut, "does NOT grant financial authorization") {
		t.Fatalf("missing explicit approval scope notice: %s", appOut)
	}

	// 9. Materialização transacional e idempotente na fila
	enq1 := runCLI("plan", "enqueue", "-id", "plan-perf-demo", "-json")
	if !strings.Contains(enq1, `"already_enqueued": false`) {
		t.Fatalf("expected initial enqueue: %s", enq1)
	}
	enq2 := runCLI("plan", "enqueue", "-id", "plan-perf-demo", "-json")
	if !strings.Contains(enq2, `"already_enqueued": true`) {
		t.Fatalf("expected idempotent replay on second enqueue: %s", enq2)
	}

	// 10–11. Execução na fila (determinísticas T0 + simulada T3 com validação independente -> awaiting_approval;
	// etapa dependente st-4-diff-check bloqueada fail-closed até integração humana do candidato intermediário!)
	qOut := runCLI("queue", "run", "-simulated-agent", "-supervisor-root", supRoot, "-json")
	var rep QueueRunReport
	if err := json.Unmarshal([]byte(qOut), &rep); err != nil {
		t.Fatalf("unmarshal QueueRunReport: %v\n%s", err, qOut)
	}
	if len(rep.Processed) != 3 {
		t.Fatalf("expected 3 executed tasks (2 deterministic + 1 simulated AI; 4th blocked awaiting integration), got %d: %+v", len(rep.Processed), rep.Processed)
	}

	// 12. Relatório consolidado do plano
	statusOut := runCLI("plan", "status", "-id", "plan-perf-demo", "-json")
	if !strings.Contains(statusOut, `"awaiting_approval": 1`) || !strings.Contains(statusOut, `"blocked": 1`) || !strings.Contains(statusOut, `"succeeded": 2`) {
		t.Fatalf("unexpected consolidated plan status (expected 2 succeeded, 1 awaiting_approval, 1 blocked): %s", statusOut)
	}

	// Verifica ausência de promoção automática: main continua intacta no baseline original!
	origDoc, _ := os.ReadFile(filepath.Join(repo, "docs/perf.md"))
	if !strings.Contains(string(origDoc), "Baseline notes.") {
		t.Fatalf("main repository must not be modified without human promotion!")
	}

	// Teste adicional: baseline incorreta (HEAD mudou) bloqueia subtarefa com baseline_mismatch!
	runCLI("plan", "create", "-id", "plan-base-check", "-project", "perf23", "-objective", "Inventário do projeto", "-template", "project_inventory")
	runCLI("plan", "approve", "-id", "plan-base-check", "-approved-by", "vini")
	runCLI("plan", "enqueue", "-id", "plan-base-check")

	// Altera HEAD do repositório após materialização
	_ = os.WriteFile(filepath.Join(repo, "docs/extra.md"), []byte("# Extra\n"), 0o644)
	cmdAdd := exec.Command("git", "-C", repo, "add", "docs/extra.md")
	_, _ = cmdAdd.CombinedOutput()
	cmdCommit := exec.Command("git", "-C", repo, "commit", "-m", "advance head")
	cmdCommit.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@t")
	_, _ = cmdCommit.CombinedOutput()

	qBaseOut := runCLI("queue", "run", "-once", "-json")
	if !strings.Contains(qBaseOut, "baseline_mismatch") {
		t.Fatalf("expected baseline_mismatch fail-closed block when HEAD changed, got: %s", qBaseOut)
	}

	// Cancelamento de plano
	cancelOut := runCLI("plan", "cancel", "-id", "plan-base-check", "-reason", "baseline drifted", "-json")
	if !strings.Contains(cancelOut, `"state": "canceled"`) {
		t.Fatalf("expected canceled state: %s", cancelOut)
	}
}
