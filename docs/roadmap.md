# Roadmap Incremental do Projeto Praxis

Princípio central: **Deterministic by default. Artificial intelligence when necessary. Human supervision when indispensable.**

---

## Visão Geral das Fases

```mermaid
flowchart LR
    F10["Fases 1.0–1.5\nFundação & Project Self (Concluídas)"] --> F16["Fase 1.6 (Concluída)\nProjetos Externos & Perfil Documental"]
    F16 --> F17["Fase 1.7 (Concluída)\nPublicação Open Source"]
    F17 --> F20["Fases 2.0–2.6 (Concluídas)\nOrquestração Local, N4 & Alpha"]
    F20 --> F30["Fases 3.0–3.2 (Próxima)\nVPS 4 GB, Web UI & Rotina Noturna"]
```

---

## Fundação Concluída (Fases 1.0 a 1.6)

- **Fase 1.0 — Fundação `[CONCLUÍDA]`:** Arquitetura, ADRs, módulo Go (`stdlib`), CLI base, `log/slog`, `Makefile` e testes com `-race`.
- **Fase 1.1 — Contrato de Provedores `[CONCLUÍDA]`:** `internal/provider` agnóstico de fornecedor, proteção financeira *fail-closed* e transporte CLI oficial do Antigravity.
- **Fase 1.2 — Persistência e Fila `[CONCLUÍDA]`:** SQLite local (`modernc.org/sqlite`), projetos, tarefas, máquina de estados e recuperação após reinicialização.
- **Fase 1.3 — Isolamento e Segurança `[CONCLUÍDA]`:** `git worktree`, `PodmanRootlessBackend` (para agentes), Bubblewrap (para validação offline), `SelfGuard` e níveis de autorização N0–N2.
- **Fase 1.4 — Validação Independente `[CONCLUÍDA]`:** Baseline assinada, auditoria Git+AST, parser incremental NDJSON, armazenamento de evidências e relatórios factuais.
- **Fase 1.5 — Project Self Supervisionado `[CONCLUÍDA]`:** Primeira contribuição real do Antigravity CLI no próprio Praxis (`Info.Short()` + `TestInfoShort`) promovida na `main` no commit `7fd2d17503f5e5bbc506c6d3fb88abc3c6eb7256` com recuperação determinística e aprovação humana vinculada (evidências arquivadas em `~/.local/share/praxis/evidence-archive/phase-1.5-first-real-cycle/`).
- **Fase 1.6 — Projetos Externos e Perfil Documental `[CONCLUÍDA]`:**
  - **1.6A:** Validador independente Python (`unittest`/`pytest` offline em Bubblewrap, AST Python, virtualenv `:ro`).
  - **1.6B:** Generalização do ciclo supervisionado (`praxis contribute`), recuperação determinística e promoção supervisionada para projetos Git externos.
  - **1.6C–1.6E:** Perfil `documentation` (Markdown-only com verificação contra baseline Git), `praxis inventory`, preservação sanitizada de diagnósticos/respostas e primeira contribuição externa real promovida no INAOMI (`docs/architecture.md`, commit `5fad679291d4cc3329d2a27940c22c8386273a3b`, SHA-256 `d73e5a58a29fd5c563eb8f96bf2dacb101486fcd2ba74f158fccdeff9a590257`; evidências arquivadas em `~/.local/share/praxis/evidence-archive/phase-1.6-first-external-cycle/`).
- **Fase 1.7 — Encerramento da Fundação e Publicação `[CONCLUÍDA]`:** Auditoria pré-publicação, identidade pública (`README.md`, `LICENSE` MIT, `CONTRIBUTING.md`, `SECURITY.md`), CI determinístico no GitHub Actions e organização do roadmap operacional.

---

## Roadmap Operacional (MVP Local Concluído)

### Fase 2.0 — Cadastro Persistente de Projetos e Fila Operacional `[CONCLUÍDA]`
- Estrutura persistente seguindo XDG Base Directory Specification (`internal/config/dirs.go`), migração SQLite v3 (`internal/storage/sqlite.go`), CLI completo para projetos (`praxis project add|list|show|update|disable|enable`), tarefas (`praxis task add|list|show|cancel|retry`) e fila operacional (`praxis queue list|status|run [-once] [-dry-run] [-json]`) com claim atômico, concorrência máxima 1, respeito a dependências, recuperação pós-queda e integração com `selfcycle.RunCycle`.

### Fase 2.1 — Ferramentas Determinísticas Reutilizáveis e Preparação de Contexto `[CONCLUÍDA]`
- Catálogo fechado e auditável de ferramentas determinísticas em Go (`internal/tools`: `git.repo.inventory`, `git.history`, `git.diff.summary`, `fs.search`, `fs.read_range`, `go.symbols`, `python.symbols` via AST isolado sem executar código-alvo, `doc.references`, `gamemaker.inspect`), cache determinístico persistente isolado por projeto (`ToolCache` sob `0700`/`0600`), `ContextBuilder` agnóstico de fornecedor com orçamento explícito, redação de segredos e `BundleHash` canônico, CLI `praxis tool list|show|run|context` e integração pré-inferência em `praxis queue run`.

### Fase 2.2 — Descoberta Dinâmica de Modelos, Observação de Cotas e Seleção Determinística `[CONCLUÍDA]`
- Descoberta dinâmica somente de metadados (`ModelDiscoverer`, `QuotaObserver`, parsers reais para `agy models` e `agy usage --json`), catálogo SQLite v4 (`provider_snapshots`, `model_catalog`, `quota_observations`, `model_performance`, `selection_decisions`) preservando histórico de modelos removidos e eficiência por contribuição tecnicamente aprovada, classificação determinística `T0`–`T4`, perfis operacionais (`economy`, `balanced`, `performance`, `maximum_quality`, `overnight`), motor de seleção *fail-closed* (`internal/selector`), invalidação de `ToolCache` em working trees modificados, entrega verificável do `ContextBundle` ao implementador e CLI (`praxis provider|model|quota`).

### Fase 2.3 — Planejamento, Decomposição e Roteamento Operacional `[CONCLUÍDA]`
- Planos versionados em DAG (`internal/planner`, migração SQLite `v5` com `plans` e `plan_subtasks`), 9 templates determinísticos reutilizáveis, contrato agnóstico `AIPlanner` testado com provedor simulado, `PromptBuilder` versionado com separação confiável/não confiável e redação de segredos, deduplicação/agrupamento seguro, bootstrap supervisionado de evidências sobre modelos novos, materialização transacional e idempotente na fila, propagação de bloqueios por falha/candidato intermediário não integrado/drift de baseline e CLI `praxis plan create|list|show|validate|approve|enqueue|status|cancel`.

### Fase 2.4 — Execução Real pela Fila, Autorização Autônoma Controlada e Agendamento `[CONCLUÍDA]`
- Encerramento do MVP operacional: concessões persistentes limitadas e revogáveis (`internal/scheduler`, migração SQLite `v6`), reserva atômica de orçamento sobrevivente a crashes (`uncertain_consumed`), agendador com janelas atravessando a meia-noite (`23:00`–`07:00 America/Sao_Paulo`) e limites para VPS 4 GB, controle de reserva mínima/retomada de cotas, detecção de rotação de binário do provedor (`ProviderBinaryFingerprint`), `ProviderAIPlanner`, promoção local automática controlada (`N4` + `explicitly_authorized_auto_integration`), linhagem autorizada (`plan_lineage`), relatório matinal (texto/Markdown/JSON), CLI (`praxis grant|schedule|report`) e avaliação contratual/financeira registrada em `docs/research/contractual-compatibility.md`.

### Fases 2.5–2.6 — Validação Real Local (Experimentos A, B e C), Reconciliação e Encerramento da Fase 2 `[CONCLUÍDA]`
- Integração completa da fila real com `PodmanRootlessBackend`, emissão ativa de evidência de confinamento (`-verify-confinement`), `PromptBuilder v2`, preservação de prompts/respostas/telemetria, política configurável de timeouts `T0`–`T4` com deadlines separados, reconciliação criptográfica persistente (`self-promote -reconcile`) e validação real ponta a ponta nos Experimentos A (determinístico), B (documental supervisionado + promoção humana + reconciliação) e C (`unattended` + validação Go com 10 subtestes protegidos + auto-promoção local N4). Detalhes em `docs/operations/phase-2-experiments-report.md`.

### Fase 3.0 — Implantação Experimental na VPS `[EM ANDAMENTO]`
- **Fase 3.0.3.1 — Portabilidade Linux e Instalação Independente `[CONCLUÍDA]`:** suporte seguro a toolchains externos (`/opt/praxis/bin` + `PRAXIS_TRUSTED_BIN_DIRS`/`PRAXIS_TRUSTED_TOOLCHAIN_DIRS`) com validação canônica e montagens mínimas no Bubblewrap, identidade Git dedicada + rollback seguro de commit na promoção, portabilidade `dash`/`bash` nas fixtures JSON, detecção de ausência de SELinux no Podman 4.9.3 (Ubuntu 24.04 + AppArmor), propagação segura de `GOMAXPROCS` e diagnóstico explícito de CGO/`-race`.
- Operação contínua em VPS Linux `amd64` compartilhada (4 GB de RAM) com `systemd`/cgroups v2, limites estritos de CPU/RAM e serialização entre agente e validação pesada.

### Fase 3.1 — Interface Web e Relatórios `[PLANEJADA]`
- Interface web leve e privada (loopback + VPN/túnel) para acompanhar fila, diffs, relatórios de validação e aprovações humanas.

### Fase 3.2 — Primeira Rotina Noturna Supervisionada `[PLANEJADA]`
- Execução recorrente de manutenção/documentação/testes supervisionados em projetos autorizados (incluindo retomada do Lectoria/Python), com promoção sempre condicionada à aprovação humana explícita (ou concessão N4 explicitamente autorizada em projetos elegíveis).

---

## Evolução Arquitetural Futura — Praxis Skills e Project Health

### Fase 4.0 — Biblioteca Extensível de Skills de Engenharia e Saúde Técnica (`Praxis Skills & Project Health`) `[PROPOSTA / DOCUMENTADA]`

Objetivo: transformar procedimentos recorrentes de engenharia de software em **skills reutilizáveis**, determinísticas sempre que possível, elevando precisão, garantindo baselines objetivas de saúde técnica e reduzindo a necessidade de inferências de IA. A intenção é que o próprio Praxis participe posteriormente da implementação supervisionada dessas skills.

#### Separação Arquitetural: Ferramentas vs. Skills Compostas
- **Ferramenta individual (`internal/tools`):** operação atômica determinística (ex.: `go.symbols`, `git.diff.summary`, `doc.references`).
- **Skill composta (`Praxis Skill`):** procedimento versionado que combina uma ou mais ferramentas determinísticas, regras de interpretação, critérios de aceite e, **somente quando indispensável**, síntese assistida por IA sobre saídas estruturadas e compactas.
- **Metadados obrigatórios de cada Skill:** identificador único, versão semântica, schemas de entrada/saída, nível mínimo de autorização e permissões, dependências de ferramentas locais, limites de recursos/tempo, suíte de testes independentes, proveniência, critérios de aceite e estratégia de cache determinístico.

#### Domínios Previstos na Biblioteca (16 capacidades)
1. Cobertura de testes.
2. Testes de mutação.
3. Testes de regressão.
4. Testes unitários e de integração.
5. Testes E2E.
6. Análise de dependências.
7. Vulnerabilidades conhecidas.
8. Tamanho de módulos e arquivos.
9. Complexidade ciclomática e cognitiva.
10. Duplicação de código.
11. Dependências circulares.
12. Análise estática de segurança (SAST).
13. Detecção de código morto.
14. Benchmarks e profiling.
15. Consumo de CPU e memória.
16. Análise arquitetural e fronteiras de módulos.

#### 10 Objetivos Arquiteturais Obrigatórios
1. **Baseline obrigatória de saúde técnica** registrada para cada projeto cadastrado.
2. **Descoberta automática** das ferramentas locais compatíveis já instaladas (sem jamais instalar ferramentas automaticamente).
3. **Avaliação incremental** executada por contribuição.
4. **Comparação determinística antes/depois** vinculada à baseline Git.
5. **Quality gates específicos por projeto** protegidos contra alteração não autorizada.
6. **Auditorias periódicas mais abrangentes** agendáveis fora do caminho crítico de cada tarefa.
7. **Integração com validação independente e promoção N4** (bloqueando promoção se um quality gate falhar).
8. **Reutilização de skills entre projetos** heterogêneos (Go, Python, GameMaker, etc.).
9. **Proposição de novas skills por agentes**, obrigatoriamente sujeita a revisão humana e validação independente (mesmo fluxo de 6 estágios sem auto-instalação).
10. **Saídas estruturadas e compactas** preparadas para consumo pelos modelos de IA, evitando leitura exploratória bruta.

#### Rigor Epistemológico e Integridade de Métricas
- **Estados explícitos obrigatórios:** toda execução de skill deve registrar exatamente `passed`, `failed`, `unavailable`, `not_applicable` ou `not_executed`.
- **Indisponibilidade ≠ sucesso:** ausência de binário/ferramenta local nunca pode ser convertida em aprovação silenciosa.
- **Proteção contra adulteração:** é estritamente proibida manipulação de métricas, enfraquecimento de testes, alteração não autorizada de quality gates ou instalação automática de binários/pacotes externos.

### Atualização de Estado — Fase 3.0.5.1 (Testes Adversariais Portáveis e Sem Falsos Positivos)
- Suítes reais de confinamento Podman (`TestPodmanBackend_RealSecuritySuite`, `TestPodmanBackend_RealAgyModels`) e Bubblewrap (`TestExternalPythonProject_RealBubblewrapEndToEnd`, `TestPythonProfile_RealBubblewrapIsolation`) parametrizadas via variáveis explícitas (`PRAXIS_REAL_PODMAN_TEST`, `PRAXIS_TEST_IMAGE`, `PRAXIS_TEST_IMAGE_DIGEST`, `PRAXIS_TEST_MEMORY_MB`, `PRAXIS_TEST_PIDS_MAX`, `PRAXIS_TEST_CPUS`, `PRAXIS_TEST_TIMEOUT`, `PRAXIS_REAL_BWRAP_TEST`), sem pulls automáticos e com `t.Skip` explícito quando desativadas.
- Sondas adversariais (`internal/isolation/adversarial.go`) exigem prova de boot, controle positivo no `/workspace`, tentativa específica de violação, bloqueio efetivo, integridade das sentinelas sintéticas e remoção do container, classificando falhas de infraestrutura como `infrastructure_error`.
- Pendente para encerrar a Etapa 3.0.5: implantação via bundle na VPS Ubuntu 24.04 e execução da bateria real dentro de `user-1002.slice`.
