# Project Self — Autodesenvolvimento Supervisionado do Praxis

**Project Self** é o marco operacional em que uma versão estável do **Praxis** passa a auxiliar no desenvolvimento de versões futuras do próprio Praxis, de forma controlada, isolada e auditável — sem aguardar a conclusão de toda a arquitetura final (como Web UI ou VPS contínua), mas **sem abrir mão dos requisitos mínimos de segurança**.

> **Nota da Fase 1.1:** Este documento estabelece a especificação arquitetural enxuta. Nenhum mecanismo de autoatualização ou execução real sobre o repositório é implementado nesta fase.

---

## 1. Princípio Central: Supervisor Estável vs. Versão Candidata `[CONFIRMADO]`

```mermaid
flowchart LR
    Sup["Versão Supervisora Estável\n(Binário & Políticas Imutáveis em Execução)"] --> Work["Workspace Isolado\n(Repositório Praxis como Projeto Alvo)"]
    Work --> Cand["Versão Candidata\n(Branch/Worktree + Binário de Teste)"]
    Cand --> Val["Validador Externo do Supervisor\n(Testes, Diff, Proteção de Políticas)"]
    Val --> Human["Aprovação Humana Explícita"]
    Human -->|Aprovado| Promo["Promoção Manual / Controlada"]
    Human -->|Rejeitado ou Falha| Roll["Rollback / Descarte da Worktree"]
```

- **Versão Supervisora Estável:** É o binário `praxis` previamente aprovado pelo humano, executando com suas próprias políticas de segurança, limites financeiros e suíte de validação intactos.
- **Versão Candidata:** É o código-fonte em evolução produzido em um workspace isolado a partir do repositório do próprio Praxis cadastrado como projeto alvo.
- **Invariante Absoluta:** A versão candidata **nunca pode substituir o supervisor em execução**, **nunca pode alterar as políticas ativas do supervisor** e **nunca pode promover a si mesma**.

---

## 2. Requisitos Operacionais do Ciclo Project Self `[CONFIRMADO]`

1. **Cadastro Explícito do Repositório:** O repositório do Praxis é registrado como um projeto comum gerenciado pelo supervisor, apontando para um commit base conhecido.
2. **Tarefas Explícitas e Rastreáveis:** Toda execução parte de uma tarefa identificada por ID, escopo de arquivos/pacotes esperado, nível de autorização (inicialmente Nível 2 — desenvolvimento isolado) e critérios objetivos de conclusão.
3. **Workspace Isolado:** O desenvolvimento ocorre em `git worktree` dedicada (separação operacional) combinada ao confinamento disponível de processo/sandbox (lembrando que `git worktree` isoladamente não é sandbox de segurança).
4. **Limites Rígidos de Tentativas e Duração:** Cada tarefa tem teto explícito de tentativas (ex.: máx. 1–3 ciclos), timeout por turno e timeout global, interrompendo imediatamente em caso de loop ou erro recorrente.
5. **Critérios Objetivos de Conclusão:** Exige build limpo, `go vet ./...`, `go test -count=1 ./...`, `go test -race -count=1 ./...` e cumprimento verificável do escopo definido.
6. **Validação Externa ao Agente Implementador:** O supervisor executa o validador determinístico fora do contexto do agente, comparando baseline pré/pós e verificando os arquivos modificados.
7. **Proteção de Políticas, Núcleo de Segurança e Testes de Referência:**
   - Alterações no núcleo de segurança, proteção financeira, motor de autorização, validador independente, regras de `AGENTS.md`, `Makefile` ou testes de referência **disparam bloqueio obrigatório para revisão humana** e não podem ser promovidas autonomamente.
8. **Proibição de Escalada Autônoma de Privilégios:** A candidata não pode elevar seu próprio nível de autorização, conceder grants a si mesma ou desabilitar travas financeiras.
9. **Aprovação Humana para Promoção:** Somente o operador humano decide aceitar o patch/branch, realizar commit/merge e compilar/substituir o binário supervisor.
10. **Rollback Determinístico:** Como o binário supervisor permanece intocado e a candidata vive em branch/worktree separada, o rollback equivale a descartar a worktree/branch ou retornar à tag/binário estável anterior.
11. **Registro Auditável de Origem:** Toda alteração candidata registra trilha completa (ID da tarefa, commit base, provedor/modelo usado, prompts/eventos sanitizados, diff completo, logs de validação e identificador de aprovação humana).

---

## 3. Evolução Supervisionada de Ferramentas Determinísticas `[PROPOSTO]`

Em alinhamento ao princípio *Deterministic First*, o ciclo Project Self também poderá evoluir o catálogo de ferramentas determinísticas para reduzir progressivamente o uso de inferência:

1. **Identificação de Operações Repetitivas:** Métricas factuais identificam tarefas recorrentes hoje atendidas por agentes ou comandos manuais.
2. **Proposição e Desenvolvimento Supervisionado:** Uma tarefa explícita propõe uma ferramenta determinística reutilizável, implementada em workspace isolado com contrato claro de entrada/saída, timeout e limites.
3. **Validação Independente e Proveniência:** A ferramenta passa por testes unitários e adversariais externos ao agente implementador, registrando versão, hash/commit e origem da implementação.
4. **Aprovação Humana Obrigatória:** **Ferramentas geradas ou modificadas por IA nunca recebem confiança automática** e só entram no catálogo confiável após revisão e aprovação explícita do humano.
5. **Reutilização Sem Inferência:** Uma vez aprovada e registrada, execuções futuras utilizam a ferramenta determinística diretamente, sem acionar LLM.

---

## 4. Portões Obrigatórios Antes do Primeiro Ciclo Real (Fase 1.5) `[CONFIRMADO]`

O primeiro ciclo real supervisionado de Project Self **só pode ser habilitado** após implementação e validação de:
1. Contrato de provedor e proteção financeira *fail-closed* validada (Fases 1.1 e 1.3).
2. Executor mínimo com fila persistente, timeouts e máquina de estados recuperável (Fase 1.2).
3. Isolamento operacional (`git worktree` + limites de processo/sandbox) e bloqueio de argumentos proibidos (Fase 1.3).
4. Validador independente determinístico com baseline, proteção de núcleo crítico e relatórios auditáveis (Fase 1.4).
5. Confirmação humana sobre conformidade com termos do fornecedor e condição financeira segura para execução real.
