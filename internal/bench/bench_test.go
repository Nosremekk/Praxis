package bench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"praxis/internal/engine"
	"praxis/internal/provider"
	"praxis/internal/storage"
	"praxis/internal/task"
	"praxis/internal/tools"
	"praxis/internal/validator"
)

func BenchmarkSQLiteCreateAndClaim(b *testing.B) {
	ctx := context.Background()
	dbPath := filepath.Join(b.TempDir(), "bench.db")
	st, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "bench"})
	if err != nil {
		b.Fatalf("open sqlite: %v", err)
	}
	defer st.Close()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("t-%d", i)
		err := st.Create(ctx, task.Task{
			ID:          id,
			ProjectID:   "bench",
			Title:       "Bench task",
			Objective:   "Measure sqlite latency",
			Kind:        task.KindDeterministic,
			AuthLevel:   task.AuthLevelObserve,
			State:       task.StateReady,
			MaxAttempts: 1,
			Timeout:     5 * time.Second,
			ToolID:      "exec.measure",
		})
		if err != nil {
			b.Fatalf("create: %v", err)
		}
		if _, err := st.ClaimForExecution(ctx, id, time.Now().UTC()); err != nil {
			b.Fatalf("claim: %v", err)
		}
	}
}

func BenchmarkHybridQueueSinglePass(b *testing.B) {
	ctx := context.Background()
	dir := b.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("bench\n"), 0o600); err != nil {
		b.Fatalf("write: %v", err)
	}
	reg := tools.NewDefaultRegistry()
	sim := provider.NewSimulatedProvider(provider.SimulatedConfig{Scenario: provider.ScenarioSuccess})

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		st := task.NewMemoryStore()
		_ = st.Create(ctx, task.Task{
			ID: "d1", ProjectID: "p", Title: "Hash", Objective: "Hash",
			Kind: task.KindDeterministic, AuthLevel: task.AuthLevelObserve,
			State: task.StateReady, MaxAttempts: 1, Timeout: 5 * time.Second,
			ToolID: "hash.sha256", ToolInput: map[string]any{"path": "f.txt"},
		})
		_ = st.Create(ctx, task.Task{
			ID: "a1", ProjectID: "p", Title: "Sim", Objective: "Sim",
			Kind: task.KindAgent, AuthLevel: task.AuthLevelPlan,
			Dependencies: []string{"d1"}, State: task.StatePending,
			MaxAttempts: 1, Timeout: 5 * time.Second,
			AgentRequest: &provider.ExecutionRequest{TaskID: "a1", Prompt: "bench"},
		})
		eng, _ := engine.New(engine.Config{
			Store: st, Tools: reg, Provider: sim, WorkDir: dir, MaxAuthLevel: task.AuthLevelDevLocal,
		})
		if err := eng.RunAll(ctx); err != nil {
			b.Fatalf("RunAll: %v", err)
		}
	}
}

func BenchmarkValidatorInspectGoTestsAST(b *testing.B) {
	dir := b.TempDir()
	src := "package sample\nimport \"testing\"\nfunc TestOne(t *testing.T){ if 1!=1 { t.Fatal(\"x\") } }\nfunc TestTwo(t *testing.T){ if 2!=2 { t.Error(\"y\") } }\n"
	for i := 0; i < 5; i++ {
		name := filepath.Join(dir, fmt.Sprintf("f%d_test.go", i))
		if err := os.WriteFile(name, []byte(src), 0o600); err != nil {
			b.Fatalf("write: %v", err)
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		syms, err := validator.InspectGoTestsAST(dir)
		if err != nil || len(syms) != 10 {
			b.Fatalf("unexpected AST result: len=%d err=%v", len(syms), err)
		}
	}
}

func BenchmarkGoTestStreamParser(b *testing.B) {
	for _, events := range []int{100, 1000, 10000} {
		events := events
		b.Run(fmt.Sprintf("events_%d", events), func(b *testing.B) {
			var payload []byte
			payload = append(payload, `{"Action":"start","Package":"pkg/bench"}`+"\n"...)
			for i := 0; i < events; i++ {
				line := fmt.Sprintf(`{"Action":"output","Package":"pkg/bench","Test":"Test_%d","Output":"=== RUN Test_%d\n"}`+"\n", i%50, i%50)
				payload = append(payload, line...)
			}
			for i := 0; i < 50; i++ {
				payload = append(payload, fmt.Sprintf(`{"Action":"run","Package":"pkg/bench","Test":"Test_%d"}`+"\n", i)...)
				payload = append(payload, fmt.Sprintf(`{"Action":"pass","Package":"pkg/bench","Test":"Test_%d"}`+"\n", i)...)
			}
			payload = append(payload, `{"Action":"pass","Package":"pkg/bench"}`+"\n"...)

			b.SetBytes(int64(len(payload)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				p := validator.NewGoTestStreamParser(0)
				_, _ = p.Write(payload)
				res := p.Finish()
				if !res.StreamComplete || len(res.PassedNames) != 50 {
					b.Fatalf("unexpected stream parse result: %+v", res)
				}
			}
		})
	}
}
