# ADR 0004: Separação entre Prioridade e Autorização em Níveis (N0–N5)

- **Data:** 2026-12-01
- **Status:** **Proposta** *(Separação prioridade/autorização e subordinação financeira confirmadas; gradação N0–N5 adotada como proposta inicial)*

---

## Contexto

Em sistemas de automação de engenharia, misturar urgência de negócio com permissão operacional leva a escaladas acidentais de privilégio (por exemplo, uma tarefa marcada como urgente executando `git push` ou deploy sem salvaguardas). Por outro lado, exigir aprovação humana a cada leitura de arquivo inviabiliza o ganho de produtividade.

Além disso, tanto `agy` quanto `agy acp` possuem a flag `--dangerously-skip-permissions`, cujo uso eliminaria barreiras essenciais.

## Decisão

### Confirmado
1. **Ortogonalidade:** Prioridade de agendamento e autorização de execução são conceitos completamente separados no domínio do Praxis.
2. **Subordinação Estrita:** Nenhum nível de autorização e nenhuma permissão pontual podem sobrepor restrições financeiras ou políticas obrigatórias de segurança (incluindo a proibição permanente de `--dangerously-skip-permissions`).

### Proposto
1. **Escala Gradual Inicial (N0 a N5):**
   - **Nível 0:** Observação (somente leitura).
   - **Nível 1:** Planejamento (planos e especificações sem alterar código produtivo).
   - **Nível 2:** Desenvolvimento isolado (edição e testes locais restritos a `git worktree` isolada).
   - **Nível 3:** Commits, push e pull requests autorizados em branches de tarefa.
   - **Nível 4:** Integração e merge condicionados à validação independente íntegra e políticas satisfeitas.
   - **Nível 5:** Deploy e operações sensíveis explicitamente autorizadas.
2. **Grants Escopados por Tarefa:** Permitir concessões temporárias vinculadas a uma tarefa específica, com escopo restrito (repositório, branch, operação, expiração) e **revogação imediata**.

### Pendente
- Definir na Fase 1.1/2.0 até que ponto o `agy acp` permite interceptar pedidos individuais de ferramentas em tempo real versus impor os limites N0–N5 externamente via filesystem/worktree/git hooks (`OQ-03`).

## Consequências

- **Positivas:** Permite operar o Praxis com segurança em Nível 2 durante madrugadas inteiras (produzindo código testado em worktrees isoladas sem tocar na `main` nem em remotos) e elevar seletivamente apenas tarefas confiáveis.
- **Negativas / Trade-offs:** Requer modelagem cuidadosa do motor de políticas para validar cada transição de estado antes de executar operações Git ou externas.
