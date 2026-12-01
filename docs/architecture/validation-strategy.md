# Estratégia de Validação Independente

Um dos riscos mais documentados na automação com agentes de software é a **autoavaliação otimista ou enganosa**: um agente pode relatar que concluiu uma tarefa com sucesso quando testes falharam, quando parte do requisito foi ignorada, ou — pior — após apagar, comentar, pular (`skip`) ou enfraquecer testes existentes para fazer a suíte passar.

Por isso, o **Praxis** adota como princípio inegociável (`[CONFIRMADO]`): **nenhum relatório produzido por agente é aceito como evidência suficiente de correção.**

---

## 1. Separação Arquitetural: Implementação vs. Validação `[CONFIRMADO]`

No Praxis, implementação e validação pertencem a componentes distintos com privilégios diferentes:

1. **Agente Implementador (Processo Externo Desconfiável):** Opera confinado em uma `git worktree` dedicada, buscando produzir código e testes novos para atender à tarefa. Seu relato textual final é armazenado apenas como *nota informativa*.
2. **Validador Determinístico do Praxis (Código Go Nativo):** Opera fora da sessão do agente, sem usar LLM nos passos objetivos. Inspeciona diretamente a árvore Git resultante, compara contra o commit base e executa os comandos oficiais de compilação, análise estática e testes em ambiente limpo.
3. **Revisão Agêntica Independente (Opcional / Futura `[PROPOSTO]`):** Quando cabível e dentro do orçamento de cota, uma sessão separada em modo somente-leitura (Nível 0) poderá revisar semanticamente o diff — mas **jamais substitui** o validador determinístico nem a aprovação humana onde exigida.

---

## 2. Pipeline Determinístico de Validação `[PROPOSTO]`

```mermaid
flowchart TD
    Base["1. Baseline Pré-Tarefa (Commit Base)"] --> AgentRun["2. Execução Isolada do Agente (git worktree)"]
    AgentRun --> DiffAudit["3. Auditoria Anti-Adulteração (Diff & Configs)"]
    DiffAudit -->|Violação detectada| BlockHuman["Bloqueio + Alerta para Revisão Humana"]
    DiffAudit -->|Íntegro| ExecTests["4. Execução Independente (Build, Vet/Lint, Testes)"]
    ExecTests --> Compare["5. Comparação Antes vs. Depois + Coleta de Evidências"]
    Compare -->|Falha ou cobertura insuficiente| RejectOrHuman["Reprovação da Tentativa ou Escalonamento Humano"]
    Compare -->|Aprovado e suficiente| NextGate["Elegível ao Próximo Portão de Autorização"]
```

### Etapa 1 — Registro de Baseline (Antes das Alterações)
Antes (ou a partir de cache verificável do commit base da `worktree`), o Praxis registra:
- Hash exato do commit `HEAD` inicial.
- Inventário e hashes SHA-256 dos arquivos sensíveis de configuração de qualidade (`Makefile`, arquivos de CI, configs de linters, `go.mod`, scripts de teste).
- Resultado base da suíte de testes: código de saída (`exit code`), lista/contagem de pacotes e testes executados, testes ignorados e falhas pré-existentes.

### Etapa 2 — Auditoria Estrutural Anti-Adulteração (*Guardrails de Integridade*)
Após o término do turno do agente e antes de aprovar qualquer resultado, código Go determinístico analisa o `git diff` entre o baseline e a `worktree`:

1. **Detecção de Alterações Indevidas em Configurações de Teste/Build:**
   - Modificações não autorizadas pelo escopo da tarefa em `Makefile`, `.golangci.yml`, workflows de CI, scripts de verificação ou parâmetros de compilação disparam **sinalização imediata**.
2. **Detecção de Testes Removidos, Ignorados ou Enfraquecidos:**
   - Exclusão de arquivos `*_test.go` (ou equivalentes na linguagem do projeto alvo) ou remoção de funções `Test*`.
   - Inserção de instruções de evasão como `t.Skip`, `t.SkipNow`, `.skip`, `@pytest.mark.skip`, `#[ignore]` ou tags de build que excluam testes da execução padrão.
   - Redução na contagem total de casos de teste efetivamente executados no relatório JSON do executor de testes (ex.: `go test -json ./...`) em comparação ao baseline.
   - Sinais heurísticos determinísticos de enfraquecimento (ex.: remoção líquida de asserções/verificações de erro em testes existentes sem adição equivalente, ou substituição de testes reais por blocos vazios).
   - **Limite epistemológico (`[CONFIRMADO]`):** Heurísticas de detecção de adulteração de testes reduzem significativamente o risco de *reward hacking*, mas **não constituem prova absoluta de correção** nem substituem revisão humana em mudanças críticas ou alterações no próprio núcleo de segurança e validação.

### Etapa 3 — Execução Independente de Testes e Verificadores
O próprio binário `praxis` executa os comandos de verificação configurados para o projeto (por exemplo, em projetos Go: `gofmt -l .`, `go vet ./...`, `go test -json ./...`, `go test -race ./...`, `go build ./...`):
- Ambiente de variáveis limpo e controlado.
- Timeout explícito por comando e captura integral de `stdout`, `stderr`, duração e **código de saída numérico exato (`exit code`)**.
- Proibição de confiar em arquivos de log deixados pelo próprio agente.

### Etapa 4 — Comparação Antes vs. Depois e Preservação de Evidências
Para cada tentativa de execução de tarefa, o Praxis persiste um pacote auditável de evidências contendo:
- Commit base e patch/diff completo gerado.
- Comandos exatos executados pelo validador, timestamps, tempos de execução e códigos de saída.
- Comparativo objetivo pré/pós (testes que passavam e passaram a falhar, novos testes adicionados, variação no total executado/ignorado).
- Relatório de alertas de integridade.

---

## 3. Regra de Suficiência e Revisão Humana Obrigatória `[CONFIRMADO]`

A automação nunca deve criar falsa sensação de segurança em áreas sem cobertura de testes:

1. **Validação Automatizada Insuficiente:** Se o repositório alvo (ou o módulo modificado pela tarefa) não possuir testes automatizados relevantes, ou se o comando de validação resultar em zero testes exercitados para o código alterado, o Praxis classificará o estado como **`VALIDACAO_INSUFICIENTE`** e exigirá **revisão humana explícita** antes de permitir avanço para integração (mesmo que o projeto opere em Nível 3 ou Nível 4).
2. **Alertas de Integridade:** Qualquer alteração em testes pré-existentes ou arquivos de configuração de teste, mesmo quando legítima (por exemplo, atualizar um teste devido a mudança intencional de requisito), será destacada explicitamente no relatório e impedirá merge autônomo silencioso sem autorização específica.
