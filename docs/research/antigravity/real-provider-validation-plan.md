# Plano de Validação do Primeiro Fornecedor Real (Antigravity CLI)

- **Status:** **Pendente de Autorização Explícita do Proprietário** (`EXP-P1`–`EXP-P5` não executados na Fase 1.3).
- **Escopo:** Validar minimamente o transporte ACP/CLI real do `agy` antes de qualquer integração produtiva, preservando o princípio *fail-closed* financeiro.

---

## 1. Pré-Condições Obrigatórias Antes de Executar

1. **Conformidade com Termos de Uso (`OQ-11`):** Confirmação explícita do proprietário de que a execução supervisionada local via `agy acp` / `agy --print` está em conformidade com os termos vigentes da conta.
2. **Condição Financeira Verificada:** Ausência confirmada de chaves de API pagas (`GEMINI_API_KEY`, `GOOGLE_API_KEY`, ADC/Vertex) no ambiente de execução (`BuildSafeEnv`) e confirmação humana de que a sessão ativa utiliza exclusivamente o plano autorizado sem cobrança adicional automática.
3. **Permissões Restritas:** Execução estritamente em diretório temporário descartável, em nível máximo N0/N1 (somente leitura), com `--sandbox` habilitado e **proibição absoluta** de `--dangerously-skip-permissions`.

---

## 2. Experimentos Mínimos Propostos

| ID | Operação | Consumo de Cota / Inferência | Critério de Sucesso |
| :--- | :--- | :--- | :--- |
| **EXP-P1** | `initialize` -> `session/new` -> `session/list` -> `session/close` em diretório temporário | **Baixo / Potencialmente zero** (sem `session/prompt`, mas pode exigir rede/autenticação) | Confirmar schema de `sessionId`, comportamento de `_meta.antigravity.tier` e encerramento limpo. |
| **EXP-P2** | `session/prompt` mínimo ("responda apenas OK") + captura de `session/update` + teste de `session/cancel` | **Sim — consome 1–2 turnos mínimos** | Validar formato de streaming `session/update`, correlação por `id` e resposta a `session/cancel`. |
| **EXP-P3** | `agy --print --output-format stream-json --sandbox --print-timeout 30s` com prompt mínimo | **Sim — consome 1 turno mínimo** | Confirmar schema NDJSON da CLI alternativa e separação `stdout`/`stderr`. |
| **EXP-P4** | Medição de RSS/CPU e encerramento via `SIGTERM` em sessão ativa | Incluído em `EXP-P1`/`EXP-P2` | Medir pegada real de memória para calibração de VPS de 4 GB (`OQ-08`). |
| **EXP-P5** | Catalogação passiva de metadados de plano/cota retornados oficialmente | Zero chamadas extras (observação de `EXP-P1`–`EXP-P3`) | Documentar se existe sinal oficial de plano/uso ou manter estado `unknown` sem inventar endpoints. |

---

## 4. Checklist Atualizado de Bloqueios para Integração Real (Fase 1.4)

| Bloqueio | Estado Atual | Evidência / Observação |
| :--- | :---: | :--- |
| **Conformidade com Termos de Uso (`OQ-11`)** | **Bloqueado** | Pendente revisão contratual pelo proprietário. |
| **Verificação financeira confiável** | **Bloqueado** | `FinancialAuthority` (HMAC) pronta no núcleo, mas ainda sem sinal oficial validado do `agy`. |
| **Autenticação autorizada** | **Bloqueado** | Necessita validação de método ativo sem fallback para `gemini-api-key` ou `agent-platform`. |
| **Isolamento efetivo no host** | **Parcial (em verificação)** | Bubblewrap `0.12.0`, `unshare`, `systemd-run` e cgroups v2 confirmados funcionais pelo proprietário no Fedora; **ainda pendente** testar políticas efetivas de arquivos, rede, processos, credenciais e diretórios protegidos. |
| **Ciclo de sessão ACP (`EXP-P1`/`EXP-P2`)** | **Pendente de autorização** | Framing NDJSON, downgrade de versão e respostas fora de ordem já validados offline; sessão real retida. |
| **Cancelamento real (`session/cancel`)** | **Pendente de autorização** | Depende de `EXP-P2`. |
| **Sinais oficiais de cota (`EXP-P5`)** | **Pendente / Desconhecido** | Nenhum comando de cota na CLI; comportamento real em limite ainda não observado. |
| **Consumo real de recursos do `agy` (`EXP-P4`)** | **Pendente de autorização** | Orçamento do Praxis medido (`9,4–11,7 MiB` RSS); RSS do `agy` ativo ainda não medido. |

---

## 3. Critérios de Interrupção Imediata (*Stop Conditions*)

Interromper imediatamente a bateria e reportar ao proprietário caso ocorra qualquer um dos eventos:
1. Sinal de autenticação via `gemini-api-key` ou `agent-platform` (Vertex AI/ADC) ou qualquer aviso de faturamento.
2. Solicitação de permissão de escrita fora do diretório temporário descartável.
3. Mensagem de aviso/restrição de Termos de Serviço ou bloqueio de conta.
4. Estouro de timeout ou consumo anormal de memória (> 1.5 GB RSS para um turno mínimo).
