# ADR 0005: Validação Determinística Independente e Isolamento com Git Worktrees

- **Data:** 2026-12-01
- **Status:** **Confirmada** *(Princípio de desconfiança e separação)* / **Proposta** *(Mecanismo de baseline, diff anti-adulteração e worktrees)*

---

## Contexto

Agentes de código podem declarar sucesso incorretamente ou contornar falhas removendo asserções, aplicando `skip` em testes quebrados ou afrouxando configurações de linters/`Makefile`. Além disso, permitir que agentes editem diretamente o diretório de trabalho principal do desenvolvedor causa conflitos com edições humanas e dificulta rollback limpo em caso de timeout ou queda de energia.

## Decisão

### Confirmado
1. **Desconfiança Estrutural:** O Praxis jamais aprovará uma tarefa baseando-se exclusivamente na resposta textual ou código de retorno do próprio agente.
2. **Separação Implementação / Validação:** Quem valida o resultado é um subsistema independente e determinístico controlado pelo Praxis, separado do contexto do agente implementador.
3. **Revisão Humana Obrigatória na Falta de Automação:** Sempre que não houver suíte automatizada suficiente para comprovar a correção da mudança, o sistema bloqueará integração autônoma e solicitará revisão humana.

### Proposto
1. **Separação Operacional via `git worktree`:** Toda tarefa de nível N2 ou superior operará em uma `git worktree` dedicada para separação operacional, descarte limpo, inspeção forense e comparação exata com o commit base — reconhecendo explicitamente que `git worktree` **não é um sandbox de segurança** e deve ser combinado a confinamento real de processo/SO.
2. **Verificação Pré/Pós e Anti-Adulteração:** O validador registrará o baseline antes das alterações, executará independentemente os testes após a mudança preservando `exit codes` e logs completos, comparará contagens/resultados pré e pós, e sinalizará qualquer remoção/skip/enfraquecimento de testes ou modificação não autorizada em configurações de teste.

### Pendente
- Calibração da concorrência entre execução do agente e execução pesada de validação (como `go test -race`) dentro do teto de 4 GB de RAM da VPS futura (`OQ-08`).

## Consequências

- **Positivas:** Mitiga drasticamente falsos positivos e *reward hacking* em execuções autônomas desassistidas, mantendo o repositório principal sempre íntegro.
- **Negativas / Trade-offs:** Uso adicional moderado de disco temporário para `worktrees` e artefatos de evidência, exigindo rotina determinística de limpeza após revisão/conclusão.
