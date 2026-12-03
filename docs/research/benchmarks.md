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
  - **Aprovação humana:** `approved_by: vini`, `approval_hash: 470a0e3a12c0f129d802c31be3054b5455f362f76f196c24c7b3a2474e74d492`, registrada em ledger persistente (`0600`) em `~/.local/share/praxis/approvals/promotion-ledger.json`.
  - **Commit promovido na `main`:** `7fd2d17503f5e5bbc506c6d3fb88abc3c6eb7256` (`feat(version): add Info.Short and TestInfoShort`, com todos os trailers de proveniência verificados; testes pós-promoção `3/3` aprovados e compilação aprovada).
  - **Evidências preservadas (armazenamento privado fora do Git, SHA-256 verificados antes e depois da cópia):** `~/.local/share/praxis/evidence-archive/phase-1.5-first-real-cycle/`.

### Fase 1.6D / 1.6E — Primeira Contribuição Documental Real em Projeto Externo (INAOMI / GameMaker) — `[CONCLUÍDA E PROMOVIDA]`
Evidências reais arquivadas fora do Git em `~/.local/share/praxis/evidence-archive/phase-1.6-first-external-cycle/` (supervisor commit `704e315`, baseline INAOMI `fbd89381921067206ab66dbc0e92516f91207e02`, manifesto histórico `344e7ac5c9295a60530b0310a61aafed820c096c2484ca18267de61d82526be0`):
- **Projeto / Escopo:** `inaomi` (2.144 arquivos rastreados, `63.799.466` bytes), perfil `documentation`, escopo exclusivo `docs/architecture.md` (6 seções obrigatórias + título H1).
- **Fornecedor / Backend:** `antigravity-cli` (`1.5.22`), `podman_rootless` (`5.8.9`), modelo solicitado `gemini-4-carbon-high` (esforço omitido; `--mode accept-edits`, `--sandbox`, `--settings '{"useG1Credits":false}'`, timeout `600s`).
- **Resultado da inferência:** `provider_status: SUCCESS`, `workspace_state: modified`, `docs/architecture.md` criado com **42.916 bytes / 204 linhas**, **55 referências verificadas** e **146 links locais verificados**, rejeitado exclusivamente por 3 strings literais de metadados `.yyp`/`.yy` formatadas em crases (`folders/Rooms/inicio.yy`, `rooms/rm_frase_inicio/RoomCreationCode.gml`, `rooms/rm_1_praia/RoomCreationCode.gml`).
- **Métricas observadas (separando consumo reportado, duração e recursos):**
  - **Duração total externa:** `9min21s` (`561s`) | **Validação documental independente:** `309,13 ms`.
  - **Tokens brutos reportados pelo fornecedor:** `total_tokens: 411919` | `cache_read_tokens: 2954494` *(mesmas ressalvas metodológicas: não presumir economia financeira ou de cota proporcional, nem subtrair `cache_read_tokens` de `total_tokens`)*.
  - **Memória:** RSS do processo supervisor `praxis` não captura o consumo agregado interno do container Podman (`consumo agregado do container permanece desconhecido` quando cgroup memory peak não é exposto).
- **Curadoria determinística e promoção externa concluída (Fase 1.6E / 1.7, `0` novas inferências, `0` novos tokens):**
  - Candidato derivado `inaomi-doc-004-curated` com ajuste mínimo em 2 linhas (crases → aspas nas 3 strings de metadados virtuais/ausentes), preservando integralmente o conteúdo arquitetural original.
  - Validação independente: `verdict: approved_technical`, `files_checked: 1`, `references_verified: 55`, `local_links_verified: 147`, `violations_count: 0`, manifesto `84b7c12515528ce82d04227982f3eb643a2bbe7644a8ae493fa3b20ac226ebf9`, candidato `8bab0a08895fa624d757e563d0853c30d4abd560608c584a2ebe51fee1230f4e`, `diff_sha256: a42880c6f6f3c7df6db62cec57eaa024a769afd9314e62d4899650cbc1e652c0`.
  - **Promoção supervisionada concluída no INAOMI:** commit `5fad679291d4cc3329d2a27940c22c8386273a3b` (`docs(inaomi): add technical architecture documentation`), `docs/architecture.md` SHA-256 `d73e5a58a29fd5c563eb8f96bf2dacb101486fcd2ba74f158fccdeff9a590257`, `Praxis-Approval-Hash: f54a1bc2d9c73dae50f7734fa3b23319d83168831e0d88172abeb6ed2613f7e0`, repositório INAOMI íntegro e limpo.
- **Prioridades futuras registradas a partir desta evidência:**
  1. **Preparação determinística de contexto** pré-inferência (síntese estrutural via ferramentas Go) para reduzir leituras exploratórias repetidas e o volume de tokens/cache em repositórios médios e grandes.
  2. **Recuperação determinística e curadoria supervisionada de contribuições** sem novas inferências quando o artefato gerado falha apenas por pequenos ajustes verificáveis.

### Fase 2.1 — Benchmarks Determinísticos de Preparação de Contexto e Cache Local (`TestPhase21MultiLanguage_AndBenchmarks`)
Medições reais executadas localmente (`go test -v -count=1 ./internal/tools -run TestPhase21MultiLanguage_AndBenchmarks`) sobre três fixtures descartáveis (Go, Python e GameMaker sintético — **zero inferências reais de IA**, **zero acesso a repositórios privados**):

| Fixture | Inventário Git | Prep. Fria (cache miss) | Prep. Quente (cache hit) | Bytes Brutos do Repo | Bytes do `ContextBundle` | Redução de Bytes | Arquivos Incluídos / Omitidos | Heap Alloc | `BundleHash` (frio == quente) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Go (`bench-go`) | `13,23 ms` | `15,63 ms` | `0,40 ms` | `16.249 B` | `2.435 B` | `85,0%` | `4 / 1` | `1.776 KiB` | `15598e7e028c9fa2` (idêntico) |
| Python (`bench-py`) | `12,73 ms` | `32,55 ms` | `0,40 ms` | `12.200 B` | `2.398 B` | `80,3%` | `4 / 1` | `2.112 KiB` | `6722b927b990494d` (idêntico) |
| GameMaker sintético (`bench-gm`) | `14,62 ms` | `29,85 ms` | `1,22 ms` | `12.308 B` | `6.390 B` | `48,1%` | `12 / 2` | `2.689 KiB` | `a4215c934d784b59` (idêntico) |

> **Rigor epistemológico obrigatório (Fase 2.1):**
> - **Confirmado:** determinismo byte-a-byte (`BundleHash` idêntico entre execuções frias e quentes), aceleração do `ToolCache` local (`24x` a `81x` nas fixtures), isolamento de cache entre projetos, zero execução de código-alvo na análise AST Python (`python3 -I -S -B`) e redução mensurada em **bytes locais** (`is_provider_measurement: false`).
> - **Pendente:** o impacto real em **tokens reportados pelo fornecedor** e latência de inferência em projetos reais só poderá ser afirmado após experimentos controlados futuros com o provedor.

### Fase 2.2 — Observação Real de Metadados do Antigravity CLI (`1.5.22`, zero inferência)
Consulta direta exclusivamente de metadados executada em `2026-12-02` (`num_turns: 0`, `duration_seconds: 0`, todos os contadores de tokens `0`):
- **`agy models`:** retornou **20 identificadores** (`gemini-4-neon-{high,xhigh,medium,low}`, `gemini-4-carbon-{medium,high,low}`, `gemini-4-hydrogen-{high,xhigh,medium,low}`, `gemini-pro-orchestrator{-neon,,-argon}`, `claude-opus-5-5-{low,medium,high}`, `claude-sonnet-5-5-{low,medium,high}`). Presença na listagem é classificada como `account_available` com confiança `none` (nunca confirmação operacional).
- **`agy usage --json`:** retornou JSON estruturado em `command.data.groups[].buckets[]` com **2 grupos de cota compartilhada**:
  - `Gemini Models`: `weekly` (`28,2%` restante, reset `2026-12-08T11:18:41Z`) e `5h` (`30,0%` restante, reset `2026-12-02T22:34:28Z`).
  - `Claude and GPT models`: `weekly` (`0%` esgotado, reset `2026-12-06T17:42:47Z`) e `5h` (`disabled: true`, `remaining_fraction: 1` — janela 5h desativada enquanto o limite semanal permanece esgotado).
- **Campos ausentes preservados como desconhecidos (`null`):** limites absolutos (`absolute_limit`) e consumo absoluto (`observed_usage`) não são fornecidos por `agy usage --json` e não são estimados nem convertidos a partir de tokens.

### Fase 2.3 — Validação Determinística de Planejamento, Materialização e Demonstração Operacional (`TestPhase23_OperationalDemoAndEndToEndPlanExecution`)
Execução ponta a ponta em repositório Git descartável (`zero` inferências reais, `zero` alterações em projetos reais):
- **Objetivo de alto nível:** `"Investigar problemas de desempenho, implementar melhorias justificadas por medições e validar ausência de regressões."`
- **Decomposição determinística (`performance_investigation`):** 4 subtarefas em DAG (`st-1-inventory` [T0] → `st-2-symbols` [T0] → `st-3-optimize` [T3, prompt gerado automaticamente via `praxis.prompt.v1`, modelo roteado `gemini-4-carbon-high`] → `st-4-diff-check` [T0]).
- **Desfecho observado (`0,28s` total em modo simulado):** 2 tarefas determinísticas `succeeded`, 1 candidata simulada validada em `awaiting_approval` (repositório principal intacto, zero promoção automática) e 1 tarefa dependente bloqueada *fail-closed* (`intermediate_candidate_not_integrated`) aguardando integração humana. Drift artificial de `HEAD` bloqueado *fail-closed* com `baseline_mismatch`.

### Fase 2.4 — Demonstração Simulada de Madrugada Completa (`TestPhase24_OvernightOperationalDemoEndToEnd`)
Execução ponta a ponta em projeto descartável sob a configuração proposta (`America/Sao_Paulo`, `23:00`–`07:00`, reserva `10%`, `max_ai_calls=10`, `concurrency=1`, `profile=overnight`, `paid_fallback=false`, `automatic_ai_retry=false`, `deterministic_recovery=true`, **zero inferências reais**):
- **Ciclo completo validado (`0,28s`):** cadastro de projeto e concessão limitada, planejamento e materialização, execução de ferramentas determinísticas + agente simulado + validação independente, simulação separada de integração local autorizada avançando `plan_lineage` e desbloqueando a etapa dependente (`st-4-diff-check`), pausa por cota (`5% < 10%`), reinicialização e retomada após nova observação (`85%`), encerramento da janela (`07:30 SP`), relatório matinal consolidado (JSON e Markdown) e revogação da concessão.
- **Proteção contra crash e rotação de binário:** verificado em testes determinísticos que reservas ativas durante queda passam a `uncertain_consumed` (sem liberação automática) e mudança de SHA-256 do executável do provedor suspende novas inferências exigindo revalidação e reautorização.

---

## 2. Como Reproduzir Benchmarks Go (Fase 1.4)

```bash
go test -bench=. -benchmem -run=^$ ./internal/bench
```

Compara apenas execuções equivalentes sob condições comparáveis (mesmo hardware, perfil de carga e versão de Go).
