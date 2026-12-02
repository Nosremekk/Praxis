# Benchmarks, Medições de Recursos e Validação de Ambiente

Este documento registra medições reproduzíveis separando explicitamente a origem (**proprietário em host Fedora** vs. **agente em sandbox**). Demonstrações distintas não devem ser comparadas diretamente como benchmarks equivalentes.

---

## 1. Referências Históricas Informativas

### Fase 1.2 — Medição do Proprietário (Host)
- **Cenário:** binário stdlib sem SQLite.
- **Pico RSS:** `3616 KiB`
- **Tamanho do binário:** `~4,2 MiB`
- **Tempo externo exibido:** `0,00 s` | **Exit code:** `0`

### Fase 1.3 — Medição do Agente (Sandbox Aninhado)
- **Cenário:** `demo-persistent` com `modernc.org/sqlite v1.64.0`.
- **Pico RSS (`demo-persistent`):** `11692 KiB`
- **Tamanho do binário:** `~12 MB`
- **Inicialização (`version`):** `2,82 ms`
- **Duração interna (`demo-persistent`):** `62,76 ms`

### Fase 1.3 — Validação Independente do Proprietário (Host Fedora Fora do Sandbox)
Evidências fornecidas diretamente pelo proprietário em execução real no Fedora:
- **Isolamento verificado funcionalmente no host:**
  - `setpgid`: `available=true`
  - **Bubblewrap `0.12.0`**: `functional=true`
  - `unshare`: `functional=true`
  - `systemd-run`: `functional=true`
  - `prlimit`: disponível em `/usr/bin/prlimit`
  - `user.max_user_namespaces`: `54994`
  - **Cgroups v2:** confirmado (`cgroup2fs`)
- **Demonstração `demo-persistent` no Fedora:**
  - Exit status: `0` (recuperação SQLite, criação/limpeza de worktree, execução determinística autorizada e bloqueio de ferramenta não autorizada reproduzidos com sucesso)
  - **Pico RSS:** `9672 KiB`
  - **Duração interna:** `49.12306 ms` | **Duração externa:** `0,05 s`
  - **Tamanho do binário:** `~12 MiB`
- **Ressalva obrigatória de segurança:** A disponibilidade funcional do Bubblewrap no host Fedora **não comprova confinamento completo**. Ainda devem ser validados experimentalmente os limites efetivos de acesso a arquivos, rede, processos, credenciais e diretórios protegidos.

### Fase 1.5A — Validação Real do Proprietário no Host Fedora
Evidências fornecidas diretamente pelo proprietário fora do sandbox aninhado:
- **`praxis confinement-test`:** **11/11 checks `passed`** (`workspace_read_allowed`, `workspace_write_allowed`, `outside_private_sentinel_read_blocked`, `outside_write_blocked`, `supervisor_policy_write_blocked`, `supervisor_evidence_write_blocked`, `supervisor_socket_access_blocked`, `fake_credentials_blocked`, `network_isolation_blocked`, `descendant_process_termination`, `resource_limits_available`). *Ressalva:* `resource_limits_available` comprova disponibilidade de `prlimit`/`systemd-run`, não aplicação efetiva de limites de CPU/RAM.
- **`praxis demo-self` (com `bwrap` real, `simulated=false`):**
  - Fase 1.5A: duração `5.270903923s` | pico RSS `293560 KiB` | CPU média `732%` | binário `~15 MiB` | exit `0`
  - Fase 1.5B (com `GOMODCACHE` `--ro-bind`, todos os 4 comandos Go passando com exit `0` dentro do `bwrap`): duração `49.243729581s` (`gofmt` `17.8ms`, `go vet` `13.84s`, `go test -json` `22.44s`, `go build` `~12.86s`) | pico RSS `758880 KiB` | CPU média `517%` | binário `~15 MiB`.
  - Fase 1.5B.1 (encerramento definitivo do Project Self com parser incremental NDJSON e estados explícitos):
    - Status: `completed` | Candidate: `awaiting_approval` | Verdict: `approved_technical` | `simulated=false` | `findings=0`
    - Motivo: `independent validation passed with zero objective violations` | Autorização: `N2` | Aprovação humana: não emitida (não promovido automaticamente)
    - Baseline: commit `75b9b03d`, `tests_ast=46` | Manifest hash: `15aff9c12af5` | Candidato: `Info.Short()` + `TestInfoShort` em `internal/version/` (implementação simulada, validação independente real)
    - Duração: `49.42807686s` | Pico RSS: `766408 KiB` | CPU média: `517%` | Swap: `0` | Exit status: `0`
    - Origem das evidências: `/tmp/praxis-self-demo-2165337803/evidence/val-self-task-001-1796142790584335353` *(nota: diretório temporário em `/tmp` não estava mais presente no host no momento da auditoria da Fase 1.5B.2; garantias determinísticas correspondentes confirmadas no código-fonte e na suíte de testes)*.
  - *Nota de atribuição de custo:* os picos de `~759–766 MiB` e `~49.2–49.4s` refletem o custo dos subprocessos de compilação/linking do toolchain Go (`go vet`, `go test`, `go build`) compilando o repositório inteiro com `modernc.org/sqlite` a partir de `GOCACHE` vazio dentro do `/tmp` efêmero do `bwrap` — não o consumo do processo Praxis nem do parser incremental.

### Fase 1.5B.3 — Primeira Inferência Real Supervisionada (Host Fedora)
Evidência real inspecionada diretamente em `/tmp/praxis-real-exp-1724475466/experiment-report.json` (executada pelo proprietário via `praxis provider-experiment`):
- **Fornecedor / Transporte:** `antigravity-cli` (`agy 1.5.21`, `TransportCLI`, `--print=<prompt>`, `--output-format json`, `--sandbox`, `--settings '{"useG1Credits":false}'`)
- **Modelo solicitado:** `gemini-4-hydrogen-low` | **Modelo observado no retorno:** `unknown` *(o schema JSON retornado não inclui campo de modelo)*
- **Resultado:** `PRAXIS_OK` | `status: "SUCCESS"` | `outcome: "succeeded"` | `exit_code: 0` | `simulated: false`
- **Duração total observada pelo Praxis:** `5.388432735s` | **Duração reportada pelo `agy`:** `1.651155307s` | **Turnos:** `1`
- **Consumo de tokens observado (primeira observação empírica — não é custo fixo universal):**
  - `input_tokens`: `10805` | `output_tokens`: `38` | `thinking_tokens`: `32` | `cache_read_tokens`: `0` | `total_tokens`: `10843` *(nota: `10805 + 38 = 10843`; não somar `thinking_tokens` novamente ao `total_tokens` reportado pelo fornecedor)*
- **Honestidade das evidências:** `workspace_clean: true`, `tool_invocations_observed: "unknown"`, `no_edit_tools_executed_state: "unknown"`, `settings.confirmed_externally: "unknown"`, `all_criteria_met: false` *(comunicação real validada, mas modelo observado, telemetria de ferramentas e confirmação financeira externa permanecem incompletos)*.
- **Incompatibilidade real descoberta em `stderr`:** `warning: --mode plan has no effect while slash command expansion is disabled.`

### Fase 1.5G.3 — Primeira Inferência Real Confinada (`PodmanRootlessBackend`)
Evidência real inspecionada diretamente em `/tmp/praxis-confined-exp-1767440047/experiment-report.json` (commit informado pelo proprietário: `0cc32e8`, executado via `praxis provider-experiment -backend podman`):
- **Fornecedor / Transporte:** `antigravity-cli` (`agy 1.5.22`, `TransportCLI`, `--mode plan`, `--sandbox`, sem `--disable-slash-commands`, `--settings '{"useG1Credits":false}'`)
- **Backend / Imagem:** `podman_rootless`, `localhost/praxis-antigravity-agent:bookworm-slim` (`sha256:31d245c206114c2e3a12b6f7e1987194b5049204f28df57a2257fd5d68bad76e`), rede `pasta`, `1536 MiB / 256 PIDs / 1.5 CPU`
- **Modelo solicitado:** `gemini-4-hydrogen-low` | **Modelo observado:** `unknown`
- **Resultado:** `PRAXIS_OK` | `status: "SUCCESS"` | `exit_code: 0` | `workspace_clean: true` | `container_cleaned_up: true` | `oom_killed: false` | `all_criteria_met: false`
- **Duração total observada pelo Praxis:** `5.684161553s` | **Duração reportada pelo `agy`:** `1.839263056s` | **Turnos:** `1`
- **Consumo de tokens observado:** `input_tokens: 11352` | `output_tokens: 66` | `thinking_tokens: 60` | `cache_read_tokens: 0` | `total_tokens: 11418`

#### Comparação Descritiva: Execução Nativa vs. Execução Confinada (`n = 1` por configuração)

| Métrica | Execução Nativa (Fase 1.5B.3) | Execução Confinada (Fase 1.5G.3) |
| :--- | :--- | :--- |
| Backend | `native` | `podman_rootless` |
| Versão `agy` | `1.5.21` | `1.5.22` |
| Flags divergentes | `--disable-slash-commands` ativo (`--mode plan` ignorado) | sem `--disable-slash-commands` (`--mode plan` efetivo) |
| Duração total | `5.388432735s` | `5.684161553s` |
| Duração do fornecedor | `1.651155307s` | `1.839263056s` |
| `input_tokens` | `10805` | `11352` |
| `output_tokens` | `38` | `66` |
| `thinking_tokens` | `32` | `60` |
| `cache_read_tokens` | `0` | `0` |
| `total_tokens` | `10843` | `11418` |

> **Nota metodológica obrigatória:** Esta tabela é estritamente descritiva. **Não atribuir causalidade ao Podman** pelas diferenças de duração ou tokens: as duas execuções utilizaram versões distintas do Antigravity CLI (`1.5.21` vs. `1.5.22`), configurações distintas (`--disable-slash-commands` e efetividade de `--mode plan`), latência de rede externa variável e representam apenas **uma amostra (`n = 1`) por configuração**.

### Fase 1.5G.5 — Primeira Contribuição Real de Código Confinada (`self-task-real-001`)
Evidências reais inspecionadas diretamente em `/tmp/praxis-self-real-1206288287/evidence/val-self-task-real-001-1796216103353448973/` (baseline commit `349e93d4161e77071fe55d5a7be7bb3209a2a669`, manifest hash `356cb619805b0376d24f201c5e8792aad47ae6660c44449afd2d8c4c944c77b6`) combinadas com a saída do comando informada pelo proprietário:
- **Fornecedor / Backend:** `antigravity-cli` (`1.5.22`), `podman_rootless`, `gemini-4-hydrogen-low`, `--mode accept-edits`, `--sandbox`, `--settings '{"useG1Credits":false}'`
- **Desfecho da execução:** `provider_status: SUCCESS`, `exit_code: 0`, `simulated: false`, `verdict: rejected` *(rejeitado exclusivamente por falso-negativo em `go test -race` no teste pré-existente `internal/cli/provider_experiment_test.go:159`, não por defeito no código produzido pelo agente; a falha no estágio `probe` está comprovada no `commands.log` original, enquanto `ETXTBSY` permanece uma hipótese técnica sustentada pelas circunstâncias, não um erro diretamente observado no log original)*
- **Durações observadas:**
  - Agente (container): `13.562544815s` | Fornecedor (`duration_seconds`): `10.296799804s`
  - Validação independente (`bwrap`): `1m30.80614088s` (`gofmt`: `24.58ms`, `go vet`: `14.95s`, `go test -json`: `22.63s`, `go test -race`: `40.27s`, `go build`: `12.94s`)
- **Consumo de tokens bruto reportado pelo fornecedor (primeira observação positiva de cache):**
  - `input_tokens`: `18288`
  - `output_tokens`: `605`
  - `thinking_tokens`: `140`
  - **`cache_read_tokens`: `21482`** *(primeira observação positiva de cache nos experimentos realizados)*
  - `total_tokens`: `18893`
- **Ressalvas metodológicas obrigatórias sobre `cache_read_tokens`:**
  - **Não assumir** economia financeira proporcional.
  - **Não assumir** redução equivalente de cotas.
  - **Não assumir** que `cache_read_tokens` deva ser subtraído de `total_tokens` (preservar integralmente os valores brutos reportados pelo fornecedor).
  - **Não assumir** que o cache foi necessariamente causado pela reutilização de uma sessão específica.

### Fase 1.5G.6 / 1.5G.7 — Recuperação Determinística e Aprovação Técnica do Primeiro Candidato Real
Histórico completo do primeiro ciclo real de desenvolvimento supervisionado (`self-task-real-001` → `self-task-real-001-reval`, **aguardando promoção humana; ainda não integrado à `main`**):
- **Implementação original:** produzida uma única vez por agente real (`antigravity-cli` `1.5.22`, `podman_rootless`, modelo solicitado `gemini-4-hydrogen-low`, modelo efetivamente observado `unknown`), alterando exclusivamente `internal/version/version.go` (`Info.Short()`) e `internal/version/version_test.go` (`TestInfoShort`), SHA-256 do diff `332a7ecbbed9cbe17b35e6355e03d825fcabcebea84905a27138f3d75e4cc39b`.
- **Rejeição histórica 1 (baseline `349e93d`, manifesto `356cb619805b...`):** `verdict: rejected`, `failure_class: validation_failure` — falha no teste pré-existente `internal/cli/provider_experiment_test.go:159` em `go test -race` (`1m30.8s`). Corrigida estabilidade de testes em `internal/cli` no commit `99c18b9`.
- **Rejeição histórica 2 (baseline `0baeb5a`, revalidação determinística 1, `0` novas inferências):** `verdict: rejected` — `185/186` testes aprovados (`TestInfoShort`, `gofmt`, `go vet`, `race` e `build` aprovados), 1 falha em `internal/provider::TestAntigravityCLI_ModeIgnoredWarningAndBlocking` (`1m39.3s`). Causa comprovada por reprodução direta dentro do Bubblewrap: corrida Linux `ETXTBSY` (`fork/exec .../fake-agy: text file busy`) em testes `t.Parallel()` que escrevem scripts temporários. Corrigida em `internal/provider` e `internal/isolation`, com preservação sanitizada de diagnósticos de falhas no parser incremental (commit `72c9fbc`).
- **Aprovação técnica final (baseline `72c9fbcc74ef6c5df58dbf16dfc1a0a453cc665a`, revalidação determinística 2, `0` novas inferências, `0` novos tokens):**
  - Evidências: `/tmp/praxis-self-reval-3150157939/evidence/val-self-task-real-001-reval-1796223794542748138`
  - Manifesto: `2d37063005ddb52f14122ea77394aa972e7f16e32431ec2c9be9b6d38adcec90`
  - Candidato: `2cf4e3e4518161b74646654ee8585038ad20e63c6fdd6812a4e206233ab909be`
  - **Veredito:** `approved_technical` | `candidate_status: awaiting_approval` | `human_approval: not_issued` | `simulated: false` | `historical_evidence_intact: true`
  - **Validação independente (`bwrap`):** `187/187` testes aprovados (87 raiz + 100 subtestes), 5/5 etapas aprovadas (`Format=passed | Vet=passed | Test=passed | Race=passed | Build=passed`), `0` findings.
  - **Desempenho observado (reportado pelo proprietário + relatório):** duração total `101.395s` (`1m41.277723568s` de validação), RSS máximo reportado `925236 KiB`.
- **Encerramento formal da Fase 1.5 — Primeira Promoção Supervisionada Concluída:**
  - **Baseline final revalidada:** `affbcbcdd69e5295f1c33ed6c0b61a86efcaa3ae` (revalidação determinística com `0` novas inferências e `0` novos tokens).
  - **Manifesto aprovado:** `98cb235dcbbc2e71555bfbb75230d24851f77bab37770b0f3d44b5201760e927` | **Candidate hash:** `210fb2a4764c91c552f03878c4dd00b4431bc183715cf0acdb2b275c05a31263` | **Veredito:** `approved_technical`.
  - **Aprovação humana:** `approved_by: vini`, `approval_hash: 470a0e3a12c0f129d802c31be3054b5455f362f76f196c24c7b3a2474e74d492`, registrada em ledger persistente (`0600`) em `/home/vini/.local/share/praxis/approvals/promotion-ledger.json`.
  - **Commit promovido na `main`:** `7fd2d17503f5e5bbc506c6d3fb88abc3c6eb7256` (`feat(version): add Info.Short and TestInfoShort`, com todos os trailers de proveniência verificados; testes pós-promoção `3/3` aprovados e compilação aprovada).
  - **Evidências preservadas (armazenamento privado fora do Git, SHA-256 verificados antes e depois da cópia):** `/home/vini/.local/share/praxis/evidence-archive/phase-1.5-first-real-cycle/`.

---

## 2. Como Reproduzir Benchmarks Go (Fase 1.4)

```bash
go test -bench=. -benchmem -run=^$ ./internal/bench
```

Compara apenas execuções equivalentes sob condições comparáveis (mesmo hardware, perfil de carga e versão de Go).
