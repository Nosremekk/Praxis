# Roadmap do Projeto Praxis

Este roadmap estabelece a evolução incremental do **Praxis**, evitando implementação especulativa prematura e garantindo que cada fase seja precedida pelas validações empíricas e aprovações humanas necessárias.

---

## Visão Geral das Fases

```mermaid
flowchart LR
    F10["Fase 1.0 (Atual)\nFundação Arquitetural, Documental e CLI Mínima"] --> F11["Fase 1.1 (Proposta)\nValidação Experimental ACP/CLI & Contratos de Provedor"]
    F11 --> F12["Fase 1.2 (Proposta)\nPersistência SQLite, Estado & Isolamento Worktree"]
    F12 --> F20["Fase 2.0 (Proposta)\nValidador Independente, Cotas & Autorização N0-N5"]
    F20 --> F30["Fase 3.0 (Proposta)\nOrquestração Autônoma, Agendamento & Retomada"]
    F30 --> F40["Fase 4.0 (Proposta)\nWeb UI Responsiva Privada, Operação VPS 4GB & Novos Provedores"]
```

---

## Fase 1.0 — Fundação Arquitetural e Documental `[CONCLUÍDA NESTA ENTREGA — AGUARDANDO REVISÃO HUMANA]`

- Auditoria completa do repositório inicial e das evidências preliminares (`agy 1.5.20` e handshake ACP).
- Documentação arquitetural de referência (`overview`, `requirements`, `security-model`, `provider-interface`, `quota-management`, `validation-strategy`).
- Consolidação das descobertas (`findings.md`), questões abertas (`open-questions.md`) e diretrizes para agentes (`AGENTS.md`).
- Registro das decisões fundacionais em ADRs numeradas (`docs/decisions/0001` a `0006`).
- Inicialização do módulo Go (`praxis`) apenas com a biblioteca padrão, configuração mínima validada, logging estruturado (`log/slog`), comandos `help` e `version`, testes unitários (com `-race`), `Makefile` e `.gitignore`.

---

## Fase 1.1 — Validação Experimental de Transporte e Contrato de Provedor `[PROPOSTA]`

**Objetivo:** Eliminar as incógnitas críticas do protocolo ACP e da CLI estruturada do Antigravity `1.5.20` sem ainda executar orquestração autônoma irrestrita, e fechar definições pendentes de governança.

- Definição e aprovação da licença open source pelo proprietário (`OQ-01`).
- Execução de experimentos mínimos, controlados e reproduzíveis (com aprovação prévia caso envolvam qualquer turno real) para documentar em `experiments/`:
  - Ciclo completo de sessão ACP pós-`initialize` (abertura, prompt mínimo ou dry-run protocolar, cancelamento, fechamento) e preservação tanto dos requests quanto dos responses (`OQ-02`, `OQ-04`).
  - Formato real de `--output-format json` e `stream-json` na CLI e comportamento prático de `--sandbox` e `--mode` (`OQ-03`).
  - Medição real de consumo de RAM (RSS) e CPU de subprocessos `agy` para calibrar limites de VPS de 4 GB (`OQ-08`).
- Definição em código Go (com mocks determinísticos em testes unitários, sem chamadas de rede na suíte `go test`) das interfaces de `Provider`, taxonomia de erros e higienizador de ambiente financeiro (*env sanitizer*).

---

## Fase 1.2 — Persistência SQLite, Máquina de Estados e Workspaces Isolados `[PROPOSTA]`

- ADR dedicada e escolha criteriosa do driver SQLite para Go (`OQ-09`).
- Esquema inicial SQLite para objetivos, tarefas, tentativas, eventos auditáveis e contadores persistentes de cota.
- Reconciliação pós-reinicialização (detecção segura de execuções interrompidas).
- Gerenciador determinístico de `git worktree` e controlador Linux de subprocessos (grupos de processos, timeouts rígidos e avaliação de `cgroups v2` / `systemd-run --user`).

---

## Fase 2.0 — Segurança Operacional, Cotas e Validação Independente `[PROPOSTA]`

- Implementação do **Motor de Autorização** (Níveis 0 a 5, separação estrita de prioridade e concessões revogáveis por tarefa).
- Implementação do **Gestor Conservador de Cotas** (janelas de 5 horas e semanal, grupos compartilhados de modelos, reservas manuais e estados `observado` / `estimado` / `desatualizado` / `desconhecido`).
- Implementação do **Validador Independente Determinístico**:
  - Captura de baseline antes da alteração.
  - Execução independente de testes e registro de `exit codes` e evidências.
  - Detector anti-adulteração (testes removidos/ignorados/enfraquecidos e proteção de arquivos de configuração de testes).
  - Bloqueio para revisão humana quando a cobertura automatizada for insuficiente.

---

## Fase 3.0 — Orquestração Autônoma Controlada `[PROPOSTA]`

- Decomposição assistida/estruturada de objetivos em DAG de tarefas com dependências explícitas.
- Gerador determinístico de prompts enxutos e seletor econômico de modelos.
- Agendador com suporte a janelas horárias configuráveis (ex.: execução noturna), pausa automática por cota e retomada segura.
- Geração de relatórios estruturados em Markdown/JSON e fluxo CLI para aprovação/rejeição humana de checkpoints.

---

## Fase 4.0 — Interface Web Privada, Endurecimento para VPS e Multi-Provedor `[PROPOSTA]`

- Interface web responsiva, leve (renderização enxuta servida pelo próprio binário Go) e restrita a acesso remoto privado (loopback + VPN/túnel).
- Empacotamento operacional para VPS Linux de 4 GB de RAM (`systemd` unit com limites `MemoryMax`/`CPUQuota`, rotação de artefatos e serialização inteligente entre agentes e builds pesados como `go test -race`).
- Segundo adaptador de provedor (ex.: **Codex**) comprovando na prática a independência de fornecedor da arquitetura.
