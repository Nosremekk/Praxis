# Experimentos de Transporte ACP — Fase 1.1 (Offline / Zero Inferência)

- **Data:** 2026-12-01
- **Binário observado localmente:** `agy 1.5.21` (evidências históricas da Fase 1.0 em `experiments/acp/initialize-*.{json,log}` capturadas em `1.5.20` permanecem intocadas).
- **Ambiente de execução:** Sandbox local sem acesso à rede (`0` inferências, `0` consumo de cota, `0` cobrança).

---

## 1. Experimentos Executados (Comprovadamente Livres de Inferência)

### Exp. 01 — Handshake ACP, Framing JSON-RPC e Encerramento por EOF
- **Comando sanitizado:**
  `agy acp --stdio < 01-initialize-request.jsonl > 01-initialize-response.jsonl 2> 01-initialize-stderr.log`
- **Código de saída:** `0`
- **Achados validados:**
  - Framing **NDJSON** (uma mensagem JSON-RPC 2.0 por linha, sem cabeçalho `Content-Length`).
  - Resposta válida (`protocolVersion: 1`, `agentInfo.version: "1.5.21"`), listando os mesmos 4 `authMethods` (`oauth-personal`, `oauth-business`, `gemini-api-key`, `agent-platform`).
  - Fechamento limpo (`exit 0`) ao atingir EOF em `stdin`.
  - Separação limpa entre `stdout` (somente JSON-RPC) e `stderr` (logs operacionais). Quando o diretório padrão de log não é gravável, o servidor faz fallback seguro para `stderr` sem corromper `stdout` (em execuções futuras do Praxis, recomenda-se passar `--log-file` apontando para diretório controlado da tarefa).

### Exp. 02 — Negociação de Versão (`protocolVersion: 999`)
- **Comando sanitizado:**
  `agy acp --stdio < 02-version-negotiation-request.jsonl > 02-version-negotiation-response.jsonl 2> 02-version-negotiation-stderr.log`
- **Código de saída:** `0`
- **Achado validado:** Diante de `protocolVersion: 999`, o servidor negocia downgrade silencioso retornando `protocolVersion: 1` (não retorna erro JSON-RPC). O cliente ACP do Praxis deverá validar explicitamente se a versão devolvida é compatível.

### Exp. 03 — Mensagens Inválidas e Método Inexistente
- **Entradas (`03-invalid-messages-request.jsonl`):**
  1. `initialize` (`id: 1`)
  2. `{not-valid-json` (JSON malformado)
  3. `praxis/nonexistent` (`id: 2`)
- **Código de saída:** `0`
- **Achados críticos validados:**
  - **Concorrência / Respostas fora de ordem:** A resposta de `id: 2` (`{"error":{"code":-32601,"message":"Method not found: praxis/nonexistent"}}`) foi emitida em `stdout` **antes** da resposta de `id: 1` (`initialize`). O cliente ACP do Praxis **deve** correlacionar respostas por `id`, nunca assumindo ordem FIFO.
  - **JSON malformado:** `{not-valid-json` foi ignorado silenciosamente sem retornar `-32700` nem derrubar o processo.

---

## 2. Experimentos Preparados — Aguardando Aprovação Posterior (NÃO EXECUTADOS)

Os experimentos abaixo **não foram executados** na Fase 1.1 porque podem exigir rede, autenticação ativa, abrir sessão remota, disparar inferência ou consumir cota:

| ID | Alvo | Payloads / Comandos Preparados | Motivo da Retenção |
| :--- | :--- | :--- | :--- |
| **EXP-P1** | Ciclo de sessão ACP (`session/new`, `session/list`, `session/close`) | `initialize` -> `{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"<TEMP_DIR>","mcpServers":[]}}` -> `session/close` | Pode acionar verificação de autenticação/rede remota e inspecionar `_meta.antigravity.tier`. |
| **EXP-P2** | Turno mínimo ACP + eventos `session/update` + `session/cancel` | `session/prompt` com prompt mínimo determinístico + teste paralelo de `session/cancel` | **Dispara inferência real e consome cota.** |
| **EXP-P3** | CLI estruturada (`--print --output-format stream-json --sandbox`) | `agy --print --output-format stream-json --sandbox --print-timeout 30s "<PROMPT_MINIMO>"` | **Dispara inferência real e consome cota.** |
| **EXP-P4** | Comportamento real de timeout / `SIGTERM` durante turno ativo | Interrupção controlada de sessão ativa e medição de RSS/CPU (`OQ-08`) | Depende de sessão ativa (EXP-P1/P2). |
| **EXP-P5** | Verificação financeira e sinais oficiais de cota | Inspeção de metadados de resposta de `session/new` / `session/prompt` para confirmar se existe campo oficial de plano/billing ou erro estruturado de cota | Depende de sessão autenticada autorizada. |

---

## 3. Pesquisa de Conformidade com Termos Oficiais (Acessado em 2026-12-01)

### Fontes Consultadas
1. **Especificação oficial do Agent Client Protocol (ACP):** `agentclientprotocol.com` (consultado em 2026-12-01) — confirma o padrão aberto NDJSON sobre `stdio` (`initialize`, `session/new`, `session/prompt`, `session/update`, `session/cancel`) voltado à integração entre clientes locais (IDEs/editores) e agentes.
2. **Documentação e discussões públicas sobre Google Gemini CLI / Gemini Code Assist / Antigravity:** referências em `geminicli.com`, `google.dev`, `google.com` e repositórios públicos no `github.com` (consultado em 2026-12-01).

### Achados e Incertezas (Sem Conclusão Jurídica Inventada)
- **Risco relevante identificado:** Diretrizes e relatos públicos ligados a ferramentas de CLI/Code Assist do Google indicam distinção entre **uso interativo assistido por humano** (contas pessoais/OAuth) e **orquestração automatizada desassistida em background** (loops headless/daemons). Há relatos documentados de bloqueio automático de contas (*"This service has been disabled in this account for violation of Terms of Service"*) quando contas de produto/OAuth são acopladas a wrappers automatizados não aprovados, enquanto fluxos programáticos desassistidos costumam ser direcionados a APIs pagas (Gemini API / Vertex AI).
- **Incertezas em aberto:**
  1. Não foi possível verificar o texto contratual integral e específico vigente para a conta/plano do proprietário no **Antigravity CLI (`1.5.21`)** nem se o uso supervisionado local via protocolo oficial **`agy acp`** (com humano no circuito, como no Project Self) recebe enquadramento distinto de loops desassistidos em VPS.
  2. **Implicação operacional (`[CONFIRMADO]`):** Antes de habilitar qualquer execução autônoma em background ou VPS na conta pessoal OAuth, o proprietário deve revisar diretamente os Termos de Uso aplicáveis ao seu plano do Antigravity (e futuros provedores como Codex).
