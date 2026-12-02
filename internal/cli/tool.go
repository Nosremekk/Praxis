package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"praxis/internal/config"
	"praxis/internal/task"
	"praxis/internal/tools"
)

func runTool(args []string, appPaths config.AppPaths, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		writeToolHelp(stdout)
		return ExitOK
	}
	sub := args[0]
	rest := args[1:]
	reg := tools.NewDefaultRegistry()

	switch sub {
	case "list":
		fs := flag.NewFlagSet("praxis tool list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var asJSON bool
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis tool list: %v\n", err)
			return ExitUsage
		}
		specs := reg.List()
		if asJSON {
			_ = encodeJSONIndented(stdout, specs)
			return ExitOK
		}
		for _, s := range specs {
			fmt.Fprintf(stdout, "  %-20s v%-6s | auth=N%d | side_effects=%-9s | cache=%-5v | %s\n",
				s.ID, s.Version, s.RequiredAuthLevel, s.SideEffects, s.Cacheable, s.Description)
		}
		return ExitOK

	case "show":
		fs := flag.NewFlagSet("praxis tool show", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id     string
			asJSON bool
		)
		fs.StringVar(&id, "id", "", "identificador da ferramenta")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis tool show: informe -id <tool_id>")
			return ExitUsage
		}
		spec, ok := reg.Get(strings.TrimSpace(id))
		if !ok {
			fmt.Fprintf(stderr, "praxis tool show: ferramenta não registrada %q\n", id)
			return ExitUsage
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, spec)
			return ExitOK
		}
		fmt.Fprintf(stdout, "Tool: %s (v%s)\n  description: %s\n  languages: %v\n  auth: N%d | side_effects: %s | risk: %s\n  cacheable: %v | dependencies: %v\n  input: %s\n  output: %s\n  provenance: %s\n",
			spec.ID, spec.Version, spec.Description, spec.SupportedLanguages, spec.RequiredAuthLevel,
			spec.SideEffects, spec.Risk, spec.Cacheable, spec.Dependencies, spec.InputContract, spec.OutputContract, spec.Provenance)
		return ExitOK

	case "run":
		fs := flag.NewFlagSet("praxis tool run", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			id        string
			repoDir   string
			inputJSON string
			authLvl   int
			timeout   time.Duration
			asJSON    bool
		)
		fs.StringVar(&id, "id", "", "identificador da ferramenta registrada")
		fs.StringVar(&repoDir, "repo", ".", "diretório de trabalho alvo")
		fs.StringVar(&inputJSON, "input", "", "parâmetros JSON da ferramenta")
		fs.IntVar(&authLvl, "auth", int(task.AuthLevelObserve), "nível de autorização (0..5; padrão N0)")
		fs.DurationVar(&timeout, "timeout", 30*time.Second, "timeout explícito")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil || strings.TrimSpace(id) == "" {
			fmt.Fprintln(stderr, "praxis tool run: informe -id <tool_id>")
			return ExitUsage
		}
		var input map[string]any
		if strings.TrimSpace(inputJSON) != "" {
			if err := json.Unmarshal([]byte(inputJSON), &input); err != nil {
				fmt.Fprintf(stderr, "praxis tool run: invalid -input json: %v\n", err)
				return ExitUsage
			}
		}
		out, err := reg.Execute(context.Background(), strings.TrimSpace(id), task.AuthLevel(authLvl), repoDir, timeout, input)
		if err != nil {
			fmt.Fprintf(stderr, "praxis tool run: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, out)
			return ExitOK
		}
		fmt.Fprintln(stdout, out.Summary)
		if out.Stdout != "" {
			fmt.Fprintln(stdout, out.Stdout)
		}
		return ExitOK

	case "context":
		fs := flag.NewFlagSet("praxis tool context", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var (
			projectID    string
			repoDir      string
			objective    string
			scopeCSV     string
			protectedCSV string
			profile      string
			maxBytes     int
			maxFiles     int
			useCache     bool
			asJSON       bool
		)
		fs.StringVar(&projectID, "project", "default", "identificador do projeto")
		fs.StringVar(&repoDir, "repo", ".", "caminho do repositório Git")
		fs.StringVar(&objective, "objective", "", "objetivo da tarefa (entrada não confiável)")
		fs.StringVar(&scopeCSV, "scope", "", "prefixos de escopo autorizados separados por vírgula")
		fs.StringVar(&protectedCSV, "protected", "", "prefixos protegidos separados por vírgula")
		fs.StringVar(&profile, "profile", "", "perfil de validação")
		fs.IntVar(&maxBytes, "max-bytes", tools.DefaultContextBudget().MaxBytes, "orçamento máximo em bytes")
		fs.IntVar(&maxFiles, "max-files", tools.DefaultContextBudget().MaxFiles, "limite máximo de arquivos")
		fs.BoolVar(&useCache, "cache", true, "utiliza cache determinístico persistente por projeto")
		fs.BoolVar(&asJSON, "json", false, "exibe saída em JSON estruturado")
		if err := fs.Parse(rest); err != nil {
			fmt.Fprintf(stderr, "praxis tool context: %v\n", err)
			return ExitUsage
		}
		var cache *tools.ToolCache
		if useCache {
			cache, _ = tools.NewToolCache(filepath.Join(appPaths.DataDir, "cache", "tools"))
		}
		budget := tools.DefaultContextBudget()
		budget.MaxBytes = maxBytes
		budget.MaxFiles = maxFiles
		bundle, err := tools.BuildContext(context.Background(), tools.ContextRequest{
			ProjectID:         strings.TrimSpace(projectID),
			RepoDir:           strings.TrimSpace(repoDir),
			Objective:         objective,
			AllowedScope:      splitCSV(scopeCSV),
			ProtectedScopes:   splitCSV(protectedCSV),
			ValidationProfile: strings.TrimSpace(profile),
			Budget:            budget,
			Cache:             cache,
		})
		if err != nil {
			fmt.Fprintf(stderr, "praxis tool context: %v\n", err)
			return ExitError
		}
		if asJSON {
			_ = encodeJSONIndented(stdout, bundle)
			return ExitOK
		}
		fmt.Fprintf(stdout, "ContextBundle[%s] hash=%s files=%d omitted=%d exact_bytes=%d/%d raw_repo_bytes=%d approx_tokens=%d(estimate) sufficient=%v cache=%d/%d dur=%s\n",
			bundle.ProjectID, bundle.BundleHash[:16], bundle.BudgetReport.FilesIncluded, bundle.BudgetReport.FilesOmitted,
			bundle.BudgetReport.ExactBytesUsed, bundle.BudgetReport.BudgetBytesLimit, bundle.BudgetReport.RawRepoBytes,
			bundle.BudgetReport.ApproxTokenEstimate, bundle.BudgetReport.BudgetSufficient,
			bundle.BudgetReport.CacheHits, bundle.BudgetReport.CacheHits+bundle.BudgetReport.CacheMisses,
			bundle.BudgetReport.PrepDuration)
		return ExitOK

	default:
		fmt.Fprintf(stderr, "praxis tool: subcomando desconhecido %q\n", sub)
		return ExitUsage
	}
}

func writeToolHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis tool <subcomando> [opções]

Subcomandos:
  list     Lista todas as ferramentas determinísticas registradas no catálogo
  show     Exibe schema, permissões, cache e proveniência de uma ferramenta (-id)
  run      Executa uma ferramenta determinística registrada (-id, -repo, -input)
  context  Constrói um ContextBundle determinístico com orçamento e cache (-project, -repo, -scope)
`)
}
