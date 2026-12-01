# Descobertas Experimentais — Antigravity CLI (`1.5.20`)

Este documento consolida rigorosamente o que foi **validado experimentalmente**, o que foi apenas **anunciado** em mensagens de ajuda ou handshake inicial, e quais **lacunas e riscos** emergiram da auditoria dos artefatos existentes em `docs/research/antigravity/` e `experiments/acp/`.

> **Regra de Rigor:** Nenhum arquivo bruto de evidência foi modificado. Capacidades listadas abaixo como *Anunciadas* **não devem** ser assumidas como funcionais até passarem por testes reproduzíveis dedicados em fases futuras.

---

## 1. Inventário de Evidências Auditadas

| Arquivo | Tamanho / Estado | Conteúdo Observado |
| :--- | :--- | :--- |
| `docs/research/antigravity/version.txt` | 7 bytes | Versão instalada do binário: `1.5.20`. |
| `docs/research/antigravity/cli-help.txt` | 45 linhas | Flags globais e subcomandos anunciados de `agy`. |
| `docs/research/antigravity/acp-help.txt` | 32 linhas | Flags anunciadas do subcomando `agy acp`. |
| `docs/research/antigravity/models.txt` | 28 linhas | Linha de progresso seguida por 27 pares `id<TAB>Nome Legível`. |
| `docs/research/antigravity/agents.txt` | **0 bytes (vazio)** | Captura vazia; não documenta agentes disponíveis. |
| `docs/research/antigravity/conversations-help.txt` | 8 linhas | Subcomandos `list`, `clean`, `compact` (sem flags detalhadas). |
| `docs/research/antigravity/remote-control-help.txt` | 8 linhas | Subcomandos `start`, `status`, `stop` (sem flags detalhadas). |
| `experiments/acp/initialize-response.json` | 1 linha JSON | Resposta JSON-RPC 2.0 (`id: 1`) do método `initialize`. |
| `experiments/acp/initialize-stderr.log` | **0 bytes (vazio)** | Nenhum erro ou warning emitido em `stderr` durante o handshake. |

---

## 2. Matriz: Validado vs. Apenas Anunciado

### 2.1. Experimentalmente Validado `[CONFIRMADO]`
1. **Presença e versão do CLI:** O executável `agy` responde na versão `1.5.20` em ambiente Linux `amd64`.
2. **Handshake inicial ACP sobre `stdio`:** O servidor `agy acp` responde com JSON-RPC 2.0 válido (`protocolVersion: 1`, `agentInfo.name: "Antigravity ACP Server"`, `agentInfo.version: "1.5.20"`) e `stderr` limpo no momento da inicialização.
3. **Listagem básica de modelos:** O subcomando `models` consulta e retorna uma lista tabulada de identificadores e nomes de exibição (27 entradas no momento da captura).

### 2.2. Apenas Anunciado — Não Validado Experimentalmente `[PENDENTE]`
1. **Ciclo de sessão ACP:** Embora `initialize-response.json` anuncie `loadSession: true` e `sessionCapabilities` (`resume`, `close`, `load`, `list`, `additionalDirectories`), nenhuma chamada real de criação, listagem, envio de prompt, cancelamento ou fechamento foi executada e registrada ainda.
2. **Capacidades de prompt e extensões `_meta`:**
   - `promptCapabilities`: `image: true`, `audio: false`, `embeddedContext: true`.
   - `_meta.antigravity`: `tier: true` e `systemPrompt.append: true`. Não há documentação empírica no repositório sobre o payload exato aceito/retornado por esses campos.
3. **Execução não-interativa via CLI estruturada:** Flags `--print` (`-p`), `--print-timeout`, `--input-format stream-json`, `--output-format json|stream-json`, `--json-schema`, `--mode` (`accept-edits`, `auto`, `plan`), `--effort` e `--settings` constam em `cli-help.txt`, mas não há capturas reais de execução nem validação de schemas de saída.
4. **Mecanismos de isolamento e multiprogramação do `agy`:**
   - `--sandbox` ("Run in a sandbox with terminal restrictions enabled") aparece tanto em `agy` quanto em `agy acp`, mas suas restrições reais no Linux (rede, filesystem, syscalls) ainda não foram testadas.
   - `--process-per-session` em `agy acp` anuncia isolamento por processo worker, porém o impacto em consumo de RAM (crítico para VPS de 4 GB) permanece não medido.
5. **Gestão de conversas salvas:** `agy conversations list|clean|compact` pode ser útil para higiene de disco e economia de contexto, mas seu formato de saída e efeitos colaterais não foram testados.

---

## 3. Achados Críticos, Inconsistências e Riscos Técnicos

### 3.1. Risco Financeiro Direto nos Métodos de Autenticação Anunciados
Em `experiments/acp/initialize-response.json`, o array `authMethods` anuncia quatro mecanismos:
- `oauth-personal` (*Log in with Google*)
- `oauth-business` (*Log in with Gemini Enterprise*)
- `gemini-api-key` (*Gemini API key*)
- `agent-platform` (*Gemini Enterprise Agent Platform / Vertex AI com Application Default Credentials*)

**Implicação arquitetural:** Os dois últimos métodos (`gemini-api-key` e `agent-platform`) podem incorrer em faturamento direto por uso caso chaves ou credenciais ADC existam no ambiente. O Praxis precisará higienizar variáveis de ambiente e validar explicitamente o método ativo antes de qualquer sessão.

### 3.2. Ausência de Interface Visível de Consulta de Cotas
Não existe subcomando `quota`, `limits` ou `usage` em `cli-help.txt`. Além disso, `models.txt` não expõe custos relativos nem agrupamento de franquia entre os 27 modelos listados (que incluem modelos Gemini 4 Neon/Carbon/Argon/Hydrogen, Orchestrator, Gemini 3.8 Flash, Claude Opus/Sonnet 5.5 e GPT-OSS 120B).
**Implicação arquitetural:** O Praxis deve implementar contabilidade local conservadora por janelas (5h e semanal), pools configuráveis e reação imediata a erros de limite, tratando o saldo real no servidor como `desconhecido` enquanto não houver mecanismo oficial validado.

### 3.3. Poluição de `stdout` em Comandos Informativos
Em `models.txt`, a linha 1 contém `Fetching available models...` no mesmo fluxo das linhas `id<TAB>Display Name`, além de depender potencialmente de conectividade remota ("Fetching...").
**Implicação arquitetural:** Parsers determinísticos em Go nunca devem assumir que todas as linhas de `stdout` de subcomandos auxiliares da CLI seguem formato tabular puro.

### 3.4. Sinais de Transição Interna no Protocolo e nas Flags
- No JSON de `initialize`, campos aparecem duplicados em `camelCase` e `snake_case` (`loadSession` e `load_session`; `sessionCapabilities` e `session_capabilities`).
- Em `acp-help.txt`, diversas flags aparecem duplicadas com hífen e underscore (`--app-data-dir` / `--app_data_dir`, `--gemini-dir` / `--gemini_dir`, `--disable-telemetry` / `--disable_telemetry`), além de expor flags internas (`--is_google3_workspace`, `--use_stubby_auth`, `--cloud_code_endpoint` com default `https://daily-cloudcode-pa.googleapis.com`).
**Implicação arquitetural:** O contrato externo do `agy acp` pode sofrer ajustes entre versões menores (`1.5.x` -> `1.6.x`). Isso reforça a decisão de isolar totalmente o protocolo atrás da interface `Provider` e fixar/verificar versões compatíveis.

### 3.5. Lacunas nos Artefatos de Pesquisa Existentes
1. `docs/research/antigravity/agents.txt` está vazio (`0 bytes`), deixando em aberto se o comando `agy agents` requer flags adicionais, autenticação específica ou se não havia agentes customizados registrados.
2. Em `experiments/acp/`, foi preservada a resposta (`initialize-response.json`), mas não o arquivo contendo a mensagem JSON-RPC exata de requisição enviada em `stdin` nem o comando exato utilizado para invocá-lo. Nos próximos experimentos (Fase 1.1), tanto o `request` quanto o comando/ambiente sanitizado deverão ser versionados junto ao `response`.
3. Presença da flag `--dangerously-skip-permissions` tanto na CLI principal quanto no `agy acp`, exigindo bloqueio explícito por política no código futuro do Praxis para garantir que jamais seja passada.
