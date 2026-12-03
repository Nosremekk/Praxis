package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/config"
	"praxis/internal/selfcycle"
	"praxis/internal/storage"
	"praxis/internal/task"
)

// SelfPromoteReport consolida o plano pré-promoção (dry-run), o resultado real de uma
// promoção supervisionada ou o resultado da reconciliação persistente de uma promoção já commitada.
type SelfPromoteReport struct {
	Mode                  string                           `json:"mode"` // "dry_run", "real_promotion", "reconcile_dry_run", "reconcile"
	Plan                  selfcycle.PromotionPlan          `json:"plan,omitempty"`
	Reconcile             *selfcycle.ReconcileVerification `json:"reconcile,omitempty"`
	Approval              *selfcycle.ApprovalRecord        `json:"approval,omitempty"`
	ResultCommit          string                           `json:"result_commit,omitempty"`
	Authorized            bool                             `json:"authorized"`
	StateSynchronized     bool                             `json:"state_synchronized"`
	TaskID                string                           `json:"task_id,omitempty"`
	PlanID                string                           `json:"plan_id,omitempty"`
	PlanState             string                           `json:"plan_state,omitempty"`
	UnblockedTasks        []string                         `json:"unblocked_tasks,omitempty"`
	ReconcileEvidencePath string                           `json:"reconcile_evidence_path,omitempty"`
	SyncError             string                           `json:"sync_error,omitempty"`
	BlockingReasons       []string                         `json:"blocking_reasons,omitempty"`
	Error                 string                           `json:"error,omitempty"`
	ExecutedAt            time.Time                        `json:"executed_at"`
}

func runSelfPromote(args []string, appPaths config.AppPaths, dbPath string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis self-promote", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repoDir            string
		sourceEvidenceDir  string
		sourceWorktreeDir  string
		manifestHash       string
		candidateHash      string
		diffSHA256         string
		scopeCSV           string
		approver           string
		ledgerPath         string
		commitTitle        string
		gitAuthorName      string
		gitAuthorEmail     string
		integratedCommit   string
		dryRun             bool
		authorizePromotion bool
		reconcileMode      bool
		authorizeReconcile bool
	)

	fs.StringVar(&repoDir, "repo", ".", "repositório principal alvo (deve estar limpo na baseline aprovada)")
	fs.StringVar(&sourceEvidenceDir, "source-evidence", "", "diretório do bundle de evidências aprovado (somente leitura)")
	fs.StringVar(&sourceWorktreeDir, "source-worktree", "", "diretório do worktree candidato aprovado (somente leitura)")
	fs.StringVar(&manifestHash, "manifest-hash", "", "SHA-256 do manifesto aprovado (obrigatório)")
	fs.StringVar(&candidateHash, "candidate-hash", "", "hash do candidato aprovado (opcional no dry-run; recomendado)")
	fs.StringVar(&diffSHA256, "diff-sha256", "", "SHA-256 do diff aprovado (obrigatório na promoção real)")
	fs.StringVar(&scopeCSV, "scope", "", "lista separada por vírgula de arquivos autorizados (opcional; padrão: escopo auditado)")
	fs.StringVar(&approver, "approved-by", "", "identidade explícita do proprietário humano aprovador (obrigatório na promoção real)")
	fs.StringVar(&ledgerPath, "approval-ledger", "", "caminho opcional do ledger JSON para impedir reutilização de aprovações")
	fs.StringVar(&commitTitle, "commit-title", "", "título opcional do commit local resultante")
	fs.StringVar(&gitAuthorName, "git-author-name", "", "nome de autor Git dedicado para o commit (opcional; fallback: PRAXIS_GIT_AUTHOR_NAME ou git config --local)")
	fs.StringVar(&gitAuthorEmail, "git-author-email", "", "email de autor Git dedicado para o commit (opcional; fallback: PRAXIS_GIT_AUTHOR_EMAIL ou git config --local)")
	fs.StringVar(&integratedCommit, "commit", "", "hash do commit já integrado no repositório alvo (obrigatório em -reconcile)")
	fs.BoolVar(&dryRun, "dry-run", false, "verifica integridade, baseline, escopo e aplicabilidade sem modificar o repositório nem o SQLite")
	fs.BoolVar(&authorizePromotion, "authorize-promotion", false, "autorização humana explícita para integrar o diff aprovado")
	fs.BoolVar(&reconcileMode, "reconcile", false, "reconcilia um commit Git já promovido com o estado persistente no SQLite sem criar novo commit")
	fs.BoolVar(&authorizeReconcile, "authorize-reconcile", false, "autorização explícita para gravar a reconciliação persistente no SQLite")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeSelfPromoteHelp(stdout)
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis self-promote: %v\n", err)
		return ExitUsage
	}

	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "praxis self-promote: argumentos inesperados: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}

	if strings.TrimSpace(sourceEvidenceDir) == "" || strings.TrimSpace(sourceWorktreeDir) == "" || strings.TrimSpace(manifestHash) == "" {
		fmt.Fprintln(stderr, "praxis self-promote: -source-evidence, -source-worktree e -manifest-hash são obrigatórios.")
		return ExitUsage
	}

	absRepo, _ := filepath.Abs(repoDir)
	if strings.TrimSpace(ledgerPath) == "" && strings.TrimSpace(appPaths.DataDir) != "" {
		defaultLedger := filepath.Join(appPaths.DataDir, "promotion-ledger.json")
		if reconcileMode {
			ledgerPath = defaultLedger
		}
	}

	ctx := context.Background()

	// Fluxo de reconciliação determinística de promoção já realizada no Git.
	if reconcileMode {
		return runSelfPromoteReconcile(ctx, absRepo, sourceEvidenceDir, sourceWorktreeDir, manifestHash, candidateHash, diffSHA256, integratedCommit, ledgerPath, dryRun, authorizeReconcile || authorizePromotion, appPaths, dbPath, stdout, stderr)
	}

	if !dryRun && (!authorizePromotion || strings.TrimSpace(approver) == "" || strings.TrimSpace(diffSHA256) == "") {
		fmt.Fprintln(stderr, "praxis self-promote: bloqueado fail-closed.")
		fmt.Fprintln(stderr, "A promoção supervisionada exige aprovação humana explícita vinculada ao manifesto e ao diff:")
		fmt.Fprintln(stderr, "  -authorize-promotion -approved-by <proprietario> -manifest-hash <sha256> -diff-sha256 <sha256>")
		fmt.Fprintln(stderr, "Para inspecionar pré-condições sem modificar a main, utilize -dry-run.")
		return ExitUsage
	}

	var allowedScope []string
	for _, part := range strings.Split(scopeCSV, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			allowedScope = append(allowedScope, p)
		}
	}

	req := selfcycle.PromotionRequest{
		TargetRepoDir:         absRepo,
		SourceEvidenceDir:     strings.TrimSpace(sourceEvidenceDir),
		SourceWorktreeDir:     strings.TrimSpace(sourceWorktreeDir),
		ExpectedManifestHash:  strings.TrimSpace(manifestHash),
		ExpectedCandidateHash: strings.TrimSpace(candidateHash),
		ExpectedDiffSHA256:    strings.TrimSpace(diffSHA256),
		AllowedScope:          allowedScope,
		Approver:              strings.TrimSpace(approver),
		ApprovalLedgerPath:    strings.TrimSpace(ledgerPath),
		CommitTitle:           strings.TrimSpace(commitTitle),
		CommitAuthorName:      strings.TrimSpace(gitAuthorName),
		CommitAuthorEmail:     strings.TrimSpace(gitAuthorEmail),
		AuthorizePromotion:    authorizePromotion,
	}

	if dryRun {
		plan, err := selfcycle.InspectPromotionCandidate(ctx, req)
		blocking := append([]string(nil), plan.BlockingReasons...)
		if !authorizePromotion {
			blocking = append(blocking, "autorização humana explícita (-authorize-promotion) não emitida")
		}
		if strings.TrimSpace(approver) == "" {
			blocking = append(blocking, "identidade do aprovador humano (-approved-by) não informada")
		}
		rep := SelfPromoteReport{
			Mode:            "dry_run",
			Plan:            plan,
			TaskID:          plan.TaskID,
			Authorized:      authorizePromotion && strings.TrimSpace(approver) != "" && strings.TrimSpace(diffSHA256) != "",
			BlockingReasons: blocking,
			ExecutedAt:      time.Now().UTC(),
		}
		if err != nil {
			rep.Error = err.Error()
		}
		if encErr := encodeJSONIndented(stdout, rep); encErr != nil {
			fmt.Fprintf(stderr, "praxis self-promote: %v\n", encErr)
			return ExitError
		}
		if !plan.Eligible {
			return ExitError
		}
		return ExitOK
	}

	res, err := selfcycle.PromoteApprovedCandidate(ctx, req)
	rep := SelfPromoteReport{
		Mode:            "real_promotion",
		Plan:            res.Plan,
		ResultCommit:    res.ResultCommit,
		TaskID:          res.Plan.TaskID,
		Authorized:      true,
		BlockingReasons: res.Plan.BlockingReasons,
		ExecutedAt:      time.Now().UTC(),
	}
	if res.Approval.ApprovalHash != "" {
		appCopy := res.Approval
		rep.Approval = &appCopy
	}
	if err != nil {
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	// Sincroniza estado persistente no SQLite quando o banco operacional contém a tarefa promovida.
	if strings.TrimSpace(dbPath) != "" && res.ResultCommit != "" {
		planID, planState, unblocked, synced, syncErr := syncPromotionToSQLite(
			ctx, dbPath, res.Plan.ProjectID, res.Plan.TaskID, res.Plan.ManifestHash, res.Plan.BaseCommit, res.ResultCommit, res.Approval.ApprovedBy, time.Now().UTC(),
		)
		rep.StateSynchronized = synced
		rep.PlanID = planID
		rep.PlanState = planState
		rep.UnblockedTasks = unblocked
		if syncErr != nil {
			rep.SyncError = fmt.Sprintf("commit %s criado no Git, mas sincronização SQLite falhou (%v); execute 'praxis self-promote -reconcile -commit %s ...' sem criar novo commit", res.ResultCommit, syncErr, res.ResultCommit)
		}
	}

	if encErr := encodeJSONIndented(stdout, rep); encErr != nil {
		fmt.Fprintf(stderr, "praxis self-promote: %v\n", encErr)
		return ExitError
	}
	if rep.SyncError != "" {
		return ExitError
	}
	return ExitOK
}

func runSelfPromoteReconcile(
	ctx context.Context,
	absRepo, sourceEvidenceDir, sourceWorktreeDir, manifestHash, candidateHash, diffSHA256, integratedCommit, ledgerPath string,
	dryRun, authorized bool,
	appPaths config.AppPaths,
	dbPath string,
	stdout, stderr io.Writer,
) int {
	if strings.TrimSpace(integratedCommit) == "" {
		fmt.Fprintln(stderr, "praxis self-promote -reconcile: -commit <hash> é obrigatório.")
		return ExitUsage
	}
	if !dryRun && !authorized {
		fmt.Fprintln(stderr, "praxis self-promote -reconcile: bloqueado fail-closed. Utilize -dry-run ou -authorize-reconcile.")
		return ExitUsage
	}

	ver, verErr := selfcycle.VerifyPromotedCommitForReconciliation(ctx, selfcycle.ReconcileRequest{
		TargetRepoDir:         absRepo,
		SourceEvidenceDir:     strings.TrimSpace(sourceEvidenceDir),
		SourceWorktreeDir:     strings.TrimSpace(sourceWorktreeDir),
		ExpectedManifestHash:  strings.TrimSpace(manifestHash),
		ExpectedCandidateHash: strings.TrimSpace(candidateHash),
		ExpectedDiffSHA256:    strings.TrimSpace(diffSHA256),
		IntegratedCommit:      strings.TrimSpace(integratedCommit),
		ApprovalLedgerPath:    strings.TrimSpace(ledgerPath),
	})

	mode := "reconcile"
	if dryRun {
		mode = "reconcile_dry_run"
	}
	rep := SelfPromoteReport{
		Mode:            mode,
		Reconcile:       &ver,
		ResultCommit:    ver.IntegratedCommit,
		TaskID:          ver.TaskID,
		Authorized:      authorized,
		BlockingReasons: append([]string(nil), ver.BlockingReasons...),
		ExecutedAt:      time.Now().UTC(),
	}
	if verErr != nil {
		rep.Error = verErr.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	// Verifica correspondência com a tarefa persistida no SQLite (mesmo em dry-run).
	if strings.TrimSpace(dbPath) == "" {
		rep.Error = "dbPath indisponível para reconciliação persistente"
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	store, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		rep.Error = fmt.Sprintf("open sqlite: %v", err)
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	defer store.Close()

	persistedTask, tErr := store.Get(ctx, ver.TaskID)
	if tErr != nil {
		rep.BlockingReasons = append(rep.BlockingReasons, fmt.Sprintf("tarefa %q não encontrada no SQLite: %v", ver.TaskID, tErr))
		rep.Error = rep.BlockingReasons[len(rep.BlockingReasons)-1]
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	if persistedTask.ProjectID != ver.ProjectID {
		msg := fmt.Sprintf("divergência de projeto: tarefa persistida pertence a %q, evidência pertence a %q", persistedTask.ProjectID, ver.ProjectID)
		rep.BlockingReasons = append(rep.BlockingReasons, msg)
		rep.Error = msg
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	storedManifest := extractEvidenceRefValue(persistedTask.EvidenceRefs, "manifest:")
	if storedManifest != "" && storedManifest != ver.ManifestHash {
		msg := fmt.Sprintf("divergência de manifesto: tarefa persistida aponta para %s, reconciliação informou %s", storedManifest, ver.ManifestHash)
		rep.BlockingReasons = append(rep.BlockingReasons, msg)
		rep.Error = msg
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	planID := extractEvidenceRefValue(persistedTask.EvidenceRefs, "plan_id:")
	rep.PlanID = planID

	if dryRun {
		if persistedTask.State == "succeeded" {
			rep.StateSynchronized = true
		}
		if planID != "" {
			if st, pErr := store.GetPlanStatus(ctx, planID); pErr == nil {
				rep.PlanState = string(st.PlanState)
			}
		}
		_ = encodeJSONIndented(stdout, rep)
		return ExitOK
	}

	now := time.Now().UTC()
	unblocked, syncErr := store.AdvancePlanBaselineAfterIntegration(
		ctx, planID, ver.TaskID, ver.BaseCommit, ver.IntegratedCommit, ver.AuthorizationOrigin, now,
	)
	if syncErr != nil {
		rep.SyncError = syncErr.Error()
		rep.Error = syncErr.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	rep.StateSynchronized = true
	rep.UnblockedTasks = unblocked
	if planID != "" {
		if st, pErr := store.GetPlanStatus(ctx, planID); pErr == nil {
			rep.PlanState = string(st.PlanState)
		}
	}

	// Grava evidência auditável de reconciliação (0600).
	if strings.TrimSpace(appPaths.EvidenceDir) != "" {
		_ = os.MkdirAll(appPaths.EvidenceDir, 0o700)
		safeTask := strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(ver.TaskID)
		evPath := filepath.Join(appPaths.EvidenceDir, fmt.Sprintf("reconcile-%s.json", safeTask))
		if rawEv, mErr := json.MarshalIndent(rep, "", "  "); mErr == nil {
			if os.WriteFile(evPath, append(rawEv, '\n'), 0o600) == nil {
				rep.ReconcileEvidencePath = evPath
			}
		}
	}

	if encErr := encodeJSONIndented(stdout, rep); encErr != nil {
		fmt.Fprintf(stderr, "praxis self-promote: %v\n", encErr)
		return ExitError
	}
	return ExitOK
}

// syncPromotionToSQLite sincroniza uma promoção recém-commitada no SQLite se a tarefa existir no banco.
// Se a tarefa não existir no SQLite (ex.: execução isolada fora da fila), retorna synced=false, err=nil.
func syncPromotionToSQLite(
	ctx context.Context,
	dbPath, projectID, taskID, manifestHash, baseCommit, integratedCommit, authOrigin string,
	now time.Time,
) (planID string, planState string, unblocked []string, synced bool, err error) {
	if _, statErr := os.Stat(dbPath); os.IsNotExist(statErr) {
		return "", "", nil, false, nil
	}
	store, err := storage.Open(ctx, dbPath, storage.Options{})
	if err != nil {
		return "", "", nil, false, err
	}
	defer store.Close()

	t, gErr := store.Get(ctx, taskID)
	if gErr != nil {
		if errors.Is(gErr, task.ErrTaskNotFound) {
			return "", "", nil, false, nil
		}
		return "", "", nil, false, gErr
	}
	if projectID != "" && t.ProjectID != projectID {
		return "", "", nil, false, fmt.Errorf("project mismatch for task %q: db=%q promote=%q", taskID, t.ProjectID, projectID)
	}
	storedManifest := extractEvidenceRefValue(t.EvidenceRefs, "manifest:")
	if storedManifest != "" && manifestHash != "" && storedManifest != manifestHash {
		return "", "", nil, false, fmt.Errorf("manifest mismatch for task %q: db=%s promote=%s", taskID, storedManifest, manifestHash)
	}

	planID = extractEvidenceRefValue(t.EvidenceRefs, "plan_id:")
	unblocked, err = store.AdvancePlanBaselineAfterIntegration(ctx, planID, taskID, baseCommit, integratedCommit, authOrigin, now)
	if err != nil {
		return planID, "", nil, false, err
	}
	if planID != "" {
		if st, pErr := store.GetPlanStatus(ctx, planID); pErr == nil {
			planState = string(st.PlanState)
		}
	}
	return planID, planState, unblocked, true, nil
}

func writeSelfPromoteHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis self-promote [opções]
  praxis self-promote -reconcile -commit <sha> [opções]

Verifica e promove exclusivamente um candidato previamente aprovado tecnicamente
(verdict=approved_technical) mediante aprovação humana explícita vinculada a
manifesto, candidato, diff e baseline, criando commit local com proveniência
e sincronizando o estado persistente no SQLite (tarefa, linhagem e plano).

No modo -reconcile, comprova criptograficamente um commit Git já integrado
(evidências, candidato, diff, trailers, ledger e conteúdo integrado) e
reconcilia o estado persistente no SQLite de forma idempotente, sem criar
novo commit nem executar IA.

Opções:
  -repo <dir>                Repositório principal alvo (padrão: .)
  -source-evidence <dir>     Bundle de evidências aprovado (somente leitura)
  -source-worktree <dir>     Worktree candidato aprovado (somente leitura)
  -manifest-hash <sha256>    SHA-256 do manifesto aprovado (obrigatório)
  -candidate-hash <sha256>   Hash do candidato aprovado (recomendado)
  -diff-sha256 <sha256>      SHA-256 do diff aprovado (obrigatório na promoção real)
  -scope <csv>               Escopo autorizado (opcional; padrão: arquivos auditados)
  -approved-by <nome>        Identidade do aprovador humano (obrigatório na promoção real)
  -approval-ledger <path>    Ledger JSON para impedir reutilização de aprovações
  -commit-title <msg>        Título opcional do commit local resultante
  -commit <sha>              Commit já integrado no repositório alvo (modo -reconcile)
  -dry-run                   Verifica todas as pré-condições sem modificar Git ou SQLite
  -authorize-promotion       Autorização humana explícita para integrar o diff aprovado
  -reconcile                 Reconcilia commit já integrado com o estado persistente
  -authorize-reconcile       Autorização explícita para gravar reconciliação no SQLite
`)
}
