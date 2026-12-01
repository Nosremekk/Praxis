# Plano Operacional — Fase 1.5 (Primeiro Ciclo Supervisionado de Project Self)

- **Objetivo:** Executar o primeiro ciclo real ou simulado supervisionado em que o binário estável do **Praxis** (supervisor) coordena uma tarefa pequena, isolada e verificável sobre o próprio repositório do Praxis.
- **Restrição absoluta:** Sem autoatualização; nenhuma alteração em componentes críticos (`selfguard`); promoção exclusivamente manual após revisão humana.

---

## 1. Pré-Requisitos
1. Binário supervisor estável compilado a partir de commit revisado e congelado (`git tag` local ou commit conhecido).
2. Repositório do Praxis cadastrado no SQLite do supervisor com `max_auth_level = N2`, `git_repo = true` e `allowed_tools` restrito ao mínimo necessário.
3. No caso de uso de fornecedor real: conclusão prévia do checklist de bloqueios em `docs/research/antigravity/real-provider-validation-plan.md` e validação das políticas efetivas do Bubblewrap no host Fedora. Caso contrário, executar o primeiro ciclo utilizando `SimulatedProvider`.

## 2. Especificação da Primeira Tarefa Candidata
- **Escopo estrito:** Uma única melhoria pequena e verificável fora do núcleo crítico (por exemplo, adicionar um formato ou subcomando informativo somente-leitura em `internal/version` ou `internal/cli`, com teste unitário dedicado).
- **Proibido na primeira tarefa:** Qualquer edição em `internal/provider/safety.go`, `internal/authz/`, `internal/isolation/`, `internal/selfguard/`, `internal/validator/`, `internal/tools/executor.go`, `AGENTS.md` ou `Makefile`.
- **Autorização:** Nível `N2` (desenvolvimento isolado em `git worktree` dedicada), limite de 1 tentativa inicial e timeout explícito.

## 3. Fluxo Operacional Passo a Passo
1. **Baseline:** Supervisor captura e grava `Baseline` assinada fora da worktree.
2. **Worktree:** `workspace.Manager` cria worktree `detached HEAD` a partir do commit base.
3. **Execução:** Agente autorizado (ou `SimulatedProvider`) executa dentro da worktree sob limites de timeout/isolamento.
4. **Validação Independente:** `internal/validator` executa auditoria Git+AST+SelfGuard, roda comandos oficiais isolados, compara contra a baseline, gera relatório JSON/Markdown e persiste o bundle de evidências + registro em `validation_runs`.
5. **Revisão Humana:** Operador inspeciona o relatório factual, o `git diff` e a integridade do hash do candidato (`VerifyCandidateUnchanged`).
6. **Promoção Manual ou Rollback:**
   - **Se aprovado:** humano aplica o patch/commit manualmente na branch desejada e compila novo binário supervisor.
   - **Se rejeitado ou falho:** `workspace.Manager.Cleanup(..., force=true)` descarta a worktree mantendo o supervisor e o repositório principal 100% intactos.
