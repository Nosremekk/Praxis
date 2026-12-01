# Investigação Oficial — Conformidade (1.5B-01), Condição Financeira (1.5B-02) e Plano da Primeira Inferência

- **Data da pesquisa:** 2026-12-01
- **Escopo:** Específico para **Google Antigravity CLI (`agy`)**, **ACP**, **autenticação pessoal OAuth** e **Google AI Pro** (sem extrapolar automaticamente regras do Gemini CLI).

---

## 1. Investigação 1.5B-01 — Conformidade Contratual por Modalidade

### Fontes Consultadas (2026-12-01)
1. Documentação oficial Antigravity (`antigravity.google`) — políticas de créditos, OAuth e modos CLI/ACP.
2. Documentação/comunicados Google Developers (`google.dev`, `google.com`) — diferenciação entre harness oficial não modificado, API keys e shims de terceiros.
3. Cobertura técnica das atualizações de Termos de Serviço do Antigravity (`9to5google.com`, `androidauthority.com`, `flaviocopes.com`, `github.com`).

### Classificação Rigorosa por Modalidade

| Modalidade | Classificação | Fundamentação e Limites Observados |
| :--- | :---: | :--- |
| **Uso interativo (`agy`)** | **Permitida** | Modo nativo primário da ferramenta sob assinatura Google AI Pro. |
| **Uso programático supervisionado via ACP (`agy acp`)** | **Permitida** *(usando harness oficial não modificado)* | Fontes oficiais indicam suporte explícito à integração de UIs/clientes locais via **ACP** lançando o CLI oficial `agy` sem modificação e sem extração de token OAuth. |
| **Execução headless (`agy -p`)** | **Permitida** *(para workflows pessoais / scripts próprios)* | Atualizações documentadas dos termos do Antigravity explicitam permissão para rodar o harness oficial não modificado em modo headless (`agy -p`) para scripts pessoais ou CI próprio. |
| **Uso de OAuth pessoal** | **Permitida** *(apenas no harness oficial)* / **Proibida** *(via shims/extração)* | Permitido quando o próprio `agy` gerencia sua sessão OAuth; **estritamente proibido** extrair tokens OAuth, usar proxies tradutores (ex.: LiteLLM) ou fazer *account pooling*/rotação. |
| **Restrições de terceiros e orquestradores** | **Proibida** *(para proxies/loops abusivos em login consumidor)* / **Não esclarecida** *(para orquestrador local pessoal via ACP)* | Orquestradores terceiros que roteiam loops automatizados sobre cota de consumidor são alvo de bloqueio; o uso de um orquestrador pessoal local invocando `agy acp` supervisionado permanece numa zona que exige cautela e revisão direta dos termos da conta pelo proprietário. |
| **Automação agendada (ex.: cron/noturna)** | **Não esclarecida pelas fontes disponíveis** | Ausência de proibição explícita para workflows pessoais não equivale a autorização comprovada para loops agendados desassistidos. |
| **Execução em VPS remota** | **Não esclarecida pelas fontes disponíveis** | Não há confirmação explícita nas fontes consultadas autorizando daemon contínuo em VPS com OAuth pessoal de Google AI Pro. |

> **Nota sobre penalidades:** Segundo as atualizações de termos reportadas, infrações do Antigravity resultam em suspensão do acesso ao Antigravity/CLI (com recurso de apelação), sem afetar a conta Google principal (Gmail/Drive).

---

## 2. Investigação 1.5B-02 — Condição Financeira (Google AI Pro)

### Fatos Observados
1. **Assinatura e créditos do proprietário:** Google AI Pro ativo, `Use AI Credits` desabilitado na interface interativa e saldo **zero** de AI Credits no Google One.
2. **Mecanismo oficial documentado (`antigravity.google`):**
   - A assinatura Google AI Pro oferece cotas renováveis (janelas de 5h e limites semanais).
   - O fallback de faturamento excedente é controlado pela opção **`useG1Credits`** (`true` / **Always** vs. `false` / **Never**) em `settings.json` (e a CLI `agy` anuncia `--settings <json>` efêmero para sessão única, sem salvar globalmente).
   - Quando `useG1Credits` está desabilitado (**Never**), ao esgotar a cota base a execução **não consome AI Credits** e aguarda renovação da janela.
3. **Bloqueio de comprovação programática externa (registrado):**
   - Não existe comando oficial em `agy` que retorne programaticamente em JSON o estado da assinatura, saldo de créditos e estado efetivo de `useG1Credits` antes de iniciar uma sessão ACP.
   - Em `acp-help.txt`, a flag `--settings` **não** aparece listada para `agy acp` (apenas para `agy` principal).
   - **Princípio de rigor:** Assinatura HMAC interna (`FinancialAuthority`) e sanitização de `env` (`BuildSafeEnv`) garantem controle local do supervisor, mas **não comprovam externamente a política financeira do servidor do fornecedor**.
4. **Alternativas oficiais de mitigação:**
   - Manter `GEMINI_API_KEY`, `GOOGLE_API_KEY` e ADC bloqueados via `BuildSafeEnv`.
   - Manter `Use AI Credits` desabilitado na conta + saldo `0` no Google One (barreira externa na conta do fornecedor).
   - Para execução CLI (`agy -p`), passar explicitamente `--settings '{"useG1Credits": false}'` (a validar se aceito sem erro).

---

## 3. Plano da Primeira Inferência Real Controlada (NÃO EXECUTADA)

Requer **autorização explícita posterior do proprietário** antes da execução:

- **Nota de catálogo observada pelo proprietário (`agy models`, Fase 1.5B.1):** os modelos individuais `gemini-3.8-flash-*` e `gemini-4-argon-*` não constam mais no catálogo atual (apenas `Orchestrator Argon` permanece). Os modelos Gemini individuais atualmente disponíveis são as famílias `gemini-4-neon-*`, `gemini-4-carbon-*` e `gemini-4-hydrogen-*` (`low`, `medium`, `high`, `xhigh`). *(Evidência histórica `models.txt` da versão `1.5.20` preservada intacta.)*
- **Escopo:** 1 única sessão, 1 única solicitação textual em diretório `/tmp` descartável (sem projetos reais, sem segredos, sem ferramentas de edição).
- **Comando / Transporte candidato:** `agy --print --model gemini-4-hydrogen-low --effort low --sandbox --print-timeout 30s --output-format json --settings '{"useG1Credits": false}' "Responda exatamente com: PRAXIS_OK"` *(ou equivalente mínimo via `agy acp` após `1.5B-04`)*.
- **Modelo provisório selecionado:** `gemini-4-hydrogen-low` (sujeito à confirmação de disponibilidade no momento da execução e de segurança financeira — nunca fixado permanentemente no código).
- **Controles obrigatórios:** timeout `30s`, `0` retries automáticos, `0` fallback pago, `BuildSafeEnv` ativo (sem API keys/ADC).
- **Possível efeito sobre cotas:** consome 1 turno mínimo na janela de 5h/semanal da assinatura Google AI Pro.
- **Condições de interrupção imediata:** qualquer erro de autenticação que solicite API key/ADC, qualquer aviso de crédito/billing, erro de ToS ou tentativa de acesso fora do `/tmp` descartável.
