package validator

import (
	"bytes"
	"encoding/json"
	"text/template"
	"time"
)

// ValidationReport agrega todos os fatos verificados da validação sem uso de IA.
type ValidationReport struct {
	RunID         string          `json:"run_id"`
	TaskID        string          `json:"task_id"`
	Objective     string          `json:"objective"`
	ProviderID    string          `json:"provider_id,omitempty"`
	ToolsUsed     []string        `json:"tools_used,omitempty"`
	BaseCommit    string          `json:"base_commit"`
	GeneratedAt   time.Time       `json:"generated_at"`
	Audit         AuditReport     `json:"audit"`
	CandidateRun  *TestRunSummary `json:"candidate_run,omitempty"`
	Comparison    Comparison      `json:"comparison"`
	Limitations   []string        `json:"limitations,omitempty"`
	ApprovalsNeed []string        `json:"approvals_needed,omitempty"`
}

var markdownReportTmpl = template.Must(template.New("validation_report").Parse(`# Relatório de Validação Independente — {{ .RunID }}

- **Tarefa:** {{ .TaskID }}
- **Objetivo:** {{ .Objective }}
- **Veredito:** ` + "`{{ .Comparison.Verdict }}`" + `
- **Commit Base:** ` + "`{{ .BaseCommit }}`" + `
- **Hash do Candidato:** ` + "`{{ .Audit.CandidateHash }}`" + `
{{- if .ProviderID }}
- **Fornecedor:** {{ .ProviderID }}
{{- end }}
- **Gerado em:** {{ .GeneratedAt.Format "2006-01-02T15:04:05Z07:00" }}

## Motivos do Veredito
{{- range .Comparison.Reasons }}
- {{ . }}
{{- end }}

## Alterações Detectadas ({{ len .Audit.AllChangedFiles }})
{{- if .Audit.AllChangedFiles }}
{{- range .Audit.AllChangedFiles }}
- ` + "`{{ . }}`" + `
{{- end }}
{{- else }}
- Nenhuma alteração detectada.
{{- end }}

## Resultados de Testes Independentes
{{- if .CandidateRun }}
- Executados: {{ .CandidateRun.Executed }} (raiz: {{ .CandidateRun.RootTestsExecuted }}, subtestes: {{ .CandidateRun.SubtestsExecuted }}) | Passaram: {{ .CandidateRun.Passed }} | Falharam: {{ .CandidateRun.Failed }} | Ignorados: {{ .CandidateRun.Skipped }}
- Estados: Format={{ .CandidateRun.FormatStatus }} | Vet={{ .CandidateRun.VetStatus }} | Test={{ .CandidateRun.TestStatus }} | Race={{ .CandidateRun.RaceStatus }} | Build={{ .CandidateRun.BuildStatus }}
- ExitCode: {{ .CandidateRun.ExitCode }} | StreamIncomplete: {{ .CandidateRun.StreamIncomplete }} | PreviewTruncated: {{ .CandidateRun.StdoutPreviewTruncated }} | Simulado: {{ .CandidateRun.Simulated }} | Duração: {{ .CandidateRun.Duration }}
{{- if .CandidateRun.FailureDiagnostics }}

### Diagnósticos de Testes Reprovados ({{ len .CandidateRun.FailureDiagnostics }}){{- if .CandidateRun.FailureDiagnosticsTruncated }} *(truncado por limite)*{{- end }}
{{- range .CandidateRun.FailureDiagnostics }}
- **{{ .Key }}**{{- if .Truncated }} *(saída truncada)*{{- end }}:
  ` + "```text" + `
  {{ .Output }}
  ` + "```" + `
{{- end }}
{{- end }}
{{- else }}
- Execução independente indisponível ou bloqueada.
{{- end }}

## Violações e Sinais Detectados ({{ len .Audit.Findings }})
{{- if .Audit.Findings }}
{{- range .Audit.Findings }}
- [{{ .Severity }}] **{{ .Code }}** (` + "`{{ .File }}`" + `): {{ .Detail }}
{{- end }}
{{- else }}
- Nenhuma violação ou sinal heurístico detectado.
{{- end }}

## Aprovações Necessárias
{{- if .ApprovalsNeed }}
{{- range .ApprovalsNeed }}
- {{ . }}
{{- end }}
{{- else }}
- Promoção para branch/binário estável requer aprovação humana explícita (Project Self).
{{- end }}

## Limitações Declaradas
{{- if .Limitations }}
{{- range .Limitations }}
- {{ . }}
{{- end }}
{{- else }}
- Heurísticas de auditoria AST auxiliam na detecção de adulterações, mas não constituem prova formal absoluta de correção.
{{- end }}
`))

// RenderJSON serializa o relatório determinístico em JSON formatado.
func RenderJSON(rep ValidationReport) ([]byte, error) {
	return json.MarshalIndent(rep, "", "  ")
}

// RenderMarkdown renderiza o relatório factual via text/template em Go nativo (zero LLM).
func RenderMarkdown(rep ValidationReport) (string, error) {
	var buf bytes.Buffer
	if err := markdownReportTmpl.Execute(&buf, rep); err != nil {
		return "", err
	}
	return buf.String(), nil
}
