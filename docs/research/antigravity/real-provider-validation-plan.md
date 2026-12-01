# Plano Mínimo — Fase 1.5B: Validação do Primeiro Fornecedor Real (Antigravity CLI)

- **Status:** **Pendente de Autorização Explícita do Proprietário** (nenhum experimento real foi executado na Fase 1.5A).
- **Objetivo:** Sequência mínima de experimentos independentes para decidir com segurança técnica, financeira e contratual se o `agy` pode ser integrado ao ciclo supervisionado.

---

## 1. Experimentos Sem Inferência (Zero Consumo de Cota)

| ID | Objetivo | Pré-Condições | Rede? | Autorização Humana? | Resultado Esperado | Critério de Interrupção |
| :--- | :--- | :--- | :---: | :---: | :--- | :--- |
| **1.5B-01** | Verificação de conformidade com Termos de Uso (`OQ-11`) | Leitura direta pelo proprietário dos termos oficiais vigentes da conta | Não | **Sim** | Registro documental claro se automação supervisionada local via `agy acp` é permitida | Qualquer vedação contratual ao uso pretendido |
| **1.5B-02** | Verificação financeira e autenticação autorizada | Ambiente sanitizado (`BuildSafeEnv`) + conferência manual de ausência de API keys/ADC | Não | **Sim** | Confirmação de uso exclusivo do plano autorizado sem cobrança extra | Presença de `gemini-api-key`, Vertex/ADC ou aviso de cobrança |
| **1.5B-03** | Inicialização ACP (`initialize`) com `agy acp --stdio` no host Fedora | 1.5B-01 e 1.5B-02 concluídos; diretório temporário descartável | Não | Não (já validado offline) | Resposta JSON-RPC `protocolVersion: 1`, `authMethods` e encerramento limpo | Erro de protocolo ou falha de encerramento |
| **1.5B-04** | Criação, listagem e encerramento de sessão (`session/new`, `session/list`, `session/close`) | 1.5B-01..03 aprovados; `--sandbox` ativo | **Sim** *(provável para validar conta/sessão)* | **Sim** | `sessionId` válido, inspeção passiva de `_meta.antigravity.tier` (se presente) e fechamento limpo | Qualquer aviso de billing, solicitação fora do diretório temporário ou erro de ToS |

---

## 2. Experimentos Com Possível Consumo de Cota / Inferência Real

| ID | Objetivo | Pré-Condições | Consumo de Cota? | Rede? | Autorização Humana? | Resultado Esperado | Critério de Interrupção |
| :--- | :--- | :--- | :---: | :---: | :---: | :--- | :--- |
| **1.5B-05** | Primeira inferência controlada + eventos estruturados (`session/prompt` + `session/update`) | 1.5B-01..04 aprovados + `confinement-test` aprovado no Fedora | **Sim (1 turno mínimo)** | **Sim** | **Sim (explícita)** | Resposta estruturada + eventos `session/update` correlacionados por `id` | Aviso de cobrança, tentativa de escrita fora do workspace ou RSS > 1.5 GB |
| **1.5B-06** | Cancelamento real (`session/cancel`) e encerramento (`SIGTERM`) | 1.5B-05 aprovado | **Sim (1 turno interrompido)** | **Sim** | **Sim (explícita)** | Cancelamento reconhecido sem processos órfãos e medição real de RSS/CPU (`OQ-08`) | Processo zumbi/órfão ou recusa de cancelamento |
| **1.5B-07** | Catalogação passiva de sinais de cota/limites | Observação passiva das respostas de 1.5B-04..06 | **Não (passivo)** | Não extra | Não extra | Registrar apenas campos oficialmente retornados; manter estado `unknown` se ausentes | Qualquer tentativa de sondar endpoints privados (proibido) |

---

## 3. Checklist Atualizado de Bloqueios

| Bloqueio | Estado Atual (Fase 1.5A) | Observação |
| :--- | :---: | :--- |
| Conformidade ToS (`OQ-11`) | **Bloqueado** | Aguardando revisão contratual do proprietário (1.5B-01) |
| Verificação financeira confiável | **Bloqueado** | `FinancialAuthority` (HMAC) pronta; falta sinal oficial do fornecedor (1.5B-02/04) |
| Políticas efetivas de confinamento (`bwrap`) | **Pronto para validação no Fedora** | Executar `./bin/praxis confinement-test` diretamente no host Fedora |
| Ciclo de sessão ACP + cancelamento | **Pendente de autorização** | Retidos em 1.5B-04..06 |
| Sinais oficiais de cota | **Desconhecido** | Será observado passivamente em 1.5B-07 |
