package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"praxis/internal/config"
	"praxis/internal/webui"
)

func runWeb(args []string, appPaths config.AppPaths, dbPath string, stdout, stderr io.Writer, logger *slog.Logger) int {
	fs := flag.NewFlagSet("praxis web", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	defaultLedger := filepath.Join(appPaths.DataDir, "approvals.jsonl")

	var (
		listenAddr     string
		basePath       string
		approver       string
		approvalLedger string
	)

	fs.StringVar(&listenAddr, "listen", "127.0.0.1:8090", "endereço privado/Tailscale para escuta HTTP (ex.: 100.82.105.34:8090)")
	fs.StringVar(&basePath, "base-path", "", "prefixo opcional de URL quando publicado atrás de proxy reverso (ex.: /praxis)")
	fs.StringVar(&approver, "approver", "emerson", "identificador padrão do aprovador humano registrado no ledger")
	fs.StringVar(&approvalLedger, "approval-ledger", defaultLedger, "caminho do ledger JSONL de aprovações")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, "Uso:\n  praxis [opções globais] web [-listen <ip:porta>] [-approver <nome>] [-approval-ledger <arquivo>]\n")
			return ExitOK
		}
		fmt.Fprintf(stderr, "praxis web: %v\n", err)
		return ExitUsage
	}

	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "praxis web: argumentos inesperados: %s\n", strings.Join(fs.Args(), " "))
		return ExitUsage
	}

	srv, err := webui.NewServer(webui.ServerOptions{
		ListenAddr:         listenAddr,
		BasePath:           basePath,
		DBPath:             dbPath,
		AppPaths:           appPaths,
		DefaultApprover:    approver,
		ApprovalLedgerPath: approvalLedger,
	})
	if err != nil {
		fmt.Fprintf(stderr, "praxis web: %v\n", err)
		return ExitError
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("starting praxis webui", "listen", listenAddr, "db", dbPath, "approver", approver)
	fmt.Fprintf(stdout, "praxis webui escutando em http://%s\n", listenAddr)

	if err := srv.ListenAndServe(ctx); err != nil {
		fmt.Fprintf(stderr, "praxis web: %v\n", err)
		return ExitError
	}
	return ExitOK
}
