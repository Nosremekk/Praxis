package main

import (
	"io"
	"os"

	"praxis/internal/cli"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv))
}

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	return cli.Run(args, stdout, stderr, getenv)
}
