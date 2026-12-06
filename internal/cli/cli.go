// Package cli implementa o despacho determinístico dos comandos iniciais do Praxis.
package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"praxis/internal/config"
	"praxis/internal/logging"
	"praxis/internal/version"
)

const (
	ExitOK    = 0
	ExitError = 1
	ExitUsage = 2
)

// Run executa a CLI com dependências injetadas para facilitar testes determinísticos.
func Run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	fs := flag.NewFlagSet("praxis", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		configPath  string
		dbPath      string
		logLevel    string
		logFormat   string
		showVersion bool
	)

	fs.StringVar(&configPath, "config", "", "caminho opcional para arquivo JSON de configuração")
	fs.StringVar(&dbPath, "db", "", "caminho opcional para o banco SQLite (padrão: <data_dir>/praxis.db)")
	fs.StringVar(&logLevel, "log-level", "", "nível de log (debug, info, warn, error)")
	fs.StringVar(&logFormat, "log-format", "", "formato de log (text, json)")
	fs.BoolVar(&showVersion, "version", false, "exibe informações de versão e encerra")
	fs.BoolVar(&showVersion, "v", false, "atalho para -version")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeGeneralHelp(stdout)
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis: %v\n\nExecute 'praxis help' para instruções de uso.\n", err)
		return ExitUsage
	}

	cfg, err := config.Load(configPath, getenv)
	if err != nil {
		fmt.Fprintf(stderr, "praxis: %v\n", err)
		return ExitUsage
	}

	if strings.TrimSpace(logLevel) != "" {
		cfg.LogLevel = logLevel
	}
	if strings.TrimSpace(logFormat) != "" {
		cfg.LogFormat = logFormat
	}

	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(stderr, "praxis: %v\n", err)
		return ExitUsage
	}

	logger, err := logging.New(stderr, cfg.LogLevel, cfg.LogFormat)
	if err != nil {
		fmt.Fprintf(stderr, "praxis: %v\n", err)
		return ExitUsage
	}

	remaining := fs.Args()

	if showVersion {
		if len(remaining) > 0 {
			fmt.Fprintf(stderr, "praxis: argumentos inesperados junto a -version: %v\n", strings.Join(remaining, " "))
			return ExitUsage
		}
		return runVersion(nil, stdout, stderr, logger)
	}

	if len(remaining) == 0 {
		writeGeneralHelp(stdout)
		return ExitOK
	}

	subcmd := remaining[0]
	subargs := remaining[1:]

	appPaths := config.ResolveAppPaths(cfg, getenv)
	if strings.TrimSpace(dbPath) == "" {
		dbPath = appPaths.DBPath
	}

	switch subcmd {
	case "help":
		return runHelp(subargs, stdout, stderr, logger)
	case "version":
		return runVersion(subargs, stdout, stderr, logger)
	case "demo":
		return runDemo(subargs, stdout, stderr, logger)
	case "demo-persistent":
		return runDemoPersistent(subargs, stdout, stderr)
	case "demo-validate":
		return runDemoValidate(subargs, stdout, stderr)
	case "demo-self":
		return runDemoSelf(subargs, stdout, stderr)
	case "confinement-test":
		return runConfinementTest(subargs, stdout, stderr)
	case "project":
		return runProject(subargs, dbPath, stdout, stderr, logger)
	case "task":
		return runTask(subargs, dbPath, stdout, stderr, logger)
	case "queue":
		return runQueue(subargs, appPaths, dbPath, stdout, stderr)
	case "tool":
		return runTool(subargs, appPaths, stdout, stderr)
	case "provider":
		return runProvider(subargs, dbPath, stdout, stderr)
	case "model":
		return runModel(subargs, dbPath, stdout, stderr)
	case "quota":
		return runQuota(subargs, dbPath, stdout, stderr)
	case "plan":
		return runPlan(subargs, appPaths, dbPath, stdout, stderr)
	case "grant":
		return runGrant(subargs, dbPath, stdout, stderr)
	case "schedule":
		return runSchedule(subargs, appPaths, dbPath, stdout, stderr)
	case "report":
		return runReport(subargs, dbPath, stdout, stderr)
	case "recover":
		return runRecover(subargs, dbPath, stdout, stderr, logger)
	case "isolation":
		return runIsolation(subargs, stdout, stderr)
	case "provider-experiment":
		return runProviderExperiment(subargs, stdout, stderr)
	case "self-contribute":
		return runSelfContribute(subargs, stdout, stderr)
	case "contribute":
		return runContribute(subargs, stdout, stderr)
	case "inventory":
		return runInventory(subargs, stdout, stderr)
	case "self-revalidate":
		return runSelfRevalidate(subargs, stdout, stderr)
	case "self-promote":
		return runSelfPromote(subargs, appPaths, dbPath, stdout, stderr)
	case "web":
		return runWeb(subargs, appPaths, dbPath, stdout, stderr, logger)
	default:
		logger.Debug("unknown subcommand", "command", subcmd)
		fmt.Fprintf(stderr, "praxis: comando desconhecido %q\n\nExecute 'praxis help' para listar os comandos disponíveis.\n", subcmd)
		return ExitUsage
	}
}

func runHelp(args []string, stdout, stderr io.Writer, logger *slog.Logger) int {
	if len(args) == 0 {
		logger.Debug("displaying general help")
		writeGeneralHelp(stdout)
		return ExitOK
	}

	if len(args) > 1 {
		fmt.Fprintf(stderr, "praxis help: informe no máximo um comando (recebido: %d)\n", len(args))
		return ExitUsage
	}

	topic := args[0]
	switch topic {
	case "-h", "--help", "help":
		logger.Debug("displaying topic help", "topic", topic)
		writeHelpTopicHelp(stdout)
		return ExitOK
	case "version":
		logger.Debug("displaying topic help", "topic", topic)
		writeVersionTopicHelp(stdout)
		return ExitOK
	case "demo":
		logger.Debug("displaying topic help", "topic", topic)
		writeDemoTopicHelp(stdout)
		return ExitOK
	case "project":
		logger.Debug("displaying topic help", "topic", topic)
		writeProjectTopicHelp(stdout)
		return ExitOK
	case "task":
		logger.Debug("displaying topic help", "topic", topic)
		writeTaskTopicHelp(stdout)
		return ExitOK
	default:
		logger.Debug("unknown help topic", "topic", topic)
		fmt.Fprintf(stderr, "praxis help: tópico desconhecido %q\n", topic)
		return ExitUsage
	}
}

func runVersion(args []string, stdout, stderr io.Writer, logger *slog.Logger) int {
	fs := flag.NewFlagSet("praxis version", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "exibe metadados de versão em formato JSON")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeVersionTopicHelp(stdout)
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis version: %v\n", err)
		return ExitUsage
	}

	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "praxis version: argumentos inesperados: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}

	info := version.Current()
	logger.Debug("executing version command", "version", info.Version, "json", asJSON)

	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(info); err != nil {
			logger.Error("failed to encode version info", "error", err)
			return ExitError
		}
		return ExitOK
	}

	fmt.Fprintln(stdout, info.String())
	return ExitOK
}

func writeGeneralHelp(w io.Writer) {
	fmt.Fprint(w, `Praxis — Orquestrador autônomo de agentes de desenvolvimento de software

Uso:
  praxis [opções globais] <comando> [opções do comando]

Comandos disponíveis:
  help [comando]       Exibe instruções de uso gerais ou de um comando específico
  version              Exibe versão, revisão, runtime Go e plataforma
  project              Gerencia projetos autorizados (add, list, show, update, disable, enable)
  task                 Gerencia tarefas persistentes (add, list, show, cancel, retry)
  queue                Gerencia e executa a fila operacional SQLite (list, status, run)
  tool                 Catálogo de ferramentas determinísticas e ContextBuilder (list, show, run, context)
  provider             Descoberta somente leitura de metadados de provedores (list, refresh)
  model                Catálogo dinâmico de modelos e recomendação dry-run (list, show, history, recommend)
  quota                Observação somente leitura de cotas (status, refresh)
  plan                 Planejamento em DAG e materialização na fila (create, list, show, validate, approve, enqueue, status, cancel)
  grant                Concessões operacionais limitadas e revogáveis (create, list, show, revoke)
  schedule             Agendamento operacional com janelas e reserva de cota (configure, status, run, pause, resume)
  report               Relatórios matinais consolidados (daily, show)
  web                  Inicia o painel web privado de supervisão e aprovação
  inventory            Inventário determinístico somente leitura de repositório Git
  contribute           Execução supervisionada única em projeto externo (com -dry-run)
  self-revalidate      Revalidação determinística de candidato sem nova inferência
  self-promote         Promoção local supervisionada de candidato aprovado
  recover              Recupera com segurança tarefas interrompidas após reinicialização
  isolation            Verifica mecanismos reais de isolamento de processos Linux no host
  confinement-test     Executa suíte adversarial de confinamento Podman (aceita -json)
  provider-experiment  Executa experimento mínimo supervisionado via transporte CLI real
  self-contribute      Executa primeira contribuição real N2 no Project Self (com dry-run)
  demo                 Executa demonstração híbrida offline (ferramentas + provedor simulado)
  demo-persistent      Executa demonstração completa em SQLite descartável + worktree + authz
  demo-validate        Executa demonstração de validação independente, AST e evidências
  demo-self            Executa primeiro ciclo supervisionado do Project Self (cópia descartável)

Opções globais:
  -config <arquivo>       Caminho opcional para arquivo JSON de configuração
  -db <arquivo>           Caminho opcional para banco SQLite (padrão: <data_dir>/praxis.db)
  -log-level <nível>      Nível de log estruturado: debug, info, warn, error (padrão: info)
  -log-format <formato>   Formato de log estruturado: text, json (padrão: text)
  -v, -version            Exibe versão e encerra
  -h, -help               Exibe esta ajuda e encerra

Variáveis de ambiente suportadas:
  PRAXIS_LOG_LEVEL        Sobrescreve log_level da configuração
  PRAXIS_LOG_FORMAT       Sobrescreve log_format da configuração
  PRAXIS_WORKSPACE_DIR    Sobrescreve workspace_dir da configuração
  PRAXIS_DATA_DIR         Sobrescreve data_dir da configuração
`)
}

func writeHelpTopicHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis help [comando]

Exibe a documentação geral da CLI ou detalhes sobre um comando específico.
`)
}

func writeVersionTopicHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis version [-json]

Exibe os metadados de versão, commit, horário de build, versão do Go e arquitetura.

Opções:
  -json   Formata a saída como objeto JSON estruturado
`)
}
