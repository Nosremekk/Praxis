package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"praxis/internal/tools"
)

func runInventory(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("praxis inventory", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		repoDir          string
		includeKeyHashes bool
		includeFiles     bool
		allowNonGit      bool
	)
	fs.StringVar(&repoDir, "repo", ".", "caminho do repositório Git alvo (inspeção somente leitura)")
	fs.BoolVar(&includeKeyHashes, "include-hashes", false, "calcula SHA-256 de arquivos estruturais (.yyp, .md)")
	fs.BoolVar(&includeFiles, "include-files", false, "inclui a lista completa de arquivos rastreados na saída JSON")
	fs.BoolVar(&allowNonGit, "allow-non-git", false, "permite inventário somente leitura por diretório caso .git ainda não exista")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			writeInventoryHelp(stdout)
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis inventory: %v\n", err)
		return ExitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "praxis inventory: argumentos inesperados: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}

	inv, err := tools.InspectGitRepository(context.Background(), tools.RepoInventoryOptions{
		RepoDir:          repoDir,
		IncludeKeyHashes: includeKeyHashes,
		IncludeFileList:  includeFiles,
		AllowNonGit:      allowNonGit,
	})
	if err != nil {
		fmt.Fprintf(stderr, "praxis inventory: %v\n", err)
		return ExitError
	}

	raw, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "praxis inventory: marshal: %v\n", err)
		return ExitError
	}
	_, _ = stdout.Write(append(raw, '\n'))
	return ExitOK
}

func writeInventoryHelp(w io.Writer) {
	fmt.Fprint(w, `Uso:
  praxis inventory [opções]

Executa inventário determinístico e somente leitura de um repositório Git
(sem executar código do projeto alvo e sem acessar arquivos fora da raiz Git).

Opções:
  -repo <dir>         Caminho do repositório Git alvo (padrão: .)
  -include-hashes     Calcula SHA-256 de arquivos estruturais (.yyp, .md)
  -include-files      Inclui a lista completa de arquivos rastreados no JSON
`)
}
