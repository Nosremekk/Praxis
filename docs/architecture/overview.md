# Visão Geral da Arquitetura

> **Legenda de Status:**
> - `[CONFIRMADO]` Requisito fundacional ou decisão validada para o projeto.
> - `[PROPOSTO]` Desenho arquitetural adotado como referência inicial, sujeito a refinamento empírico.
> - `[PENDENTE]` Questão em aberto dependente de experimentação futura ou deliberação do proprietário.

---

## 1. Propósito Arquitetural

O **Praxis** é um sistema de orquestração autônoma para agentes de desenvolvimento de software, concebido para operar continuamente de forma segura, econômica e auditável em computadores pessoais e em uma VPS Linux `amd64` com recursos restritos (referência: **4 GB de RAM compartilhada** com outros serviços).

Em vez de atuar como mais um agente gerador de código, o Praxis atua como o **plano de controle determinístico** sobre agentes externos (inicialmente **Antigravity CLI**, futuramente **Codex** e outros): ele planeja e agenda execuções, isola workspaces, controla cotas e riscos financeiros, restringe permissões e valida independentemente os resultados produzidos.

---

## 2. Estilo Arquitetural: Monólito Modular em Go `[CONFIRMADO]`

O Praxis adota o padrão de **monólito modular** compilado em um único binário Go:

- **Baixo overhead operacional:** Dispensa malha de microsserviços, brokers de mensageria externos, contêineres obrigatórios para o núcleo ou servidores de banco de dados dedicados.
- **Fronteiras internas explícitas (`internal/`):** Os módulos comunicam-se por interfaces Go bem definidas no mesmo processo, preservando baixo acoplamento e alta testabilidade unitária.
- **Persistência embarcada futura (`[CONFIRMADO]`):** O estado operacional será persistido localmente em **SQLite** (junto a artefatos em disco para logs e evidências de validação), garantindo recuperação após reinicializações com consumo mínimo de memória.
- **Evolução incremental:** A Fase 1.0 implementa apenas o núcleo mínimo de CLI, configuração e logging estruturado; os demais módulos internos serão introduzidos apenas conforme cada fase do roadmap for autorizada.

---

## 3. Topologia Lógica Alvo `[PROPOSTO]`

O diagrama abaixo representa a arquitetura alvo completa do Praxis ao longo das próximas fases (destacando o que já nasce na Fase 1.0 e o que pertence às fases seguintes):

```mermaid
flowchart TD
    subgraph Interfaces["Camada de Entrada"]
        CLI["CLI Praxis (Fase 1.0: help, version)"]
        WebUI["Interface Web Responsiva Privada (Futura)"]
    end

    subgraph Core["Núcleo Determinístico do Praxis (Monólito Modular Go)"]
        ConfigLog["Configuração & Logging slog (Fase 1.0)"]
        Orch["Orquestrador & Máquina de Estados (Futuro)"]
        Planner["Decompositor de Objetivos & Gerador de Prompts (Futuro)"]
        Sched["Agendador & Janelas Horárias (Futuro)"]
        AuthZ["Motor de Autorização N0-N5 & Escopos (Futuro)"]
        Quota["Gestor de Cotas & Trava Financeira (Futuro)"]
        Val["Validador Independente Determinístico (Futuro)"]
    end

    subgraph Adapters["Camada de Adaptação e Isolamento (Futura)"]
        ProvPort["Interface Agnóstica de Provedor"]
        ACP["Adaptador ACP (JSON-RPC stdio - Preferencial)"]
        CLIStruct["Adaptador CLI Estruturada (Alternativa)"]
        WS["Gestor de Git Worktrees & Isolamento Linux"]
        Store["Persistência SQLite & Repositório de Evidências"]
    end

    subgraph External["Processos Externos Controlados"]
        Agy["Antigravity CLI (agy 1.5.20+)"]
        Codex["Codex / Outros Fornecedores (Futuro)"]
        TestCmd["Suítes de Teste / Compiladores / Git"]
    end

    CLI --> ConfigLog
    CLI --> Orch
    WebUI --> Orch

    Orch --> Planner
    Orch --> Sched
    Orch --> AuthZ
    Orch --> Quota
    Orch --> Val
    Orch --> Store
    Orch --> WS
    Orch --> ProvPort

    ProvPort --> ACP
    ProvPort --> CLIStruct
    ACP --> Agy
    CLIStruct --> Agy
    ACP -.-> Codex
    CLIStruct -.-> Codex

    Val --> WS
    Val --> TestCmd
    Val --> Store
```

---

## 4. Responsabilidades dos Módulos Planejados

### 4.1. Fundação e MVP Operacional Implementado (Fases 1.0–2.4) `[CONFIRMADO]`
- **`cmd/praxis` & `internal/cli`:** Ponto de entrada, parsing determinístico de flags globais e subcomandos (`project`, `task`, `queue`, `tool`, `provider`, `model`, `quota`, `plan`, `grant`, `schedule`, `report`, `inventory`, `contribute`, `self-revalidate`, `self-promote`).
- **`internal/config`:** Carregamento, aplicação de valores padrão seguros, layout XDG (`~/.config/praxis`, `~/.local/share/praxis`) e validação estrita.
- **`internal/logging`:** Logging estruturado baseado exclusivamente em `log/slog` (`text` e `json`).
- **`internal/version`:** Metadados de versão, revisão, plataforma e versão do runtime Go.
- **`internal/storage`:** Persistência ACID em SQLite (migrações `v1`–`v6`), fila operacional com claim atômico, catálogo dinâmico de modelos, observações de cotas, planos versionados, concessões operacionais (`operational_grants`), reservas atômicas de orçamento (`budget_reservations`), configuração do agendador (`schedule_config`), fingerprints de binário (`provider_binary_fingerprints`), linhagem autorizada de commits (`plan_lineage`) e relatórios matinais (`daily_reports`).
- **`internal/provider`:** Contratos agnósticos de fornecedor (`Provider`, `ModelDiscoverer`, `QuotaObserver`), autoridade financeira *fail-closed* (`FinancialAuthority`, `FinancialAccessMode`) e adaptador oficial `antigravity-cli`.
- **`internal/tools`:** Catálogo fechado de ferramentas determinísticas, `ToolCache` isolado por projeto com digest do working tree (`ComputeWorkingTreeDigest`) e `ContextBuilder` agnóstico de fornecedor com entrega verificável.
- **`internal/selector`:** Classificação determinística `T0`–`T4`, perfis operacionais (`economy`, `balanced`, `performance`, `maximum_quality`, `overnight`) e motor de seleção reproduzível.
- **`internal/planner`:** Planos versionados em DAG (`praxis.plan.v1`), 9 templates determinísticos, `AIPlanner` + `ProviderAIPlanner`, `PromptBuilder` versionado (`praxis.prompt.v1`), economia de inferências e bootstrap de modelos.
- **`internal/scheduler`:** Concessões revogáveis (`OperationalGrant`), agendador com suporte a cruzamento de meia-noite e limites para VPS 4 GB, controle de reserva mínima/retomada de cotas, detecção de rotação de binário do provedor (`ProviderBinaryFingerprint`) e relatórios matinais em texto/Markdown/JSON.

### 4.2. Módulos de Domínio Futuros `[PROPOSTO]`
- **Orquestrador e Máquina de Estados:** Recebe objetivos de alto nível, coordena o grafo acíclico dirigido (DAG) de tarefas e dependências, registra checkpoints transacionais e permite pausa, retomada e recuperação pós-reinicialização.
- **Decompositor e Construtor de Prompts:** Transforma especificações em tarefas atômicas com critérios de aceite verificáveis, selecionando o modelo mais econômico capaz de cumprir a etapa e montando prompts enxutos e estruturados.
- **Motor de Autorização e Segurança:** Avalia toda intenção de ação contra o nível de autorização vigente (Nível 0 a Nível 5), concessões específicas da tarefa e políticas obrigatórias intransponíveis.
- **Gestor de Cotas e Segurança Financeira:** Verifica pré-condições financeiras (ausência de cobrança não autorizada), monitora janelas de 5 horas e semanais, respeita grupos compartilhados de modelos e preserva reserva para uso manual humano.
- **Agendador (*Scheduler*):** Controla janelas de execução configuráveis (por exemplo, processamento noturno em horários ociosos), limites rígidos de concorrência e recuos (*backoff* / pausa até renovação de janela).
- **Validador Independente:** Opera separadamente do agente implementador; captura baseline antes das mudanças, executa testes de forma autônoma, compara resultados pré/pós e detecta adulteração ou remoção de testes.
- **Camada de Provedores (`Provider`):** Isola detalhes de protocolo (ACP sobre `stdio` ou CLI estruturada) das regras de negócio do Praxis.
- **Gestor de Workspace e Processos:** Administra `git worktrees` dedicadas por tarefa, grupos de processos, timeouts, higienização de variáveis de ambiente e restrições de CPU/memória.

---

## 5. Princípio da Execução Determinística vs. Inferência `[CONFIRMADO]`

Um erro comum em ferramentas baseadas em agentes é delegar tarefas triviais e determinísticas a modelos de linguagem, desperdiçando cota, aumentando latência e introduzindo não-determinismo.

No Praxis, a divisão é taxativa:

| Executado em Go Nativo (Determinístico, Custo Zero de IA) | Delegado ao Agente de IA (Sob Orçamento e Escopo) |
| :--- | :--- |
| Criação/limpeza de `git worktrees`, branches e inspeção de `git status`/`git diff` | Decomposição semântica complexa de objetivos ambíguos |
| Execução de compiladores, linters e suítes de teste (`exit code`, logs, tempos) | Escrita e refatoração criativa de código e novos testes |
| Detecção de testes removidos, ignorados (`skip`) ou configs adulteradas | Diagnóstico de falhas não triviais de compilação ou lógica |
| Cálculo de janelas de cota, agendamento por horário e controle de timeouts | Revisão semântica complementar quando exigida |
| Aplicação de políticas financeiras, níveis N0–N5 e geração de relatórios factuais | Síntese textual de alto nível apenas quando estritamente útil |

---

## 6. Síntese de Estado Arquitetural

| Tema | Status | Referência |
| :--- | :--- | :--- |
| Linguagem Go (`linux/amd64`) e Monólito Modular | `[CONFIRMADO]` | ADR 0001 |
| Preferência pela biblioteca padrão e parcimônia em dependências | `[CONFIRMADO]` | ADR 0001 |
| Persistência embarcada futura em SQLite | `[CONFIRMADO]` | ADR 0006 |
| Segurança financeira *fail-closed* sem fallback pago | `[CONFIRMADO]` | ADR 0003 / `security-model.md` |
| Validação independente desacoplada do agente | `[CONFIRMADO]` | ADR 0005 / `validation-strategy.md` |
| ACP como transporte preferencial e CLI estruturada como alternativa | `[PROPOSTO]` | ADR 0002 / `provider-interface.md` |
| Níveis de autorização N0 a N5 com escopo por tarefa | `[PROPOSTO]` | ADR 0004 / `security-model.md` |
| Modelo conservador de cotas (5h, semanal, pools, reserva manual) | `[PROPOSTO]` | ADR 0003 / `quota-management.md` |
| Fluxo completo de sessão ACP no Antigravity 1.5.20 | `[PENDENTE]` | `open-questions.md` |
| Mecanismo exato de leitura/sinalização de cota no Antigravity | `[PENDENTE]` | `open-questions.md` |
| Escolha definitiva da licença open source | `[PENDENTE]` | `open-questions.md` |
