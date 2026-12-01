# Registros de Decisão Arquitetural (ADRs)

Este diretório armazena as **Architecture Decision Records (ADRs)** numeradas do projeto **Praxis**.

---

## Convenção de Classificação

Para manter rigor sobre o grau de maturidade de cada escolha, todas as ADRs classificam explicitamente seus elementos em três estados:

- **`Confirmada`**: Decisão fundacional estabelecida nos requisitos do projeto ou validada experimentalmente.
- **`Proposta`**: Desenho técnico adotado como linha de base arquitetural, sujeito a validação empírica antes ou durante a implementação da fase correspondente.
- **`Pendente`**: Detalhe técnico ou decisório ainda em aberto, vinculado a entradas em `docs/research/open-questions.md`.

---

## Índice de ADRs

| Número | Título | Status Geral | Escopo Principal |
| :---: | :--- | :--- | :--- |
| [0001](./0001-linguagem-go-e-monolito-modular.md) | Adoção de Go, Biblioteca Padrão Prioritária e Monólito Modular | **Confirmada** | Linguagem, estilo arquitetural, consumo de recursos (`linux/amd64`, VPS 4 GB) |
| [0002](./0002-integracao-agnostica-via-acp-e-cli-estruturada.md) | Abstração Agnóstica de Fornecedores com ACP Preferencial e CLI Alternativa | **Proposta** *(princípio confirmado; protocolo pós-handshake pendente)* | Desacoplamento Antigravity/Codex, ACP sobre `stdio`, fallback técnico CLI |
| [0003](./0003-seguranca-financeira-fail-closed-e-gestao-de-cotas.md) | Segurança Financeira *Fail-Closed* e Gestão Conservadora de Cotas | **Confirmada** *(política)* / **Proposta** *(mecânica de pools)* | Bloqueio de APIs pagas, janelas 5h/semanal, reservas manuais, estados desconhecidos |
| [0004](./0004-autorizacao-em-niveis-separada-de-prioridade.md) | Separação entre Prioridade e Autorização em Níveis (N0–N5) | **Proposta** *(invariantes confirmadas)* | Níveis N0–N5, concessões escopadas por tarefa e revogação |
| [0005](./0005-validacao-deterministica-independente-e-worktrees.md) | Validação Determinística Independente e Isolamento com Git Worktrees | **Confirmada** *(princípio)* / **Proposta** *(pipeline)* | Anti-adulteração de testes, baseline pré/pós, separação agente/validador |
| [0006](./0006-persistencia-futura-sqlite-e-parcimonia-de-ia.md) | Persistência Embarcada Futura em SQLite e *Deterministic First* | **Confirmada** *(diretriz)* | Estado durável pós-reboot, *Deterministic First* e economia de tokens |
| [0007](./0007-driver-sqlite-e-estrategia-de-persistencia.md) | Comparativo de Drivers SQLite em Go e Estratégia de Persistência | **Confirmada** | `modernc.org/sqlite v1.64.0`, transações, recuperação e migrações |
| [0008](./0008-arquitetura-de-isolamento-e-execution-backend.md) | Arquitetura Híbrida de Isolamento (Podman Rootless + Bubblewrap) e `ExecutionBackend` | **Aprovada Condicionadamente** | Isolamento de agentes vs. validador, cgroups v2, `pasta`, perfis dedicados, evolução OCI/ACP |
