# Relatório Consolidado da Fase 2 — Experimentos A, B e C, Limitações e Proposta `v0.1.0-alpha.1`

Este documento consolida os resultados factuais verificados diretamente nas evidências dos Experimentos A, B e C (arquivadas em armazenamento local privado `~/.local/share/praxis/evidence-archive/phase-2/` com inventário `SHA256SUMS.txt` sob permissões `0700`/`0600`), registra todas as limitações e débitos técnicos conhecidos e formaliza a proposta da primeira release alpha (`v0.1.0-alpha.1`).

---

## 1. Consolidação dos Experimentos Locais (Fedora, Podman Rootless + Bubblewrap)

### Experimento A — Execução Inteiramente Determinística (`exp-a`)
- **Objetivo:** validar o fluxo ponta a ponta da fila persistente SQLite sem nenhuma inferência de IA.
- **Resultado verificado nas evidências:**
  - Plano `plan-exp-a` materializado em 2 subtarefas determinísticas (`plan-exp-a--st-1-inventory`, `plan-exp-a--st-2-symbols`).
  - Ambas concluídas com `state=succeeded`, `operational_outcome=deterministic_succeeded`.
  - **Inferências de IA:** `0` | **Reservas de orçamento:** `0`.
  - Persistência confirmada após reinicialização do processo CLI.

### Experimento B — Contribuição Documental Real, Promoção Humana e Reconciliação (`exp-b`)
- **Objetivo:** validar execução real via fila persistente em projeto Go descartável (escopo `docs/architecture.md`, modelo `gemini-4-carbon-high`, autorização `N2`, promoção mediante aprovação humana).
- **Falhas intermediárias e correções derivadas:**
  1. `plan-exp-b--st-2-doc-write` (`praxis.prompt.v1`, `confirmed_consumed`): executou operacionalmente mas foi rejeitada legitimamente pelo validador independente com `[DOC_NO_CHANGES]`. Gerou a **Fase 2.5.2.1** (`PromptBuilder v2`, preservação de `prompt-*.txt` e `provider-response-*.json` mesmo em rejeição, escopo de leitura documental no `ContextBuilder` e rastreamento `planned_category` vs `effective_category`).
  2. `plan-exp-b-v2--st-2-doc-write` (`blocked / budget_exhausted`, `0` reservas criadas, `0` inferências): bloqueada corretamente pelo teto `max_ai_calls=1` da janela diária, evidenciando que o `-dry-run` não antecipava o bloqueio orçamentário. Corrigido com `CheckBudgetAvailability` no preflight (`37b4f88`).
  3. `plan-exp-b-v3--st-2-doc-write` (`failed / provider_failure`, `uncertain_consumed`): excedeu o timeout legado de `60s` (`1m0.47s`, `context deadline exceeded` em `backend_run`). Gerou a **Fase 2.5.2.2** (política T0–T4 configurável, separação de deadlines de startup/implementação/validação/encerramento e flag `-timeout`).
- **Resultado final verificado (`plan-exp-b-v4`):**
  - Timeout explícito de `10m` (`plan_override`), `praxis.prompt.v2`, `verdict=approved_technical` (execução real não simulada, reserva `confirmed_consumed`).
  - Promovido localmente pelo proprietário via `praxis self-promote`: commit `a0b2353034a4171d62ad310f3c22dd874fb633c1`, manifesto `c06a8ba012c60278c7f454c64295b82e161c5dc692e9fe7341c21f159b5b013d`.
  - Reconciliado criptograficamente após a **Fase 2.5.3** (`reconcile-plan-exp-b-v4--st-2-doc-write.json`): `state_synchronized=true`, `plan-exp-b-v4--st-2-doc-write` em `succeeded / promoted_local`, `plan_lineage` registrada e plano `plan-exp-b-v4` em `completed`.

### Experimento C — Execução Autônoma `unattended` pelo Scheduler + Promoção Automática N4 (`exp-c`)
- **Objetivo:** validar o ciclo completo autônomo local em projeto Go descartável (`internal/name/normalize.go` autorizado; `internal/name/normalize_test.go` com 10 testes de tabela protegido em `protected_scopes`), sem aprovações humanas intermediárias.
- **Resultado verificado diretamente nos artefatos de `exp-c`:**
  - Execução via `praxis schedule run -once -mode unattended` sob concessão `grant-exp-c-n4-001` (`N4`, `explicitly_authorized_auto_integration`, `paid_fallback=false`).
  - **Modelo solicitado:** `gemini-4-carbon-low` | **Modelo observado:** `unknown` (`identity_confirmed=false`).
  - **Categoria:** `planned_category=T2`, `effective_category=T2`.
  - **Duração total:** `1m53.169830828s` (`113,169830828s`; `provider_duration_ms=101001`).
  - **Tokens reportados pelo provedor:** `19.336` totais (`18.416` input + `920` output + `0` thinking) e `30.054` `cache_read_tokens` reportados separadamente (`token_usage_state=reported`).
  - **Validação independente (Bubblewrap offline):** `verdict=approved_technical`, `simulated=false`, `executed=11` (`1` root test `TestNormalizeName` + `10` subtestes protegidos aprovados, `0` falhas, `0` skips), `format=passed`, `vet=passed`, `test=passed`, `race=not_executed`, `build=not_executed`, nenhuma violação objetiva detectada.
  - **Integração automática N4:** commit `d2dac0d53ec82a53bfd1e72c43c8162f64a8d406` com proveniência `operational_grant:grant-exp-c-n4-001`.
  - **Estado persistente final:** tarefa `plan-exp-c--st-2-fix` em `succeeded / promoted_local_auto_n4`, plano `plan-exp-c` em `completed` (`2/2`), `1` reserva de chamada (`res-plan-exp-c--st-2-fix-1796307482718124531`) em `confirmed_consumed`.

---

## 2. Limitações Conhecidas e Débitos Técnicos (Registrados Sem Alteração Nesta Etapa)

1. **Identidade efetiva do modelo não confirmada pelo provedor:** o `antigravity-cli` não retorna de forma confiável o identificador do modelo efetivamente executado no payload JSON (`observed_model=unknown`, `identity_confirmed=false`).
2. **Observabilidade incompleta das ferramentas utilizadas pelo agente:** o resumo JSON do provedor não detalha invocações individuais de ferramentas internas (`tool_invocations_observed=unknown`, `no_edit_tools_executed_state=unknown`).
3. **Ausência de confirmação externa de faturamento:** a proteção financeira *fail-closed* é garantida por política local e ausência de chaves pagas, mas não há confirmação criptográfica externa do provedor de cobrança.
4. **Ausência de filtragem completa de egress:** o container rootless usa rede `pasta` isolada do loopback do host, mas sem firewall L3/L7 por domínio/IP de destino.
5. **Medição agregada de recursos por cgroups:** os limites por container existem, mas ainda é necessária coleta agregada contínua via cgroups v2 na VPS (Fase 3.0) para correlacionar consumo total com serviços coexistentes.
6. **Mensagens de aprovação manual inconsistentes em relatórios N4:** alguns textos de aviso/relatório herdados do modo supervisionado ainda sugerem aprovação humana manual mesmo em planos com política N4.
7. **Inclusão de testes protegidos somente leitura no contexto preparado:** em tarefas de código (`go`/`python`), `ContextBuilder` omite arquivos em `protected_scopes` (como `normalize_test.go`), o que protege a escrita mas pode obrigar o agente a lê-los via ferramenta nativa; há oportunidade futura de inclusão somente leitura explícita sem ampliar o escopo de escrita.
8. **Diferença entre hash do contexto preparado e hash do contexto de execução:** o `ContextBundle.BundleHash` gerado no planejamento pode divergir do recalculado em runtime (ex.: `59d632ef...` vs `e26d8c28...` em `exp-b-v4`) e precisa ser investigado em fase futura.
9. **Distinção entre tentativas de admissão, implementação e validação:** `Task.Attempts` contabiliza o claim antes dos gates de admissão/orçamento, consumindo `1/1` mesmo quando a tarefa é bloqueada antes de qualquer inferência.
10. **Políticas configuráveis de validação:** habilitar `go test -race` e `go build` por projeto/plano (hoje `race` e `build` permanecem `not_executed` no perfil Go padrão do ciclo da fila).
11. **Observações de cotas compartilhadas sem atribuição causal garantida:** buckets semanais/horários são compartilhados entre modelos do mesmo grupo e sessões externas da conta, sem atribuição causal exclusiva por tarefa do Praxis.
12. **Operação prolongada e múltiplas tarefas sequenciais ainda não comprovadas:** os experimentos locais validaram execuções unitárias supervisionadas e `unattended`; operação noturna contínua multi-tarefa será validada na Fase 3.0+.

---

## 3. Proposta de Release: `v0.1.0-alpha.1`

- **Compatibilidade de versionamento:** `internal/version/version.go` define `Version = "0.1.0-dev"` (injetável via `-ldflags`). A tag proposta `v0.1.0-alpha.1` segue SemVer e é totalmente compatível.
- **Escopo da release alpha:** primeira versão funcional do orquestrador local (Fases 1.0–2.6), com execução determinística prioritária, isolamento Podman rootless + Bubblewrap, validação independente, fila SQLite, planejamento DAG, concessões operacionais, deadlines configuráveis, reconciliação persistente e integração automática local N4 validada.
- **Status:** tag e GitHub Release **não criados**; aguardam autorização explícita posterior do proprietário.
