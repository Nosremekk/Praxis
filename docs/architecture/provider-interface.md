# Interface Agnóstica de Fornecedores (Provider Interface)

O **Praxis** é arquiteturalmente independente de fornecedor (`[CONFIRMADO]`). Embora o **Antigravity CLI (`agy`)** seja o alvo inicial de integração, todas as interações entre o orquestrador e agentes externos passarão por uma abstração neutra de domínio, permitindo integrar futuramente **Codex** e outros agentes sem reescrever o núcleo de agendamento, validação, cotas ou segurança.

> **Nota da Fase 1.0:** Este documento especifica o contrato arquitetural planejado. Nenhum adaptador ACP ou invocação de agente externo é implementado em código nesta fase.

---

## 1. Princípios de Desacoplamento `[CONFIRMADO]`

1. **Inversão de Dependência:** O domínio do Praxis define o que precisa de um agente (capacidades, verificação de autenticação segura, execução controlada em workspace isolado, eventos estruturados e códigos padronizados de falha). Cada fornecedor implementa um adaptador específico.
2. **Distinção entre Capacidade Anunciada e Validada:** Um adaptador nunca deve habilitar automaticamente uma funcionalidade apenas porque o servidor ACP ou o `--help` do binário a anunciou. Cada capacidade possui estado explícito no adaptador (`Validada`, `AnunciadaNaoValidada`, `Indisponivel`).
3. **Proibição de Vazamento de Tipos Proprietários:** Estruturas específicas como `_meta.antigravity` ou flags exclusivas do `agy` permanecem encapsuladas no pacote futuro do adaptador Antigravity.

---

## 2. Estratégia Dual de Integração `[PROPOSTO]`

A análise experimental do Antigravity CLI `1.5.20` evidenciou dois canais complementares de integração não-interativa:

```mermaid
flowchart LR
    Core["Orquestrador Praxis"] --> Port["Interface Provider (Domínio)"]
    Port --> ACP["Transporte Preferencial: ACP (JSON-RPC 2.0 via stdio)"]
    Port --> CLI["Transporte Alternativo: CLI Estruturada (--print / stream-json)"]
    ACP --> AgyACP["agy acp --stdio --sandbox"]
    CLI --> AgyCLI["agy --print --output-format stream-json --sandbox"]
    ACP -.-> FutureACP["Outros Agentes compatíveis com ACP"]
    CLI -.-> FutureCLI["Codex CLI / Outros Agentes CLI"]
```

### 2.1. Candidato Preferencial: ACP via JSON-RPC 2.0 sobre `stdio` `[PROPOSTO]`
- **Motivação técnica:**
  - Comunicação bidirecional estruturada sobre `stdin`/`stdout` sem depender de parsing frágil de texto livre.
  - Potencial para controle explícito de ciclo de vida de sessão, aprovação granular de ferramentas (*tool permissions*) mediada pelo Praxis e cancelamento limpo.
  - Negociação explícita de versão de protocolo (`protocolVersion: 1`) e inspeção de métodos de autenticação anunciados (`authMethods`).
- **Estado atual de validação:**
  - **Validado:** Inicialização do processo `agy acp` e resposta JSON-RPC ao método `initialize` (`experiments/acp/initialize-response.json`).
  - **Pendente (`[PENDENTE]`):** Métodos exatos de criação/retomada de sessão, envio de prompts, streaming de eventos, interceptação de chamadas de ferramentas e encerramento gracioso.

### 2.2. Alternativa Operacional: CLI Estruturada `[PROPOSTO]`
- **Motivação técnica:**
  - Serve tanto como alternativa para fornecedores que não implementam ACP quanto como contingência técnica caso algum fluxo específico do ACP mostre limitações em execução desassistida.
  - No `agy 1.5.20`, o `cli-help.txt` anuncia suporte a `--print`, `--print-timeout`, `--input-format stream-json`, `--output-format json|stream-json`, `--json-schema`, `--mode` (`plan`, `accept-edits`, `auto`), `--model`, `--effort`, `--sandbox` e `--settings`.
- **Importante (Segurança Financeira):**
  - Alternar de ACP para CLI estruturada significa **trocar apenas o protocolo de transporte local** mantendo rigorosamente o **mesmo provedor e o mesmo método de autenticação autorizado pelo usuário**. Jamais significa alternar para chamadas diretas a APIs HTTP pagas.
- **Estado atual de validação:**
  - **Anunciado (`[PENDENTE]`):** As flags constam em `cli-help.txt`, mas o formato exato dos eventos `stream-json` e o comportamento real de `--sandbox` e `--mode` ainda precisam ser validados experimentalmente na Fase 1.1+.

---

## 3. Contrato Conceitual do `Provider` (Para Fases Futuras) `[PROPOSTO]`

Quando a camada de provedores for implementada em Go, o contrato deverá cobrir cinco responsabilidades centrais:

1. **`Probe(ctx)` — Inspeção Segura e Pré-Voo:**
   - Verifica presença e versão do binário local (sem rede, quando possível).
   - Confere se o ambiente de execução viola políticas financeiras (ex.: detecção de variáveis de chave paga não autorizadas) e se o método de autenticação esperado está íntegro.
2. **`ListModels(ctx)` — Catálogo Normalizado:**
   - Obtém ou reconcilia os modelos suportados com metadados locais configurados pelo usuário (família/grupo de cota, custo relativo estimado, aptidão para planejamento vs. codificação).
   - Nota prática: em `models.txt`, o comando `agy models` emitiu a linha textual `Fetching available models...` antes da tabela tabulada; o parser futuro deverá ignorar cabeçalhos informativos de forma determinística e tolerar indisponibilidade offline.
3. **`StartSession(ctx, SessionSpec)` — Abertura Isolada:**
   - Inicia execução vinculada obrigatoriamente ao diretório da `git worktree` da tarefa, aplicando `context.Context` com timeout, higienização de `env`, grupo de processos isolado e restrições de sandbox conforme o nível de autorização (N0–N5).
4. **`ExecuteTurn(ctx, TurnRequest)` — Execução e Observação:**
   - Envia o prompt estruturado e recebe eventos tipados (progresso, solicitações de permissão de ferramenta caso mediadas via ACP, métricas de uso de tokens se fornecidas pelo protocolo e resultado final).
5. **`ClassifyError(err)` — Taxonomia Canônica de Falhas:**
   - Traduz erros brutos do fornecedor em categorias padronizadas para o orquestrador:
     - `ErrFinancialCheckFailed` *(bloqueio imediato — fail-closed)*
     - `ErrQuotaExhausted` / `ErrRateLimited` *(pausa agendada sem retry agressivo)*
     - `ErrAuthRequired` *(suspensão aguardando login manual do usuário)*
     - `ErrPermissionDenied` *(tentativa de ação acima do nível N0–N5 autorizado)*
     - `ErrTimeout` / `ErrProcessKilled`
     - `ErrProtocolViolation`

---

## 4. Comparativo de Mapeamento Futuro

| Aspecto | Antigravity (`agy`) — Alvo Inicial | Codex / Outros — Alvos Futuros |
| :--- | :--- | :--- |
| **Transporte primário** | `agy acp --stdio --sandbox` (`[PROPOSTO]`) | ACP (se suportado) ou CLI não-interativa JSON |
| **Transporte alternativo** | `agy --print --output-format stream-json --sandbox` | Modo headless estruturado equivalente |
| **Isolamento nativo auxiliar** | Flag `--sandbox` + isolamento Linux do Praxis | Flag de sandbox do CLI + isolamento Linux do Praxis |
| **Autenticação autorizada** | OAuth da conta autorizada (bloqueando API key/ADC não autorizados) | Credencial/plano explicitamente autorizado pelo usuário |
| **Seleção de modelo/esforço** | `--model` / `--effort` (ou parâmetros equivalentes ACP) | Parâmetros equivalentes mapeados pelo adaptador |
