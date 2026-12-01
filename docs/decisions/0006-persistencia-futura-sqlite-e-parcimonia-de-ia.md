# ADR 0006: Persistência Embarcada Futura em SQLite e Execução Determinística sem IA

- **Data:** 2026-12-01
- **Status:** **Confirmada** *(Escolha conceitual do SQLite e regra de economia determinística)* / **Pendente** *(Seleção da biblioteca Go na fase de persistência)*

---

## Contexto

O Praxis precisará manter estado durável de objetivos, filas de tarefas, dependências, autorizações revogáveis, janelas de cota (5h e semanal), checkpoints de retomada e histórico de validações, inclusive recuperando-se de reinicializações da máquina ou da VPS de 4 GB de RAM. Também precisará servir futuramente uma interface web responsiva privada.

Ao mesmo tempo, cada invocação de LLM consome cota preciosa do usuário e adiciona variabilidade.

## Decisão

### Confirmado
1. **SQLite como Persistência Futura:** O armazenamento estruturado do Praxis será implementado sobre **SQLite** em arquivo local, dispensando processos externos como PostgreSQL/MySQL/Redis.
2. **Não-Introdução Prematura na Fase 1.0:** Nenhum pacote ou dependência de SQLite será adicionado ao `go.mod` na Fase 1.0 (evitando dependências ociosas antes da modelagem do schema na Fase 1.2).
3. **Princípio *Deterministic First* (`[CONFIRMADO]`):** O Praxis não utiliza inteligência artificial para operações resolvíveis por algoritmos, ferramentas convencionais ou regras determinísticas.
   - O núcleo permanece em **Go**. Ferramentas especializadas podem usar Python, C, Bash, SQL ou utilitários Linux apenas quando houver justificativa técnica real, sem introduzir runtimes obrigatórios sem necessidade comprovada.
   - Operações estritamente determinísticas (sem inferência): manipulação de arquivos, operações Git, comparação de diffs, hashes/integridade, execução de testes, compilação, análise estática, agendamento, consultas SQL, geração de relatórios factuais, coleta de métricas, processamento de JSON, montagem de prompts por templates, aplicação de políticas e controle de processos.
   - A IA é reservada exclusivamente para interpretação semântica, planejamento não trivial, investigação complexa ou geração de soluções inéditas — e nunca para decidir regras determinísticas nem para converter automaticamente falhas determinísticas em chamadas de IA.

### Proposto
- Combinar SQLite (para metadados transacionais, estados, filas e métricas de cota) com arquivos imutáveis organizados no diretório local de dados (`.praxis/`) para logs extensos de `stdout`/`stderr` e patches de evidência, evitando inflar páginas do banco.
- Construir a futura interface web responsiva utilizando `net/http` e `html/template` da biblioteca padrão do Go com ativos enxutos, mantendo consumo mínimo de memória na VPS.

### Pendente
- Escolha fundamentada (em ADR futura na Fase 1.2) entre driver SQLite puro em Go sem `cgo` versus driver com `cgo` (`OQ-09`).

## Consequências

- **Positivas:** Backup trivial (arquivo único + pasta de evidências), transações ACID locais para retomada segura pós-reboot, zero consumo de RAM com SGBD externo e economia substancial de tokens da franquia do usuário.
- **Negativas / Trade-offs:** Escritas no SQLite são serializadas em nó único, o que é perfeitamente adequado ao modelo de monólito modular com baixa concorrência do Praxis.
