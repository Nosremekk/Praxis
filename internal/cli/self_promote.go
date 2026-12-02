package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/selfcycle"
)

// SelfPromoteReport consolida o plano pré-promoção (dry-run) ou o resultado real
// de uma promoção supervisionada com aprovação humana explícita.
type SelfPromoteReport struct {
	Mode            string                    `json:"mode"` // "dry_run" ou "real_promotion"
	Plan            selfcycle.PromotionPlan   `json:"plan"`
	Approval        *selfcycle.ApprovalRecord `json:"approval,omitempty"`
	ResultCommit    string                    `json:"result_commit,omitempty"`
	Authorized      bool                      `json:"authorized"`
	BlockingReasons []string                  `json:"blocking_reasons,omitempty"`
	Error           string                    `json:"error,omitempty"`
	ExecutedAt      time.Time                 `json:"executed_at"`
}

func runSelfPromote(args []string, stdout, stderr io.Writer) int {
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
		dryRun             bool
		authorizePromotion bool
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
	fs.BoolVar(&dryRun, "dry-run", false, "verifica integridade, baseline, escopo e aplicabilidade sem modificar o repositório")
	fs.BoolVar(&authorizePromotion, "authorize-promotion", false, "autorização humana explícita para integrar o diff aprovado")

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

	absRepo, _ := filepath.Abs(repoDir)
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
		AuthorizePromotion:    authorizePromotion,
	}

	ctx := context.Background()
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
	if encErr := encodeJSONIndented(stdout, rep); encErr != nil {
		fmt.Fprintf(stderr, "praxis self-promote: %v\n", encErr)
		return ExitError
	}
	return ExitOK
}

func writeSelfPromoteHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis self-promote [opções]

Verifica e promove exclusivamente um candidato previamente aprovado tecnicamente
(verdict=approved_technical) mediante aprovação humana explícita vinculada a
manifesto, candidato, diff e baseline, criando commit local com proveniência
(sem push, sem merge automático e sem operações destrutivas).

Opções:
  -repo <dir>                Repositório principal alvo (padrão: .)
  -source-evidence <dir>     Bundle de evidências aprovado (somente leitura)
  -source-worktree <dir>     Worktree candidato aprovado (somente leitura)
  -manifest-hash <sha256>    SHA-256 do manifesto aprovado (obrigatório)
  -candidate-hash <sha256>   Hash do candidato aprovado (recomendado)
  -diff-sha256 <sha256>      SHA-256 do diff aprovado (obrigatório na promoção real)
  -scope <csv>               Escopo autorizado (opcional; padrão: arquivos auditados)
  -approved-by <nome>        Identidade do aprovador humano (obrigatório na promoção real)
  -approval-ledger <path>    Ledger JSON opcional para impedir reutilização de aprovações
  -commit-title <msg>        Título opcional do commit local resultante
  -dry-run                   Verifica todas as pré-condições sem modificar o repositório
  -authorize-promotion       Autorização humana explícita para integrar o diff aprovado
`)
}
