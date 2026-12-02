package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/isolation"
	"praxis/internal/selfcycle"
	"praxis/internal/validator"
)

// SelfRevalidateReport consolida o plano (dry-run) ou o resultado de uma revalidação
// determinística de candidato existente (sem novas chamadas de inferência).
type SelfRevalidateReport struct {
	Mode                string                       `json:"mode"` // "dry_run" ou "real_revalidation"
	Provenance          selfcycle.RecoveryProvenance `json:"provenance"`
	AllowedScope        []string                     `json:"allowed_scope,omitempty"`
	PatchAppliesCleanly bool                         `json:"patch_applies_cleanly"`
	Eligible            bool                         `json:"eligible"`
	Authorized          bool                         `json:"authorized"`
	BlockingReasons     []string                     `json:"blocking_reasons,omitempty"`
	CandidateStatus     string                       `json:"candidate_status,omitempty"`
	Verdict             string                       `json:"verdict,omitempty"`
	VerdictReasons      []string                     `json:"verdict_reasons,omitempty"`
	ValidationStages    *ValidationStagesSummary     `json:"validation_stages,omitempty"`
	FailureClass        selfcycle.FailureClass       `json:"failure_class,omitempty"`
	StageTimings        *selfcycle.StageTimings      `json:"stage_timings,omitempty"`
	FindingsCount       int                          `json:"findings_count,omitempty"`
	WorktreePath        string                       `json:"worktree_path,omitempty"`
	EvidenceDir         string                       `json:"evidence_dir,omitempty"`
	ManifestHash        string                       `json:"manifest_hash,omitempty"`
	HumanApproval       string                       `json:"human_approval"`
	Error               string                       `json:"error,omitempty"`
	ExecutedAt          time.Time                    `json:"executed_at"`
}

func runSelfRevalidate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis self-revalidate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repoDir           string
		sourceEvidenceDir string
		sourceWorktreeDir string
		manifestHash      string
		diffSHA256        string
		scopeCSV          string
		profileName       string
		pythonVenvDir     string
		pythonFramework   string
		originalModel     string
		dryRun            bool
		authorizeRecovery bool
	)

	fs.StringVar(&repoDir, "repo", ".", "caminho do repositório alvo (nunca modifica a branch principal)")
	fs.StringVar(&sourceEvidenceDir, "source-evidence", "", "diretório do bundle de evidências original (somente leitura)")
	fs.StringVar(&sourceWorktreeDir, "source-worktree", "", "diretório da worktree candidata original (somente leitura)")
	fs.StringVar(&manifestHash, "manifest-hash", "", "SHA-256 do manifesto original (obrigatório na execução real)")
	fs.StringVar(&diffSHA256, "diff-sha256", "", "SHA-256 do diff recuperado (obrigatório na execução real)")
	fs.StringVar(&scopeCSV, "scope", "", "lista separada por vírgula de arquivos permitidos (opcional; padrão: escopo auditado original)")
	fs.StringVar(&profileName, "profile", "", "perfil de validação opcional (go ou python; deve coincidir com o perfil original)")
	fs.StringVar(&pythonVenvDir, "python-venv", "", "virtualenv Python somente leitura (usado quando perfil=python)")
	fs.StringVar(&pythonFramework, "python-framework", "", "framework Python explícito (unittest ou pytest)")
	fs.StringVar(&originalModel, "original-model", "gemini-4-hydrogen-low", "modelo originalmente solicitado para registro de proveniência")
	fs.BoolVar(&dryRun, "dry-run", false, "inspeciona integridade, elegibilidade, SHA-256 do diff e aplicabilidade sem modificar nada")
	fs.BoolVar(&authorizeRecovery, "authorize-recovery", false, "autorização explícita do proprietário para executar revalidação determinística")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeSelfRevalidateHelp(stdout)
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis self-revalidate: %v\n", err)
		return ExitUsage
	}

	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "praxis self-revalidate: argumentos inesperados: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}

	if strings.TrimSpace(sourceEvidenceDir) == "" || strings.TrimSpace(sourceWorktreeDir) == "" {
		fmt.Fprintln(stderr, "praxis self-revalidate: -source-evidence e -source-worktree são obrigatórios.")
		return ExitUsage
	}

	if !dryRun && (!authorizeRecovery || strings.TrimSpace(manifestHash) == "" || strings.TrimSpace(diffSHA256) == "") {
		fmt.Fprintln(stderr, "praxis self-revalidate: bloqueado fail-closed.")
		fmt.Fprintln(stderr, "A revalidação determinística exige autorização explícita vinculada ao manifesto e ao diff:")
		fmt.Fprintln(stderr, "  -authorize-recovery -manifest-hash <sha256> -diff-sha256 <sha256>")
		fmt.Fprintln(stderr, "Para inspecionar integridade e elegibilidade sem executar, utilize -dry-run.")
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
	ctx := context.Background()
	req := selfcycle.RecoveryRequest{
		SupervisorRoot:         absRepo,
		TargetRepoDir:          absRepo,
		SourceEvidenceDir:      strings.TrimSpace(sourceEvidenceDir),
		SourceWorktreeDir:      strings.TrimSpace(sourceWorktreeDir),
		ExpectedManifestHash:   strings.TrimSpace(manifestHash),
		ExpectedDiffSHA256:     strings.TrimSpace(diffSHA256),
		AllowedScope:           allowedScope,
		ValidatorProfile:       validator.ValidationProfile(strings.TrimSpace(profileName)),
		PythonVenvDir:          strings.TrimSpace(pythonVenvDir),
		PythonFramework:        validator.PythonTestFramework(strings.TrimSpace(pythonFramework)),
		OriginalRequestedModel: strings.TrimSpace(originalModel),
		OriginalObservedModel:  "unknown",
		RequiredIsolation:      isolation.LevelSandbox,
		RunRace:                true,
		AllowSimulatedRun:      false,
		CleanupWorktreeEnd:     false,
		OwnerAuthorized:        authorizeRecovery,
	}

	plan, inspectErr := selfcycle.InspectRecoveryCandidate(ctx, req)
	blocking := append([]string(nil), plan.BlockingReasons...)
	if !authorizeRecovery {
		blocking = append(blocking, "autorização explícita do proprietário (-authorize-recovery) não emitida")
	}
	if strings.TrimSpace(manifestHash) == "" {
		blocking = append(blocking, "vinculação explícita ao manifesto original (-manifest-hash) pendente")
	}
	if strings.TrimSpace(diffSHA256) == "" {
		blocking = append(blocking, "vinculação explícita ao hash do diff (-diff-sha256) pendente")
	}

	rep := SelfRevalidateReport{
		Mode:                "real_revalidation",
		Provenance:          plan.Provenance,
		AllowedScope:        plan.AllowedScope,
		PatchAppliesCleanly: plan.PatchAppliesCleanly,
		Eligible:            plan.Eligible,
		Authorized:          authorizeRecovery && strings.TrimSpace(manifestHash) != "" && strings.TrimSpace(diffSHA256) != "",
		BlockingReasons:     blocking,
		HumanApproval:       "not_issued",
		ExecutedAt:          time.Now().UTC(),
	}

	if dryRun {
		rep.Mode = "dry_run"
		if inspectErr != nil {
			rep.Error = inspectErr.Error()
		}
		if err := encodeJSONIndented(stdout, rep); err != nil {
			fmt.Fprintf(stderr, "praxis self-revalidate: %v\n", err)
			return ExitError
		}
		if !plan.Eligible {
			return ExitError
		}
		return ExitOK
	}

	if inspectErr != nil {
		rep.FailureClass = selfcycle.FailureAuthorization
		if errors.Is(inspectErr, selfcycle.ErrRecoveryPatchConflict) {
			rep.FailureClass = selfcycle.FailureImplementation
		}
		rep.Error = inspectErr.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	tmpRoot, err := os.MkdirTemp("", "praxis-self-reval-*")
	if err != nil {
		rep.FailureClass = selfcycle.FailureSupervisor
		rep.Error = err.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}
	req.WorktreeBaseDir = filepath.Join(tmpRoot, "worktrees")
	req.EvidenceDir = filepath.Join(tmpRoot, "evidence")
	req.DBPath = filepath.Join(tmpRoot, "praxis.db")

	totalStart := time.Now()
	isoProbe := isolation.Probe(ctx)
	req.IsolationProbe = &isoProbe

	recRes, recErr := selfcycle.RunDeterministicRecovery(ctx, req)
	rep.Provenance = recRes.Plan.Provenance
	rep.BlockingReasons = nil
	if recErr != nil {
		rep.FailureClass = selfcycle.ClassifyCycleFailure(recErr, nil, nil)
		rep.Error = recErr.Error()
		_ = encodeJSONIndented(stdout, rep)
		return ExitError
	}

	rep.CandidateStatus = string(recRes.Cycle.Task.State)
	rep.Verdict = string(recRes.Cycle.Report.Comparison.Verdict)
	rep.VerdictReasons = append([]string(nil), recRes.Cycle.Report.Comparison.Reasons...)
	if recRes.Cycle.Report.CandidateRun != nil {
		cr := recRes.Cycle.Report.CandidateRun
		rep.ValidationStages = &ValidationStagesSummary{
			Format: cr.FormatStatus,
			Vet:    cr.VetStatus,
			Test:   cr.TestStatus,
			Race:   cr.RaceStatus,
			Build:  cr.BuildStatus,
		}
	}
	rep.FailureClass = recRes.Cycle.FailureClass
	rep.StageTimings = &selfcycle.StageTimings{
		Audit:      recRes.Cycle.StageTimings.Audit,
		Validation: recRes.Cycle.StageTimings.Validation,
		Total:      time.Since(totalStart).String(),
	}
	rep.FindingsCount = len(recRes.Cycle.Report.Audit.Findings)
	rep.WorktreePath = recRes.Cycle.Workspace.WorktreePath
	rep.EvidenceDir = recRes.Cycle.Bundle.RunDir
	rep.ManifestHash = recRes.Cycle.Bundle.Manifest.ManifestHash

	if err := encodeJSONIndented(stdout, rep); err != nil {
		fmt.Fprintf(stderr, "praxis self-revalidate: %v\n", err)
		return ExitError
	}
	return ExitOK
}

func writeSelfRevalidateHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis self-revalidate [opções]

Recupera e revalida deterministicamente um candidato já produzido anteriormente
por um agente real (sem novas chamadas de inferência, sem merge automático e sem
promoção automática), preservando integralmente as evidências históricas.

Opções:
  -repo <dir>                Repositório alvo da nova baseline (padrão: .)
  -source-evidence <dir>     Bundle de evidências original (somente leitura)
  -source-worktree <dir>     Worktree candidata original (somente leitura)
  -manifest-hash <sha256>    SHA-256 do manifesto original (obrigatório na execução real)
  -diff-sha256 <sha256>      SHA-256 do diff recuperado (obrigatório na execução real)
  -scope <csv>               Escopo autorizado (opcional; padrão: arquivos auditados originais)
  -original-model <id>       Modelo originalmente solicitado (registro de proveniência)
  -dry-run                   Inspeciona integridade, elegibilidade e aplicabilidade sem modificar nada
  -authorize-recovery        Autorização explícita do proprietário para executar a revalidação
`)
}
