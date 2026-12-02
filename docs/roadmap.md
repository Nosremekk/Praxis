# Roadmap Incremental do Projeto Praxis

Este roadmap reorganiza a evolução do **Praxis** para alcançar mais cedo um núcleo útil e seguro capaz de apoiar o desenvolvimento do próprio Praxis (**Project Self** — ver `docs/architecture/self-development.md`), **sem eliminar nenhum requisito arquitetural ou de segurança** das fases futuras.

---

## Visão Geral das Fases

```mermaid
flowchart LR
    F10["Fase 1.0\nFundação"] --> F11["Fase 1.1\nContrato de Provedores"]
    F11 --> F12["Fase 1.2\nExecutor & SQLite"]
    F12 --> F13["Fase 1.3\nSegurança & Isolamento"]
    F13 --> F14["Fase 1.4\nValidação Independente"]
    F14 --> F15["Fase 1.5 (Concluída)\nProject Self Supervisionado"]
    F15 --> F16["Fase 1.6 (Em Andamento)\nProjetos Externos (INAOMI / Doc & Lectoria / Python)"]
    F16 --> F20["Fase 2.0\nOrquestração, Modelos & Cotas"]
    F20 --> F30["Fase 3.0\nOperação Contínua, VPS 4GB & Web UI"]
```

---

## Sequência de Fases

### Fase 1.0 — Fundação `[CONCLUÍDA — COMMIT LOCAL REALIZADO]`
- Auditoria inicial, documentação arquitetural, ADRs `0001`–`0006` e módulo Go `praxis` (stdlib) com configuração mínima, `log/slog`, comandos `help`/`version`, testes com `-race` e `Makefile`.

### Fase 1.1 — Contrato de fornecedores e transporte experimental `[EM ANDAMENTO]`
- Ajustes arquiteturais críticos de precisão (segurança financeira, separação cota vs. finanças, limites de `worktree` e heurísticas, proteção do núcleo crítico).
- Implementação do pacote `internal/provider`: contratos agnósticos, proteção financeira determinística inicial (allowlist de ambiente, validação de argumentos/flags proibidas, bloqueio *fail-closed*) e provedor simulado determinístico com suíte de testes unitários e adversariais.
- Pesquisa experimental segura (zero inferência/cobrança) sobre transporte ACP/CLI do Antigravity `1.5.20` e catálogo de experimentos pendentes de autorização.
- Especificação do **Project Self** (`docs/architecture/self-development.md`) e levantamento preliminar de conformidade com termos do fornecedor.

### Fase 1.2 — Executor mínimo, fila persistente e máquina de estados `[PROPOSTA]`
- ADR e seleção criteriosa do mecanismo de persistência local (SQLite) para fila de tarefas, transições de estado e recuperação após reinicialização.
- Executor mínimo determinístico com controle de tentativas, timeouts e cancelamento propagado via `context.Context`.
- Primeira implementação concreta do transporte de provedor (ACP ou CLI estruturada, conforme validado experimentalmente após aprovação dos testes pendentes da Fase 1.1).

### Fase 1.3 — Segurança operacional mínima e isolamento `[PROPOSTA]`
- Separação operacional via `git worktree` dedicada por tarefa combinada a confinamento real de processo/SO (`Setpgid`, limites de recursos Linux e sandbox validado).
- Aplicação efetiva dos níveis iniciais de autorização (N0–N2) e bloqueio estrito de modificações autônomas no núcleo de segurança, validador e políticas.
- Integração obrigatória do portão financeiro *fail-closed* antes de qualquer disparo real de agente.

### Fase 1.4 — Validação independente e relatórios `[PROPOSTA]`
- Validador determinístico externo ao agente implementador: captura de baseline pré-tarefa, execução independente de build/vet/testes com `exit codes`, preservação de evidências e comparação pré/pós.
- Detecção heurística auxiliar de remoção/skip/enfraquecimento de testes e alterações em arquivos protegidos, com escalonamento obrigatório para revisão humana.
- Geração de relatórios estruturados e auditáveis da origem de cada alteração.

### Fase 1.5 — Primeiro ciclo supervisionado de Project Self `[CONCLUÍDA]`
- Cadastro do próprio repositório Praxis como projeto alvo gerenciado por um binário supervisor estável, com confinamento externo em `PodmanRootlessBackend`, validação independente offline em Bubblewrap (`gofmt`, `go vet`, `go test`, `go test -race`, `go build`), recuperação determinística sem nova inferência (`praxis self-revalidate`) e promoção supervisionada com aprovação humana vinculada (`praxis self-promote`).
- **Marco de encerramento:** primeira contribuição real produzida pelo Antigravity CLI (`Info.Short()` + `TestInfoShort`) promovida na `main` no commit `7fd2d17503f5e5bbc506c6d3fb88abc3c6eb7256` (manifesto `98cb235dcbbc2e71555bfbb75230d24851f77bab37770b0f3d44b5201760e927`, aprovação `470a0e3a12c0f129d802c31be3054b5455f362f76f196c24c7b3a2474e74d492`, zero novas inferências na recuperação/revalidação/promoção, evidências arquivadas fora do Git em `/home/vini/.local/share/praxis/evidence-archive/phase-1.5-first-real-cycle/`).

### Fase 1.6 — Generalização para projetos externos (INAOMI primeiro; Lectoria preservado no roadmap) `[EM ANDAMENTO]`
- **Fase 1.6A `[CONCLUÍDA — COMMIT LOCAL]`:** Perfil de validação independente Python (`unittest`/`pytest` offline sob Bubblewrap, auditoria AST Python, virtualenv somente leitura, allowlist estrita de `ExtraEnv`), preservando integralmente o perfil Go.
- **Fase 1.6B `[CONCLUÍDA — COMMIT LOCAL]`:** Generalização do ciclo supervisionado (`CycleRequest`, `praxis contribute`, recuperação determinística e promoção supervisionada) para qualquer projeto Git externo autorizado, com proteção do supervisor Praxis e `execution_fingerprint` completo.
- **Fase 1.6C `[EM ANDAMENTO]`:** Mudança de prioridade definida pelo proprietário: o **INAOMI** (projeto GameMaker/GML) passa a ser o primeiro projeto externo real do Praxis, com uma primeira contribuição exclusivamente documental (`docs/architecture.md`). Inclui o perfil de validação determinístico `documentation` (Markdown-only, verificação de links locais e referências reais a arquivos/linhas, sem compilação/execução do projeto alvo) e ferramenta determinística de inventário de repositórios (`praxis inventory`).
- **Lectoria (Python) `[PRESERVADO NO ROADMAP — ADIADO]`:** Mantido no roadmap para integração posterior reutilizando integralmente o perfil Python da Fase 1.6A e o ciclo genérico da Fase 1.6B, com aprovação humana obrigatória e zero otimizações sem medição prévia.

### Fase 2.0 — Orquestração avançada, seleção de modelos e gestão de cotas `[PROPOSTA]`
- Decomposição de objetivos de alto nível em DAG de tarefas e dependências.
- Seleção orientada a evidências empíricas de custo relativo entre modelos e níveis de esforço.
- Gestor completo de cotas (janelas de 5 horas e semanal, grupos compartilhados de modelos, reservas para uso manual, pausa/retomada inteligente).
- Evolução dos níveis de autorização N3–N5 e grants revogáveis por tarefa.

### Fase 3.0 — Operação contínua, VPS e interface web `[PROPOSTA]`
- Operação contínua em VPS Linux `amd64` compartilhada de 4 GB de RAM (agendamento noturno, `systemd`/cgroups v2, limites estritos de CPU/RAM e serialização entre agente e `go test -race`).
- Interface web responsiva privada (loopback + VPN/túnel) para acompanhamento, relatórios e aprovações humanas.
- Integração de fornecedores adicionais (como Codex), comprovando portabilidade real do contrato `internal/provider`.

---

## Requisitos Mínimos de Segurança que Bloqueiam Execução Real `[CONFIRMADO]`

Nenhuma execução real com inferência de agentes externos será habilitada enquanto qualquer um dos bloqueios abaixo permanecer aberto:

1. **Condição financeira comprovada:** Ausência de mecanismo confiável que confirme execução sob conta/plano autorizado sem cobrança adicional ou fallback para API paga.
2. **Isolamento real além de `git worktree`:** Ausência de confinamento de processo/sandbox e controle de encerramento limpo da árvore de processos em timeout/cancelamento.
3. **Validação independente operacional:** Ausência do validador determinístico externo com preservação de evidências e proteção de arquivos críticos (núcleo de segurança, validador e políticas).
4. **Conformidade confirmada:** Dúvida não resolvida sobre aderência do modo de automação pretendido aos termos de uso oficiais do fornecedor.
5. **Licenciamento (para distribuição externa):** Decisão formal do proprietário sobre a licença open source (`OQ-01`).
