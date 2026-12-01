# Praxis

**Praxis** é um orquestrador autônomo open source de agentes de desenvolvimento de software, escrito em **Go**, independente de fornecedor e projetado para operar com baixo consumo de recursos em computadores pessoais e servidores VPS modestos.

O objetivo do projeto é reduzir a intervenção humana repetitiva no ciclo de engenharia de software — elaboração de prompts, planejamento, decomposição de tarefas, implementação isolada, execução independente de testes, revisão, integração e relatórios — mantendo controle rigoroso sobre **custos financeiros**, **cotas de utilização**, **autorizações operacionais** e **qualidade verificável**.

> **Estado atual — Fase 1.0 (Fundação Arquitetural e Técnica Mínima):**
> O repositório encontra-se na fase fundacional. A arquitetura, o modelo de segurança, as decisões iniciais (ADRs) e o esqueleto mínimo da CLI em Go (`help` e `version`) estão estabelecidos. O motor de orquestração e a comunicação real via ACP **ainda não estão implementados**.

---

## Princípios Fundamentais

1. **Segurança Financeira Inegociável (*Fail-Closed*):** Utiliza exclusivamente recursos autorizados pelo usuário. Nunca compra créditos, nunca habilita cobrança adicional, nunca recorre automaticamente a APIs pagas como fallback e suspende a execução sempre que não puder confirmar uma condição financeira segura.
2. **Independência de Fornecedor:** Arquitetura desacoplada de agentes específicos. O **Antigravity CLI (`agy`)** é o primeiro alvo de integração (com **ACP** sobre `stdio` como candidato preferencial e CLI estruturada como alternativa), mantendo caminho aberto para **Codex** e outros fornecedores.
3. **Economia Determinística:** Operações determinísticas (manipulação de `git worktree`, execução de testes, inspeção de diffs, agendamento, validação de integridade e relatórios) são executadas diretamente pelo binário Go, sem desperdiçar tokens de IA.
4. **Validação Independente:** O Praxis não confia apenas no auto-relato dos agentes. Alterações passarão por verificação determinística independente antes de qualquer avanço de estado.
5. **Autorização Separada de Prioridade:** A urgência de uma tarefa jamais amplia suas permissões. As ações seguem níveis explícitos de autorização (Nível 0 a Nível 5) e escopos revogáveis por tarefa.
6. **Frugalidade de Recursos:** Monólito modular em Go com preferência pela biblioteca padrão, desenhado para operar em Linux `amd64` incluindo VPS compartilhadas com **4 GB de RAM**.

---

## Requisitos de Ambiente (Fase 1.0)

- **Sistema Operacional:** Linux `amd64` (alvo inicial suportado)
- **Go:** `1.22+` (validado localmente com `go1.26.11`)
- **GNU Make:** opcional, para atalhos de automação local

---

## Uso Inicial (CLI Mínima)

Compilar o binário:

```bash
make build
# ou diretamente:
go build -o bin/praxis ./cmd/praxis
```

Comandos disponíveis nesta fase:

```bash
# Exibir ajuda e opções globais
./bin/praxis help

# Exibir informações da versão e plataforma
./bin/praxis version
./bin/praxis version --json
```

Opções globais suportadas na fundação:

- `-config <arquivo>`: caminho opcional para arquivo JSON de configuração mínima.
- `-log-level <debug|info|warn|error>`: nível de logging estruturado (`log/slog`).
- `-log-format <text|json>`: formato de saída de logs.

Executar validações e testes locais:

```bash
make check
```

Ou individualmente:

```bash
go fmt ./...
go vet ./...
go test ./...
go test -race ./...
go build ./cmd/praxis
```

---

## Estrutura do Repositório

```text
.
├── AGENTS.md                        # Diretrizes e restrições obrigatórias para agentes de IA
├── Makefile                         # Automação determinística de build, formatação e testes
├── cmd/
│   └── praxis/                      # Ponto de entrada da CLI do Praxis
├── internal/
│   ├── cli/                         # Despacho dos comandos iniciais (help, version) e flags
│   ├── config/                      # Configuração mínima tipada e validação
│   ├── logging/                     # Inicialização de logging estruturado (log/slog)
│   └── version/                     # Metadados de versão e build
├── docs/
│   ├── architecture/                # Especificações arquiteturais e modelos de domínio
│   │   ├── overview.md              # Visão geral do monólito modular
│   │   ├── requirements.md          # Requisitos funcionais, não-funcionais e restrições
│   │   ├── security-model.md        # Segurança financeira, níveis N0-N5 e isolamento
│   │   ├── provider-interface.md    # Abstração de fornecedores (ACP e CLI estruturada)
│   │   ├── quota-management.md      # Gestão conservadora de cotas e reservas manuais
│   │   └── validation-strategy.md   # Validação independente e detecção de regressões
│   ├── decisions/                   # Architecture Decision Records (ADRs) numeradas
│   ├── research/                    # Evidências coletadas e questões abertas
│   │   ├── antigravity/             # Capturas reais do Antigravity CLI 1.5.20 e findings
│   │   └── open-questions.md        # Questões técnicas e de produto pendentes
│   └── roadmap.md                   # Planejamento incremental por fases
└── experiments/
    └── acp/                         # Evidências experimentais brutas do handshake ACP
```

---

## Licença

**Pendente de definição (`[PENDENTE]`).**

O Praxis foi concebido como um projeto open source, porém a escolha definitiva da licença depende de aprovação explícita do proprietário do projeto. Até que uma licença seja formalmente adicionada ao repositório, todos os direitos permanecem reservados ao autor/proprietário.
