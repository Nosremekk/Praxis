# Investigação Oficial — Conformidade (1.5B-01), Condição Financeira (1.5B-02) e Plano da Primeira Inferência

- **Data da pesquisa:** 2026-12-01
- **Escopo:** Específico para **Google Antigravity CLI (`agy`)**, **ACP**, **autenticação pessoal OAuth** e **Google AI Pro** (sem extrapolar automaticamente regras do Gemini CLI).

---

## 1. Investigação 1.5B-01 — Conformidade Contratual por Modalidade

### Fontes Consultadas (2026-12-01)
1. **Google Antigravity — Documentação oficial (`https://antigravity.google` e `https://antigravity.google/docs`):**
   - Documentação de créditos e configuração `useG1Credits` em `~/.gemini/antigravity-cli/settings.json` (e `/config` ou `/settings` -> **Use AI Credits**): quando `false`, bloqueia fallback para AI Credits ao esgotar a cota base da assinatura Google AI Pro.
   - Documentação de CLI Print Mode (`-p` / `--print`), Terminal Sandbox (`--sandbox`, namespaces Linux / Seatbelt macOS, protegendo `~/.ssh`, `~/.env`, `~/.docker`, `~/.kube`) e ACP (`agy acp` para editores via `stdio`).
2. **Google Developers (`https://google.dev` e `https://google.com`):**
   - Diferenciação entre execução local do binário oficial não modificado (`agy -p`, `agy acp`) com sessão OAuth gerenciada pelo próprio cliente vs. shims/proxies de terceiros que extraem ou retransmitem tokens OAuth (vedados pela Seção 6 dos Termos Adicionais do Antigravity).
3. **Referências secundárias de acompanhamento de atualizações de ToS (`9to5google.com`, `github.com`):**
   - Registro de que infrações de política no Antigravity resultam em suspensão do acesso ao Antigravity/CLI (com recurso de apelação), sem afetar a conta Google principal.
4. **Inspeção local determinística do binário oficial (`agy 1.5.21`):**
   - `agy --help` (`docs/research/antigravity/cli-help.txt`): confirma `--settings` ("Settings for this session only, never saved: a JSON object of settings.json keys, inline or as a file path"), `--print` (`-p`), `--print-timeout`, `--output-format json|stream-json`, `--mode plan|accept-edits|auto`, `--sandbox`, `--disable-slash-commands`.
   - `agy acp --help` (`docs/research/antigravity/acp-help.txt`): **não** expõe `--settings`, `--model`, `--effort`, `--mode` nem `--disable-slash-commands`.

### Diferenciação por Regime de Execução

| Regime de Execução | Classificação | Fundamentação e Limites Observados |
| :--- | :---: | :--- |
| **Execução local supervisionada (`agy`, `agy -p`, `agy acp`)** | **Permitida** *(usando binário oficial não modificado)* | Uso direto na máquina do proprietário com supervisão humana e sessão OAuth gerenciada exclusivamente pelo `agy`. |
| **Execução headless pessoal (`agy -p` em scripts/workflows próprios)** | **Permitida** *(para workflows pessoais no harness oficial)* | Suportada explicitamente por `--print` (`-p`) com `--output-format json`, sem extração de tokens nem proxies de terceiros. |
| **Automação desassistida (ex.: cron / loops noturnos)** | **Não esclarecida / Requer cautela** | Ausência de proibição explícita para scripts pessoais não equivale a autorização comprovada para loops autônomos desassistidos sob conta consumidor Google AI Pro. |
| **Execução contínua em VPS remota** | **Não esclarecida pelas fontes disponíveis** | Não há autorização explícita documentada para daemon contínuo em VPS com OAuth pessoal Google AI Pro; permanece **fora do escopo** desta fase. |
| **Proxies/shims de terceiros ou extração de OAuth** | **Proibida** | Expressamente vedada; o Praxis jamais lê, copia ou retransmite credenciais OAuth do `agy`. |

---

## 2. Investigação 1.5B-02 — Condição Financeira (Google AI Pro) e Precedência de `useG1Credits`

### Fatos Observados
1. **Assinatura e créditos do proprietário:** Google AI Pro ativo, `Use AI Credits` desabilitado na interface interativa e saldo **zero** de AI Credits no Google One. O proprietário **não autoriza gastos adicionais**.
2. **Mecanismo oficial documentado (`useG1Credits`):**
   - Em `~/.gemini/antigravity-cli/settings.json`, `"useG1Credits": false` instrui o `agy` a **não** consumir AI Credits quando a cota base da assinatura (janelas renováveis de 5h e semanal) se esgotar, interrompendo a execução com erro de limite.
   - No transporte CLI (`agy --print`), a flag `--settings '{"useG1Credits": false}'` aplica a configuração **apenas para a sessão atual sem persistir** em disco (`cli-help.txt`), atuando em precedência de sessão sobre `settings.json` (sem alterar configurações globais do usuário).
   - No transporte ACP (`agy acp`), a flag `--settings` **não existe** em `acp-help.txt`, de modo que o controle dependeria exclusivamente do `settings.json` global do usuário.
3. **Limitações documentadas e princípio de rigor (*Fail-Closed*):**
   - Não existe comando oficial em `agy` que retorne em JSON o estado da assinatura, saldo de créditos e estado efetivo de `useG1Credits` no servidor antes de iniciar uma inferência.
   - **Regra inegociável:** Assinatura HMAC interna (`FinancialAuthority`), sanitização de ambiente (`BuildSafeEnv`), `--settings '{"useG1Credits": false}'` e saldo zero informado pelo proprietário são **camadas defensivas complementares**, mas **nenhuma delas isoladamente prova criptograficamente que o servidor remoto do fornecedor não aplicaria cobrança**. Portanto, a execução real continua exigindo revisão e autorização explícita do proprietário.

---

## 3. Comparação Objetiva de Transportes: `agy acp` vs. `agy --print`

| Critério | Transporte A: ACP (`agy acp`) | Transporte B: CLI não interativo (`agy --print`) |
| :--- | :--- | :--- |
| **Controle financeiro verificável** | Depende apenas do `settings.json` global (`--settings` ausente em `acp-help.txt`) + `BuildSafeEnv`. | **Superior:** aceita `--settings '{"useG1Credits": false}'` efêmero por sessão + `BuildSafeEnv`. |
| **Configuração por sessão** | Flags de modelo/esforço/modo/settings ausentes na CLI; depende de schemas `session/new` não validados (`OQ-02`). | **Completa e explícita:** `--model`, `--effort`, `--mode`, `--sandbox`, `--disable-slash-commands`, `--settings`. |
| **Autenticação oficial** | Cliente oficial `agy` (OAuth gerenciado pelo `agy`). | Cliente oficial `agy` (OAuth gerenciado pelo `agy`). |
| **Cancelamento** | `SIGTERM` em `-pgid`; `session/cancel` ainda não validado (`OQ-02`). | Determinístico via `context.Context` + encerramento do grupo de processos (`Setpgid`). |
| **Timeout** | Apenas externo no Praxis (`context.WithTimeout`). | **Dupla camada:** `--print-timeout` nativo + `context.WithTimeout` no Praxis. |
| **Eventos estruturados** | JSON-RPC NDJSON (`session/update` não validado). | `--output-format json` / `stream-json` determinístico por turno único. |
| **Controle de ferramentas** | Mediação de tool calls via ACP ainda não validada (`OQ-03`). | `--mode plan` + `--sandbox` + `--disable-slash-commands` + diretório `/tmp` descartável auditado pré/pós. |
| **Isolamento** | `--sandbox`, `BuildSafeEnv`, `Setpgid`, `--process-per-session` (RAM não medida). | `--sandbox`, `BuildSafeEnv`, `Setpgid`, processo efêmero único em `/tmp` vazio. |
| **Complexidade** | Alta (máquina de sessão multi-etapas + protocolos não validados). | **Baixa** (invocação única efêmera, sem daemon persistente). |
| **Compatibilidade contratual** | Suportado para editores/clientes locais; menor clareza para orquestradores antes de validar sessão. | **Mais clara** para execução local supervisionada e workflows pessoais de turno único. |

**Decisão (Fase 1.5B.2):** Adotar **Transporte B (`agy --print`, `provider.TransportCLI`)** para a primeira inferência real supervisionada, preservando a interface agnóstica `provider.Provider` e mantendo `internal/acp` pronto para validação futura.

---

## 4. Catálogo Atual Verificado (`agy models`, `agy 1.5.21`, 2026-12-01)

Verificação direta executada em `2026-12-01`:
- **Versão instalada:** `1.5.21`
- **Modelo preferencial confirmado disponível:** `gemini-4-hydrogen-low` (`Gemini 4 Hydrogen (Low)`)
- **Famílias disponíveis (20 entradas):** `gemini-4-neon-*`, `gemini-4-carbon-*`, `gemini-4-hydrogen-*`, `gemini-pro-orchestrator*`, `claude-opus-5-5-*`, `claude-sonnet-5-5-*`.
- **Modelos removidos (bloqueados pelo Praxis):** `gemini-3.8-*` e `gemini-4-argon-*`.

---

## 5. Resultado da Primeira Inferência Real Controlada (Fase 1.5B.3, 2026-12-01)

Executada pelo proprietário no host Fedora via `praxis provider-experiment` (evidência inspecionada em `/tmp/praxis-real-exp-1724475466/experiment-report.json`):

- **Comunicação real validada (`simulated: false`, `exit_code: 0`, `status: "SUCCESS"`, resposta `"PRAXIS_OK"`):**
  - Duração total (Praxis): `5.388432735s` | Duração reportada pelo `agy`: `1.651155307s` | Turnos: `1`.
  - Schema JSON real observado: `conversation_id`, `status`, `response`, `duration_seconds`, `num_turns`, `usage` (`input_tokens: 10805`, `output_tokens: 38`, `thinking_tokens: 32`, `cache_read_tokens: 0`, `total_tokens: 10843`).
  - **Lacunas mantidas explícitas (`all_criteria_met: false`):** o JSON retornado não inclui identificador de modelo (`observed_model: "unknown"`), não inclui telemetria de chamadas de ferramentas (`tool_invocations_observed: "unknown"`) e não confirma externamente `useG1Credits: false` (`confirmed_externally: "unknown"`).
- **Incompatibilidade de flags descoberta em `stderr`:**
  - `warning: --mode plan has no effect while slash command expansion is disabled.`
  - **Diagnóstico:** No `agy 1.5.21`, `--mode plan` depende do mecanismo de expansão de comandos/workflows internos (`/plan` / sistema de instruções de modo), que é desativado por `--disable-slash-commands`. Portanto, combinar `--mode plan` com `--disable-slash-commands` **anula** o efeito de `--mode plan`; o Praxis não deve considerar `--mode plan` efetivo quando essa advertência for emitida e deve bloquear tarefas que dependam dessa proteção.
- **Análise inicial do consumo de tokens (primeira observação empírica, não custo fixo universal):**
  - Um prompt mínimo (`"Responda exatamente com: PRAXIS_OK"`) em sessão nova consumiu `10805` tokens de entrada (`cache_read_tokens: 0`), refletindo o prompt de sistema base, definições de ferramentas e contexto inicial do CLI do `agy`.
  - **Recursos documentados offline (`antigravity.google` / `agy --help`):** sessões retomadas (`--continue` / `-c`, `--conversation` / `-r`), compactação (`agy conversations compact` / `/compact`) e *prompt caching* (`cache_read_tokens > 0` em turnos subsequentes) podem amortizar o prefixo em sessões multi-turno, enquanto sessões efêmeras novas pagam o cold-start completo de `input_tokens`. *Nenhuma otimização especulativa implementada nesta fase; princípio Deterministic First preservado.*
