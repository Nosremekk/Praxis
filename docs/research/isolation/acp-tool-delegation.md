# Investigação Prioritária: ACP (`agy 1.5.21`) e Separação de Credenciais

## 1. Experimento Offline Executado (Sem Inferência)

Em `2026-12-01`, foi executado exclusivamente o handshake JSON-RPC `initialize` contra `agy acp --stdio` (`1.5.21`) com `HOME` temporário descartável e ambiente sanitizado, anunciando `clientCapabilities: {fs: {readTextFile: true, writeTextFile: true}, terminal: true}`:

- **Resultado:** `exit 0`, `stderr` vazio, resposta JSON-RPC 2.0 válida (`protocolVersion: 1`, `agentInfo: {"name":"Antigravity ACP Server","version":"1.5.21"}`).
- **Capacidades anunciadas pelo servidor:**
  - `loadSession: true`
  - `promptCapabilities`: `image: true`, `audio: false`, `embeddedContext: true`
  - `sessionCapabilities`: `resume`, `close`, `load`, `list`, `additionalDirectories`
  - `auth`: `logout`
  - `_meta.antigravity`: `tier: true`, `systemPrompt.append: true`
  - `authMethods`: `oauth-personal`, `oauth-business`, `gemini-api-key`, `agent-platform`

## 2. Separação Epistemológica Rigorosa

| Dimensão | O que o Protocolo ACP Permite | O que o Antigravity 1.5.21 Anuncia | O que Foi Comprovado Experimentalmente | O que Permanece Desconhecido |
| :--- | :--- | :--- | :--- | :--- |
| **Handshake `initialize`** | Negociação de versão e capacidades. | `protocolVersion: 1`, `agentCapabilities`, `authMethods`. | **Confirmado** (`1.5.20` e `1.5.21`, offline). | — |
| **Ciclo de sessão (`session/new`, `load`, `resume`, `close`)** | Gerenciamento completo de sessões. | Anunciado em `sessionCapabilities`. | Não testado (exige sessão ativa). | Payloads exatos e se `session/new` dispara rede/telemetria. |
| **Delegação de filesystem e terminal (`fs/*`, `terminal/create`)** | Cliente pode anunciar `clientCapabilities` para executar leitura/escrita e comandos no lado do cliente. | `initialize` aceita `clientCapabilities` sem erro, mas **não** anuncia flag para desabilitar ferramentas internas. | Apenas aceitação no `initialize`. | **Crítico:** se `agy acp` realmente delega 100% das ferramentas ao cliente ACP ou continua executando ferramentas nativas internamente no próprio processo do servidor. |
| **Permissões (`session/request_permission`)** | Mediação interativa/programática antes de ações sensíveis. | Documentação oficial descreve engine `Deny > Ask > Allow` e presets. | Não testado em sessão real. | Se o cliente ACP recebe 100% das chamadas de ferramentas ou apenas subconjunto fora do sandbox interno. |
| **MCP (`agy mcp`)** | Delegação de ferramentas externas via servidores MCP. | `agy mcp add/remove/list/enable/disable` disponível. | Ajuda CLI verificada. | Se é possível desabilitar **todas** as ferramentas built-in do `agy` deixando apenas um servidor MCP controlado pelo Praxis. |
| **Controle financeiro por sessão** | Fora da especificação padrão ACP. | `agy acp --help` **não** lista `--settings` (ao contrário de `agy --print`). | Confirmado via `acp-help.txt`. | Se existe parâmetro `_meta` ou equivalente para impor `useG1Credits: false` por sessão ACP. |
| **Telemetria (modelo, ferramentas, uso)** | Via notificações `session/update`. | `_meta.antigravity.tier: true`. | Não testado em sessão real. | Se `session/update` expõe `model`, `tool_calls` e `usage` completos (que faltaram em `--output-format json`). |

## 3. Viabilidade da Arquitetura B (Broker Autenticado + Worker Separado)

- **Conclusão atual:** **Inconclusiva** *(não comprovada para a primeira contribuição real com `agy 1.5.21`)*, por três razões objetivas:
  1. Ainda não foi comprovado nem refutado experimentalmente se `agy acp` desabilita ferramentas internas quando `clientCapabilities` é fornecido.
  2. `agy acp` não expõe `--settings '{"useG1Credits":false}'` na CLI, reduzindo a visibilidade de garantia financeira por sessão em comparação ao transporte `agy --print`.
  3. Exige experimentos adicionais de sessão (`session/new` + `session/prompt`) ainda não autorizados.
- **Viabilidade de longo prazo:** Mantida como objetivo arquitetural futuro caso fornecedores (Antigravity ACP/MCP ou Codex) comprovem delegação integral de ferramentas ao worker isolado do Praxis.
