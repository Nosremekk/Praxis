package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/authz"
	"praxis/internal/isolation"
	"praxis/internal/project"
	"praxis/internal/storage"
	"praxis/internal/task"
	"praxis/internal/tools"
	"praxis/internal/workspace"
)

func runProject(args []string, dbPath string, stdout, stderr io.Writer, _ *slog.Logger) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		writeProjectTopicHelp(stdout)
		return ExitOK
	}

	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "add":
		fs := flag.NewFlagSet("praxis project add", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id       string
			name     string
			rootPath string
			maxAuth  int
			toolCSV  string
			gitRepo  bool
		)
		fs.StringVar(&id, "id", "", "identificador único do projeto")
		fs.StringVar(&name, "name", "", "nome do projeto")
		fs.StringVar(&rootPath, "path", "", "caminho do diretório autorizado")
		fs.IntVar(&maxAuth, "max-auth", int(task.AuthLevelObserve), "nível máximo de autorização (0..2)")
		fs.StringVar(&toolCSV, "tools", "hash.sha256,git.inspect,exec.measure", "ferramentas permitidas separadas por vírgula")
		fs.BoolVar(&gitRepo, "git", false, "indica que o projeto é um repositório Git")

		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis project add: %v\n", err)
			return ExitUsage
		}

		var allowedTools []string
		for _, item := range strings.Split(toolCSV, ",") {
			if t := strings.TrimSpace(item); t != "" {
				allowedTools = append(allowedTools, t)
			}
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis project add: %v\n", err)
			return ExitError
		}
		defer store.Close()

		proj := project.Project{
			ID:           id,
			Name:         name,
			RootPath:     rootPath,
			Active:       true,
			MaxAuthLevel: task.AuthLevel(maxAuth),
			AllowedTools: allowedTools,
			GitRepo:      gitRepo,
		}
		if err := store.CreateProject(ctx, proj); err != nil {
			fmt.Fprintf(stderr, "praxis project add: %v\n", err)
			return ExitUsage
		}
		fmt.Fprintf(stdout, "Projeto cadastrado: id=%s path=%s max_auth=N%d\n", proj.ID, proj.RootPath, proj.MaxAuthLevel)
		return ExitOK

	case "list":
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis project list: %v\n", err)
			return ExitError
		}
		defer store.Close()

		projects, err := store.ListProjects(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "praxis project list: %v\n", err)
			return ExitError
		}
		if len(projects) == 0 {
			fmt.Fprintln(stdout, "Nenhum projeto cadastrado.")
			return ExitOK
		}
		for _, p := range projects {
			fmt.Fprintf(stdout, "  %s | %s | active=%v | max_auth=N%d | git=%v | tools=%v\n",
				p.ID, p.Name, p.Active, p.MaxAuthLevel, p.GitRepo, p.AllowedTools)
		}
		return ExitOK

	default:
		fmt.Fprintf(stderr, "praxis project: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}

func runTask(args []string, dbPath string, stdout, stderr io.Writer, _ *slog.Logger) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		writeTaskTopicHelp(stdout)
		return ExitOK
	}

	sub := args[0]
	rest := args[1:]
	ctx := context.Background()

	switch sub {
	case "create":
		fs := flag.NewFlagSet("praxis task create", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id        string
			projectID string
			title     string
			objective string
			toolID    string
			inputJSON string
			authLvl   int
			depsCSV   string
		)
		fs.StringVar(&id, "id", "", "identificador único da tarefa")
		fs.StringVar(&projectID, "project", "", "identificador do projeto")
		fs.StringVar(&title, "title", "", "título da tarefa")
		fs.StringVar(&objective, "objective", "", "objetivo da tarefa (padrão: título)")
		fs.StringVar(&toolID, "tool", "", "ferramenta determinística registrada")
		fs.StringVar(&inputJSON, "input", "", "parâmetros JSON opcionais da ferramenta")
		fs.IntVar(&authLvl, "auth", int(task.AuthLevelObserve), "nível de autorização solicitado (0..2)")
		fs.StringVar(&depsCSV, "deps", "", "dependências separadas por vírgula")

		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis task create: %v\n", err)
			return ExitUsage
		}
		if strings.TrimSpace(objective) == "" {
			objective = title
		}

		var toolInput map[string]any
		if strings.TrimSpace(inputJSON) != "" {
			if err := json.Unmarshal([]byte(inputJSON), &toolInput); err != nil {
				fmt.Fprintf(stderr, "praxis task create: invalid -input json: %v\n", err)
				return ExitUsage
			}
		}

		var deps []string
		for _, d := range strings.Split(depsCSV, ",") {
			if s := strings.TrimSpace(d); s != "" {
				deps = append(deps, s)
			}
		}
		initialState := task.StateReady
		if len(deps) > 0 {
			initialState = task.StatePending
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis task create: %v\n", err)
			return ExitError
		}
		defer store.Close()

		if _, err := store.GetProject(ctx, projectID); err != nil {
			fmt.Fprintf(stderr, "praxis task create: %v\n", err)
			return ExitUsage
		}

		t := task.Task{
			ID:           id,
			ProjectID:    projectID,
			Title:        title,
			Objective:    objective,
			Kind:         task.KindDeterministic,
			Priority:     task.PriorityNormal,
			AuthLevel:    task.AuthLevel(authLvl),
			Dependencies: deps,
			State:        initialState,
			MaxAttempts:  2,
			Timeout:      30 * time.Second,
			ToolID:       toolID,
			ToolInput:    toolInput,
		}
		if err := store.Create(ctx, t); err != nil {
			fmt.Fprintf(stderr, "praxis task create: %v\n", err)
			return ExitUsage
		}
		fmt.Fprintf(stdout, "Tarefa criada: id=%s project=%s tool=%s state=%s\n", t.ID, t.ProjectID, t.ToolID, t.State)
		return ExitOK

	case "list":
		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis task list: %v\n", err)
			return ExitError
		}
		defer store.Close()

		tasks, err := store.List(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "praxis task list: %v\n", err)
			return ExitError
		}
		if len(tasks) == 0 {
			fmt.Fprintln(stdout, "Nenhuma tarefa cadastrada.")
			return ExitOK
		}
		for _, t := range tasks {
			fmt.Fprintf(stdout, "  [%s] %s | project=%s | kind=%s | tool=%s | auth=N%d | attempts=%d/%d\n",
				t.State, t.ID, t.ProjectID, t.Kind, t.ToolID, t.AuthLevel, t.Attempts, t.MaxAttempts)
		}
		return ExitOK

	case "show":
		fs := flag.NewFlagSet("praxis task show", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var id string
		fs.StringVar(&id, "id", "", "identificador da tarefa")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintf(stderr, "praxis task show: informe -id <task_id>\n")
			return ExitUsage
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis task show: %v\n", err)
			return ExitError
		}
		defer store.Close()

		t, err := store.Get(ctx, id)
		if err != nil {
			fmt.Fprintf(stderr, "praxis task show: %v\n", err)
			return ExitUsage
		}
		attempts, _ := store.ListAttempts(ctx, id)
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"task":     t,
			"attempts": attempts,
		})
		return ExitOK

	case "run":
		fs := flag.NewFlagSet("praxis task run", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var id string
		fs.StringVar(&id, "id", "", "identificador da tarefa")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintf(stderr, "praxis task run: informe -id <task_id>\n")
			return ExitUsage
		}

		store, err := storage.Open(ctx, dbPath, storage.Options{})
		if err != nil {
			fmt.Fprintf(stderr, "praxis task run: %v\n", err)
			return ExitError
		}
		defer store.Close()

		t, err := store.Get(ctx, id)
		if err != nil {
			fmt.Fprintf(stderr, "praxis task run: %v\n", err)
			return ExitUsage
		}
		proj, err := store.GetProject(ctx, t.ProjectID)
		if err != nil {
			fmt.Fprintf(stderr, "praxis task run: %v\n", err)
			return ExitError
		}

		reg := tools.NewDefaultRegistry()
		spec, ok := reg.Get(t.ToolID)
		if !ok {
			fmt.Fprintf(stderr, "praxis task run: tool %q not registered\n", t.ToolID)
			return ExitUsage
		}

		dec := authz.Evaluate(authz.Request{
			SystemMaxLevel:    authz.MaxPhaseAutonomousLevel,
			Project:           proj,
			TaskAuthLevel:     t.AuthLevel,
			ToolID:            t.ToolID,
			ToolRequiredLevel: spec.RequiredAuthLevel,
			Priority:          t.Priority,
		})
		if !dec.Allowed {
			now := time.Now().UTC()
			targetState := task.StateBlocked
			if dec.RequiresHumanApproval {
				targetState = task.StateAwaitingApproval
			}
			_ = task.Transition(&t, targetState, dec.Reason, now)
			_ = store.Update(ctx, t)
			_ = store.RecordEvent(ctx, t.ID, "authorization_denied", dec.Reason)
			fmt.Fprintf(stderr, "praxis task run: bloqueado (%s): %s\n", t.State, dec.Reason)
			return ExitUsage
		}

		claimed, err := store.ClaimForExecution(ctx, t.ID, time.Now().UTC())
		if err != nil {
			fmt.Fprintf(stderr, "praxis task run: %v\n", err)
			return ExitError
		}
		_ = store.RecordEvent(ctx, claimed.ID, "started", "deterministic tool execution started")

		out, execErr := reg.Execute(ctx, claimed.ToolID, dec.EffectiveLevel, proj.RootPath, claimed.Timeout, claimed.ToolInput)
		claimed.Result = &task.Result{
			Summary:  out.Summary,
			ExitCode: out.ExitCode,
			Output:   out.Stdout,
			Stderr:   out.Stderr,
			Duration: out.Duration,
			Data:     out.Data,
		}

		now := time.Now().UTC()
		if execErr == nil {
			_ = task.Transition(&claimed, task.StateSucceeded, "", now)
			claimed.EvidenceRefs = append(claimed.EvidenceRefs, fmt.Sprintf("tool:%s:attempt-%d", claimed.ToolID, claimed.Attempts))
		} else {
			_ = task.Transition(&claimed, task.StateFailed, execErr.Error(), now)
		}
		_ = store.Update(ctx, claimed)
		_ = store.RecordAttempt(ctx, storage.AttemptRecord{
			TaskID:     claimed.ID,
			Attempt:    claimed.Attempts,
			FinalState: claimed.State,
			ExitCode:   out.ExitCode,
			Duration:   out.Duration,
			Summary:    out.Summary,
			RecordedAt: now,
		})
		_ = store.RecordEvent(ctx, claimed.ID, string(claimed.State), out.Summary)

		fmt.Fprintf(stdout, "Resultado [%s] %s: %s\n", claimed.State, claimed.ID, out.Summary)
		if execErr != nil {
			return ExitError
		}
		return ExitOK

	default:
		fmt.Fprintf(stderr, "praxis task: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}

func runRecover(args []string, dbPath string, stdout, stderr io.Writer, _ *slog.Logger) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, "Uso: praxis [-db <arquivo>] recover")
		return ExitOK
	}
	ctx := context.Background()
	store, err := storage.Open(ctx, dbPath, storage.Options{LeaseWindow: time.Nanosecond})
	if err != nil {
		fmt.Fprintf(stderr, "praxis recover: %v\n", err)
		return ExitError
	}
	defer store.Close()

	recovered, err := store.RecoverInterrupted(ctx, "manual recovery after restart", time.Now().UTC())
	if err != nil {
		fmt.Fprintf(stderr, "praxis recover: %v\n", err)
		return ExitError
	}
	fmt.Fprintf(stdout, "Recuperação concluída: %d tarefa(s) marcada(s) como interrupted (%v)\n", len(recovered), recovered)
	return ExitOK
}

func runIsolation(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis isolation", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "exibe relatório de isolamento em JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, "Uso: praxis isolation [-json]")
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis isolation: %v\n", err)
		return ExitUsage
	}

	rep := isolation.Probe(context.Background())
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return ExitOK
	}

	fmt.Fprintln(stdout, "=== Isolamento de Processos Linux (Verificação Real do Host) ===")
	fmt.Fprintf(stdout, "  setpgid     : available=%v (encerra descendentes; NÃO isola arquivos/rede)\n", rep.SetpgidAvailable)
	fmt.Fprintf(stdout, "  bwrap       : functional=%v path=%q detail=%q\n", rep.BwrapFunctional, rep.BwrapPath, rep.BwrapDetail)
	fmt.Fprintf(stdout, "  unshare     : functional=%v path=%q detail=%q\n", rep.UnshareUserFunctional, rep.UnsharePath, rep.UnshareDetail)
	fmt.Fprintf(stdout, "  systemd-run : functional=%v path=%q detail=%q\n", rep.SystemdUserFunctional, rep.SystemdRunPath, rep.SystemdDetail)
	fmt.Fprintf(stdout, "  prlimit     : path=%q\n", rep.PrlimitPath)
	return ExitOK
}

// runDemoPersistent executa em diretório temporário descartável as 10 etapas da Seção 15.
func runDemoPersistent(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Fprintln(stdout, "Uso: praxis demo-persistent")
		return ExitOK
	}

	start := time.Now()
	ctx := context.Background()

	tmpRoot, err := os.MkdirTemp("", "praxis-phase13-demo-*")
	if err != nil {
		fmt.Fprintf(stderr, "demo-persistent: %v\n", err)
		return ExitError
	}
	defer os.RemoveAll(tmpRoot)

	repoDir := filepath.Join(tmpRoot, "fixture-repo")
	wtBase := filepath.Join(tmpRoot, "worktrees")
	dbPath := filepath.Join(tmpRoot, "state", "praxis.db")

	if err := os.MkdirAll(repoDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "demo-persistent: %v\n", err)
		return ExitError
	}
	for _, gitArgs := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.email", "demo@praxis.local"},
		{"config", "user.name", "Praxis Demo"},
	} {
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(stderr, "demo-persistent git init: %v (%s)\n", err, string(out))
			return ExitError
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "sample.txt"), []byte("praxis phase 1.3 persistent fixture\n"), 0o600); err != nil {
		fmt.Fprintf(stderr, "demo-persistent write fixture: %v\n", err)
		return ExitError
	}
	for _, gitArgs := range [][]string{
		{"add", "sample.txt"},
		{"commit", "-m", "initial fixture commit"},
	} {
		cmd := exec.Command("git", gitArgs...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(stderr, "demo-persistent git commit: %v (%s)\n", err, string(out))
			return ExitError
		}
	}

	// Etapas 1-4: Cadastro de projeto, criação de tarefas, persistência e encerramento abrupto simulado.
	s1, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "demo-inst-1"})
	if err != nil {
		fmt.Fprintf(stderr, "demo-persistent open s1: %v\n", err)
		return ExitError
	}
	proj := project.Project{
		ID:           "fixture-proj",
		Name:         "Disposable Git Fixture",
		RootPath:     repoDir,
		Active:       true,
		MaxAuthLevel: task.AuthLevelPlan, // limitado a N1 para demonstrar bloqueio de N2!
		AllowedTools: []string{"hash.sha256", "git.inspect"},
		GitRepo:      true,
	}
	if err := s1.CreateProject(ctx, proj); err != nil {
		_ = s1.Close()
		fmt.Fprintf(stderr, "demo-persistent create project: %v\n", err)
		return ExitError
	}

	tInterrupted := task.Task{
		ID:          "task-interrupted",
		ProjectID:   proj.ID,
		Title:       "Tarefa interrompida durante queda",
		Objective:   "Validar recuperação segura pós-reinicialização",
		Kind:        task.KindDeterministic,
		AuthLevel:   task.AuthLevelObserve,
		State:       task.StateReady,
		MaxAttempts: 2,
		Timeout:     5 * time.Second,
		ToolID:      "git.inspect",
	}
	tAllowed := task.Task{
		ID:          "task-hash-ok",
		ProjectID:   proj.ID,
		Title:       "Hash autorizado N0",
		Objective:   "Executar hash.sha256 em worktree isolada",
		Kind:        task.KindDeterministic,
		AuthLevel:   task.AuthLevelObserve,
		State:       task.StateReady,
		MaxAttempts: 1,
		Timeout:     5 * time.Second,
		ToolID:      "hash.sha256",
		ToolInput:   map[string]any{"path": "sample.txt"},
	}
	tBlocked := task.Task{
		ID:          "task-go-test-blocked",
		ProjectID:   proj.ID,
		Title:       "Operação N2 acima do limite N1 do projeto",
		Objective:   "Demonstrar bloqueio determinístico de autorização",
		Kind:        task.KindDeterministic,
		AuthLevel:   task.AuthLevelDevLocal,
		State:       task.StateReady,
		MaxAttempts: 1,
		Timeout:     10 * time.Second,
		ToolID:      "go.test",
	}

	for _, tsk := range []task.Task{tInterrupted, tAllowed, tBlocked} {
		if err := s1.Create(ctx, tsk); err != nil {
			_ = s1.Close()
			fmt.Fprintf(stderr, "demo-persistent create %s: %v\n", tsk.ID, err)
			return ExitError
		}
	}
	if _, err := s1.ClaimForExecution(ctx, tInterrupted.ID, time.Now().UTC()); err != nil {
		_ = s1.Close()
		fmt.Fprintf(stderr, "demo-persistent claim: %v\n", err)
		return ExitError
	}
	_ = s1.SimulateAbruptClose()

	// Etapas 5-6: Reabertura do banco SQLite e recuperação segura.
	s2, err := storage.Open(ctx, dbPath, storage.Options{InstanceID: "demo-inst-2", LeaseWindow: time.Nanosecond})
	if err != nil {
		fmt.Fprintf(stderr, "demo-persistent reopen s2: %v\n", err)
		return ExitError
	}
	defer s2.Close()

	recovered, err := s2.RecoverInterrupted(ctx, "recovered after simulated abrupt shutdown", time.Now().UTC().Add(time.Second))
	if err != nil {
		fmt.Fprintf(stderr, "demo-persistent recover: %v\n", err)
		return ExitError
	}

	gotProj, _ := s2.GetProject(ctx, proj.ID)

	// Etapa 9a: Criação controlada de worktree Git dedicada.
	wsMgr, err := workspace.NewManager(wtBase)
	if err != nil {
		fmt.Fprintf(stderr, "demo-persistent workspace manager: %v\n", err)
		return ExitError
	}
	ws, err := wsMgr.CreateGitWorktree(ctx, gotProj, tAllowed.ID, 1)
	if err != nil {
		fmt.Fprintf(stderr, "demo-persistent worktree add: %v\n", err)
		return ExitError
	}

	// Etapa 7: Execução determinística autorizada dentro da worktree.
	reg := tools.NewDefaultRegistry()
	claimedOK, _ := s2.ClaimForExecution(ctx, tAllowed.ID, time.Now().UTC())
	outOK, err := reg.Execute(ctx, claimedOK.ToolID, task.AuthLevelObserve, ws.WorktreePath, claimedOK.Timeout, claimedOK.ToolInput)
	if err != nil {
		fmt.Fprintf(stderr, "demo-persistent exec hash: %v\n", err)
		return ExitError
	}
	claimedOK.Result = &task.Result{Summary: outOK.Summary, ExitCode: outOK.ExitCode, Output: outOK.Stdout, Duration: outOK.Duration}
	_ = task.Transition(&claimedOK, task.StateSucceeded, "", time.Now().UTC())
	_ = s2.Update(ctx, claimedOK)

	// Etapa 8: Bloqueio determinístico de operação não autorizada.
	tBlk, _ := s2.Get(ctx, tBlocked.ID)
	specGoTest, _ := reg.Get(tBlk.ToolID)
	decBlk := authz.Evaluate(authz.Request{
		SystemMaxLevel:    authz.MaxPhaseAutonomousLevel,
		Project:           gotProj,
		TaskAuthLevel:     tBlk.AuthLevel,
		ToolID:            tBlk.ToolID,
		ToolRequiredLevel: specGoTest.RequiredAuthLevel,
	})
	_ = task.Transition(&tBlk, task.StateAwaitingApproval, decBlk.Reason, time.Now().UTC())
	_ = s2.Update(ctx, tBlk)

	// Etapa 9b: Limpeza controlada da worktree (limpa pois sem sujeira).
	if err := wsMgr.Cleanup(ctx, ws, false); err != nil {
		fmt.Fprintf(stderr, "demo-persistent worktree cleanup: %v\n", err)
		return ExitError
	}

	// Etapa 10: Relatório factual + relatório separado de isolamento real.
	isoRep := isolation.Probe(ctx)
	allFinal, _ := s2.List(ctx)

	fmt.Fprintln(stdout, "=== Praxis Phase 1.3 — Demonstração Persistente (SQLite + Worktree + AuthZ) ===")
	fmt.Fprintf(stdout, "  Projeto persistido : %s (git=%v max_auth=N%d)\n", gotProj.ID, gotProj.GitRepo, gotProj.MaxAuthLevel)
	fmt.Fprintf(stdout, "  Recuperação SQLite : %v\n", recovered)
	fmt.Fprintf(stdout, "  Worktree Git       : criada em base_commit=%s e limpa com segurança\n", ws.BaseCommit[:8])
	for _, t := range allFinal {
		summary := ""
		if t.Result != nil {
			summary = t.Result.Summary
		}
		fmt.Fprintf(stdout, "  [%s] %-22s tool=%-12s summary=%q reason=%q\n", t.State, t.ID, t.ToolID, summary, t.BlockReason)
	}
	fmt.Fprintf(stdout, "  Duração total demo : %v\n", time.Since(start))
	fmt.Fprintln(stdout, "\n=== Isolamento Real Disponível Neste Ambiente ===")
	fmt.Fprintf(stdout, "  setpgid=%v | bwrap_functional=%v (%s) | unshare_user=%v (%s) | systemd_user=%v (%s)\n",
		isoRep.SetpgidAvailable,
		isoRep.BwrapFunctional, isoRep.BwrapDetail,
		isoRep.UnshareUserFunctional, isoRep.UnshareDetail,
		isoRep.SystemdUserFunctional, isoRep.SystemdDetail,
	)
	return ExitOK
}

func writeProjectTopicHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis [-db <arquivo>] project add -id <id> -name <nome> -path <dir> [-max-auth 0..2] [-tools csv] [-git]
  praxis [-db <arquivo>] project list
`)
}

func writeTaskTopicHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis [-db <arquivo>] task create -id <id> -project <pid> -title <t> -tool <tool> [-input json] [-auth 0..2] [-deps csv]
  praxis [-db <arquivo>] task list
  praxis [-db <arquivo>] task run -id <id>
  praxis [-db <arquivo>] task show -id <id>
`)
}
