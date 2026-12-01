# ADR 0001: Adoção de Go, Biblioteca Padrão Prioritária e Monólito Modular

- **Data:** 2026-12-01
- **Status:** **Confirmada**

---

## Contexto

O Praxis precisa operar continuamente como orquestrador de agentes de desenvolvimento tanto em máquinas pessoais quanto em uma **VPS Linux `amd64` compartilhada com apenas 4 GB de RAM**, dividindo CPU, memória e disco com outros serviços. Ao mesmo tempo, o sistema coordenará subprocessos concorrentes, timeouts rígidos, manipulação de arquivos/Git, persistência local e futura interface web privada.

Soluções baseadas em runtimes pesados, cadeias extensas de dependências transitivas ou arquiteturas distribuídas (múltiplos contêineres, filas externas, bancos cliente-servidor) elevariam desnecessariamente a superfície de ataque, o consumo de memória em repouso e o custo de manutenção.

## Decisão

### Confirmado
1. **Linguagem Principal:** Adotar **Go** (inicialmente validado em `go 1.26` para `linux/amd64`) como linguagem principal do projeto.
2. **Estilo Arquitetural:** Estruturar o Praxis como um **monólito modular** compilado em binário único (`cmd/praxis`), com pacotes internos coesos sob `internal/`.
3. **Biblioteca Padrão em Primeiro Lugar:** Utilizar prioritariamente pacotes nativos do Go (`log/slog`, `flag`, `encoding/json`, `context`, `os/exec`, `net/http`, `testing`, etc.).
4. **Controle Estrito de Dependências:** Proibir a adição de bibliotecas externas sem justificativa técnica objetiva e registro explícito. Na Fase 1.0, o módulo `praxis` opera com **zero dependências externas**.

### Proposto
- Organizar a evolução futura dos módulos internos por domínios claros (`config`, `logging`, `version`, `cli` na Fase 1.0; futuramente `provider`, `quota`, `authz`, `validator`, `workspace`, `scheduler`, `store`, `orchestrator`, `webui`), criando pacotes somente quando houver implementação real autorizada.

### Pendente
- Avaliação futura de mecanismos auxiliares de empacotamento/distribuição multiplataforma após estabilização em `linux/amd64`.

## Consequências

- **Positivas:** Binário único de inicialização instantânea, baixíssimo consumo de RAM/CPU pelo orquestrador, concorrência nativa com cancelamento via `context.Context`, detector de condições de corrida integrado (`go test -race`) e auditoria trivial de cadeia de suprimentos.
- **Negativas / Trade-offs:** Exige escrita explícita de estruturas de CLI, configuração e validação sem atalhos de frameworks opinativos, o que é intencionalmente aceito em troca de previsibilidade e longevidade.
