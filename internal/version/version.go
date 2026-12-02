// Package version centraliza os metadados de versão e build do binário Praxis.
package version

import (
	"fmt"
	"runtime"
)

// Variáveis injetáveis em tempo de compilação via -ldflags.
var (
	Version   = "0.1.0-dev"
	Commit    = "none"
	BuildTime = "unknown"
)

// Info representa os metadados estruturados da versão em execução.
type Info struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	BuildTime string `json:"build_time"`
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
}

// Current retorna uma cópia imutável das informações de build e runtime atuais.
func Current() Info {
	return Info{
		Name:      "praxis",
		Version:   Version,
		Commit:    Commit,
		BuildTime: BuildTime,
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}

// String formata os metadados de versão para leitura humana na CLI.
func (i Info) String() string {
	return fmt.Sprintf(
		"%s %s (commit: %s, built: %s, go: %s, platform: %s/%s)",
		i.Name,
		i.Version,
		i.Commit,
		i.BuildTime,
		i.GoVersion,
		i.OS,
		i.Arch,
	)
}

// Short formata a versão e o commit em formato compacto.
func (i Info) Short() string {
	return fmt.Sprintf("%s@%s", i.Version, i.Commit)
}
