# Roadmap Incremental do Projeto Praxis

Princípio central: **Deterministic by default. Artificial intelligence when necessary. Human supervision when indispensable.**

---

## Visão Geral das Fases

```mermaid
flowchart LR
    F10["Fases 1.0–1.5\nFundação & Project Self (Concluídas)"] --> F16["Fase 1.6 (Concluída)\nProjetos Externos & Perfil Documental"]
    F16 --> F17["Fase 1.7 (Atual)\nPublicação Open Source"]
    F17 --> F20["Fases 2.0–2.4 (Planejadas)\nOperação, Contexto, Cotas & Agenda"]
    F20 --> F30["Fases 3.0–3.2 (Planejadas)\nVPS 4 GB, Web UI & Rotina Noturna"]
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
- **Fase 1.7 — Encerramento da Fundação e Publicação `[EM ANDAMENTO]`:** Auditoria pré-publicação, identidade pública (`README.md`, `LICENSE` MIT, `CONTRIBUTING.md`, `SECURITY.md`), CI determinístico no GitHub Actions e organização do roadmap operacional.

---

## Roadmap Operacional (MVP Utilizável)

### Fase 2.0 — Cadastro Persistente de Projetos e Fila Operacional `[CONCLUÍDA — AGUARDANDO REVISÃO]`
- Estrutura persistente seguindo XDG Base Directory Specification (`internal/config/dirs.go`), migração SQLite v3 (`internal/storage/sqlite.go`), CLI completo para projetos (`praxis project add|list|show|update|disable|enable`), tarefas (`praxis task add|list|show|cancel|retry`) e fila operacional (`praxis queue list|status|run [-once] [-dry-run] [-json]`) com claim atômico, concorrência máxima 1, respeito a dependências, recuperação pós-queda e integração com `selfcycle.RunCycle`.

### Fase 2.1 — Ferramentas Determinísticas Reutilizáveis e Preparação de Contexto `[CONCLUÍDA — AGUARDANDO REVISÃO]`
- Catálogo fechado e auditável de ferramentas determinísticas em Go (`internal/tools`: `git.repo.inventory`, `git.history`, `git.diff.summary`, `fs.search`, `fs.read_range`, `go.symbols`, `python.symbols` via AST isolado sem executar código-alvo, `doc.references`, `gamemaker.inspect`), cache determinístico persistente isolado por projeto (`ToolCache` sob `0700`/`0600`), `ContextBuilder` agnóstico de fornecedor com orçamento explícito, redação de segredos e `BundleHash` canônico, CLI `praxis tool list|show|run|context` e integração pré-inferência em `praxis queue run`.

### Fase 2.2 — Descoberta Dinâmica de Modelos, Observação de Cotas e Seleção Determinística `[CONCLUÍDA — AGUARDANDO REVISÃO]`
- Descoberta dinâmica somente de metadados (`ModelDiscoverer`, `QuotaObserver`, parsers reais para `agy models` e `agy usage --json`), catálogo SQLite v4 (`provider_snapshots`, `model_catalog`, `quota_observations`, `model_performance`, `selection_decisions`) preservando histórico de modelos removidos e eficiência por contribuição tecnicamente aprovada, classificação determinística `T0`–`T4`, perfis operacionais (`economy`, `balanced`, `performance`, `maximum_quality`, `overnight`), motor de seleção *fail-closed* (`internal/selector`), invalidação de `ToolCache` em working trees modificados, entrega verificável do `ContextBundle` ao implementador e CLI (`praxis provider|model|quota`).

### Fase 2.3 — Planejamento, Decomposição e Roteamento Operacional `[CONCLUÍDA — AGUARDANDO REVISÃO]`
- Planos versionados em DAG (`internal/planner`, migração SQLite `v5` com `plans` e `plan_subtasks`), 9 templates determinísticos reutilizáveis, contrato agnóstico `AIPlanner` testado com provedor simulado, `PromptBuilder` versionado com separação confiável/não confiável e redação de segredos, deduplicação/agrupamento seguro, bootstrap supervisionado de evidências sobre modelos novos, materialização transacional e idempotente na fila, propagação de bloqueios por falha/candidato intermediário não integrado/drift de baseline e CLI `praxis plan create|list|show|validate|approve|enqueue|status|cancel`.

### Fase 2.4 — Execução Real pela Fila, Autorização Autônoma Controlada e Agendamento `[CONCLUÍDA — AGUARDANDO REVISÃO]`
- Encerramento do MVP operacional: concessões persistentes limitadas e revogáveis (`internal/scheduler`, migração SQLite `v6`), reserva atômica de orçamento sobrevivente a crashes (`uncertain_consumed`), agendador com janelas atravessando a meia-noite (`23:00`–`07:00 America/Sao_Paulo`) e limites para VPS 4 GB, controle de reserva mínima/retomada de cotas, detecção de rotação de binário do provedor (`ProviderBinaryFingerprint`), `ProviderAIPlanner`, promoção local automática controlada (`N4` + `explicitly_authorized_auto_integration`), linhagem autorizada (`plan_lineage`), relatório matinal (texto/Markdown/JSON), CLI (`praxis grant|schedule|report`) e avaliação contratual/financeira registrada em `docs/research/contractual-compatibility.md`.

### Fase 3.0 — Implantação Experimental na VPS `[PLANEJADA]`
- Operação contínua em VPS Linux `amd64` compartilhada (4 GB de RAM) com `systemd`/cgroups v2, limites estritos de CPU/RAM e serialização entre agente e validação pesada.

### Fase 3.1 — Interface Web e Relatórios `[PLANEJADA]`
- Interface web leve e privada (loopback + VPN/túnel) para acompanhar fila, diffs, relatórios de validação e aprovações humanas.

### Fase 3.2 — Primeira Rotina Noturna Supervisionada `[PLANEJADA]`
- Execução recorrente de manutenção/documentação/testes supervisionados em projetos autorizados (incluindo retomada do Lectoria/Python), com promoção sempre condicionada à aprovação humana explícita.
