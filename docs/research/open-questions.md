# Questões Abertas (Open Questions)

Este documento registra as questões arquiteturais, técnicas, operacionais e de governança que permanecem **`[PENDENTES]`** ao término da Fase 1.0, evitando pressupostos não comprovados e orientando as próximas etapas.

---

## 1. Governança e Licenciamento

- **OQ-01 — Licença Open Source Definitiva:**
  - *Questão:* Qual licença open source será adotada pelo repositório (ex.: Apache-2.0, MIT, MPL-2.0, GPLv3)?
  - *Impacto:* Define termos de distribuição e compatibilidade futura com bibliotecas de terceiros.
  - *Resolução necessária:* Decisão e aprovação explícita do proprietário antes da publicação externa ou adição do arquivo `LICENSE`.

---

## 2. Protocolo ACP e Integração com Antigravity CLI

- **OQ-02 — Especificação Completa dos Métodos ACP Pós-`initialize`:**
  - *Questão:* Quais são os nomes exatos de métodos JSON-RPC, schemas de parâmetros e notificações do `agy acp` (`1.5.20`) para criar sessão, enviar prompt, receber eventos de streaming, aprovar/negar ferramentas (*tool calls*) e encerrar sessão?
  - *Impacto:* Bloqueia a implementação real do adaptador ACP.
  - *Plano de resolução:* Experimentos mínimos controlados e documentados na Fase 1.1.

- **OQ-03 — Mediação de Permissões de Ferramentas via ACP vs. `--mode` na CLI:**
  - *Questão:* O servidor `agy acp` delega pedidos de permissão de escrita/execução de comandos ao cliente JSON-RPC (permitindo que o Praxis aplique determinísticamente os níveis N0–N5 por chamada), ou depende apenas das políticas internas/`--sandbox`? E como os modos `--mode plan|accept-edits|auto` da CLI interagem com `--sandbox`?
  - *Impacto:* Define quanta granularidade de controle o Praxis terá *durante* um turno do agente versus controle *externo* (SO / `git worktree`).
  - *Plano de resolução:* Teste experimental controlado em diretório descartável na Fase 1.1.

- **OQ-04 — Semântica de `_meta.antigravity.tier` e Telemetria de Tokens:**
  - *Questão:* O campo `_meta.antigravity.tier: true` anunciado no `initialize` permite inspecionar o tipo de plano/autenticação ativo (confirmando ausência de cobrança por API key) ou metadados de uso por turno? As respostas ACP ou `stream-json` informam contagem real de tokens de entrada/saída?
  - *Impacto:* Melhora substancialmente a verificação financeira *fail-closed* e a precisão da estimativa local de cota.
  - *Plano de resolução:* Inspeção empírica dos payloads de sessão na Fase 1.1.

- **OQ-05 — Causa de `agents.txt` Vazio:**
  - *Questão:* Por que `agy agents` produziu arquivo vazio na captura preliminar? Ele lista apenas agentes customizados definidos pelo usuário ou escreveu em `stderr`?
  - *Impacto:* Baixo impacto imediato, mas relevante para saber se o Praxis deve invocar agentes padrão ou perfis específicos via `--agent`.

---

## 3. Gestão de Cotas e Comportamento em Limite

- **OQ-06 — Assinatura Exata de Erros de Cota Esgotada (*Quota / Rate Limit*):**
  - *Questão:* Qual é o código de erro JSON-RPC, código de saída (`exit code`) ou estrutura de mensagem retornada pelo `agy` quando o limite de 5 horas ou semanal é atingido, e ele informa timestamp de reset (`retry-after` / horário de renovação)?
  - *Impacto:* Essencial para classificar `ErrQuotaExhausted` sem confundir com falha transitória de rede ou erro interno, e para calibrar o horário exato de retomada.
  - *Plano de resolução:* Catalogação empírica passiva durante uso real/testes autorizados, mantendo fallback conservador fixo enquanto o formato exato não for observado.

- **OQ-07 — Mapeamento Real de Pools de Modelos:**
  - *Questão:* Como os 27 modelos observados em `models.txt` se agrupam exatamente nas franquias de 5 horas e semanal da conta do usuário?
  - *Impacto:* Evita que o agendador tente trocar de modelo dentro do mesmo pool já esgotado.
  - *Plano de resolução:* Tornar o agrupamento de pools 100% configurável em arquivo de configuração do usuário (com perfis conservadores editáveis), sem hardcodar suposições rígidas no binário.

---

## 4. Infraestrutura, Persistência e Isolamento em VPS (4 GB RAM)

- **OQ-08 — Pegada Real de Memória e CPU do `agy`:**
  - *Questão:* Qual o consumo pico de RAM (RSS) de uma sessão `agy acp` vs. `agy --print` durante tarefas típicas em repositórios médios?
  - *Impacto:* Determina se uma VPS compartilhada de 4 GB de RAM comporta concorrência `1` com folga durante compilação/testes Go ou se exige serialização estrita entre *turno do agente* e *execução de `go test -race`* (já que `-race` aumenta significativamente o consumo de RAM do compilador/testes).
  - *Hipótese inicial:* Serializar estritamente execução do agente e execução de `go test -race` em ambientes de 4 GB de RAM.

- **OQ-09 — Escolha Futura da Biblioteca SQLite para Go:**
  - *Questão:* Na fase em que a persistência SQLite for introduzida, utilizar implementação Go pura sem `cgo` (ex.: `modernc.org/sqlite`, facilitando cross-compile e binário estático puro) ou binding `cgo` tradicional (`mattn/go-sqlite3`)?
  - *Impacto:* Será a primeira dependência externa relevante do projeto; exige ADR específica avaliando consumo de memória de compilação/execução, maturidade e aderência ao `linux/amd64`.

- **OQ-10 — Mecanismo Padrão de Isolamento Linux Sem Privilégio de Root:**
  - *Questão:* Padronizar limites de recursos de subprocessos via `systemd-run --user --scope` (cgroups v2), ` bubblewrap` (`bwrap`) opcional ou apenas `setrlimit`/grupos de processos POSIX combinados ao `--sandbox` do provedor?
  - *Impacto:* Afeta requisitos de pacotes instalados na VPS Linux e garantias rígidas contra OOM (*Out-Of-Memory*) nos serviços vizinhos da VPS.
