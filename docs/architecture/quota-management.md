# Gestão de Cotas e Orçamento de Execução

O gerenciamento de cotas no **Praxis** tem dupla finalidade: **proteger o usuário contra qualquer cobrança indevida** e **preservar capacidade para o uso interativo manual do próprio desenvolvedor**, permitindo que a automação trabalhe de forma sustentável ao longo do dia e da semana.

> **Diretriz Epistemológica Obrigatória (`[CONFIRMADO]`):**
> O Praxis **não inventa** endpoints ocultos de consulta de saldo, **não realiza** engenharia reversa abusiva de APIs privadas dos fornecedores e **não assume** fórmulas fictícias de tarifação. Quando um dado exato de consumo não for fornecido oficialmente pelo protocolo/CLI, ele é tratado explicitamente como **desconhecido**, **indisponível** ou **desatualizado**.

---

## 1. Constatação Experimental Atual `[CONFIRMADO]`

Com base nos artefatos auditados do **Antigravity CLI `1.5.20`**:
- `docs/research/antigravity/cli-help.txt` **não apresenta** subcomando dedicado à consulta de saldo ou limites de cota.
- `experiments/acp/initialize-response.json` anuncia `_meta.antigravity.tier: true`, mas o significado real desse metadado (se reporta apenas o nível do plano ou algum estado adicional na sessão) **ainda não foi validado experimentalmente** (`[PENDENTE]`).
- `docs/research/antigravity/models.txt` lista 27 variantes de modelos (famílias Gemini 4 Neon/Carbon/Argon/Hydrogen, Orchestrator, Gemini 3.8 Flash, Claude Opus/Sonnet 5.5, GPT-OSS 120B) **sem informar** limites numéricos, pesos relativos de tokens ou agrupamento oficial de cota.

Portanto, a arquitetura de cotas do Praxis não pode depender da existência de um "medidor percentual perfeito" vindo do fornecedor.

---

## 2. Dimensões do Modelo de Cotas `[PROPOSTO]`

O motor futuro de gestão de cotas do Praxis modelará explicitamente seis dimensões configuráveis pelo usuário e reconciliadas com sinais reais de execução:

### 2.1. Janelas Temporais Múltiplas
1. **Janela Curta (5 horas):** Controla rajadas (*bursts*) de execução contínua para evitar esgotamento abrupto da franquia intradiária.
2. **Janela Longa (Semanal / 7 dias):** Controla o ritmo sustentado de automação ao longo da semana, impedindo que uma única noite de execução consuma toda a franquia semanal nos primeiros dias.

### 2.2. Grupos de Modelos com Cotas Compartilhadas (*Quota Pools*)
Diferentes identificadores de modelos frequentemente compartilham a mesma franquia subjacente no fornecedor (por exemplo, variantes `low`, `medium`, `high` e `xhigh` de uma mesma família, ou modelos premium terceiros agrupados num mesmo pool).
- O Praxis permitirá agrupar modelos em **Pools de Cota** configuráveis (ex.: `pool-gemini-premium`, `pool-flash`, `pool-claude`).
- Quando um pool atingir seu teto interno ou sinalizar bloqueio pelo fornecedor, **todos os modelos pertencentes àquele pool** entrarão em pausa coordenada, evitando tentativas fúteis em variantes irmãs.

### 2.3. Reservas para Utilização Manual (*Human Reserve*)
O orquestrador autônomo é um assistente secundário ao trabalho humano, nunca um concorrente predatório pela cota do usuário:
- Todo pool e janela temporal terá uma **margem de reserva manual configurável** (por exemplo, limitar o Praxis a consumir no máximo uma fração conservadora do orçamento estimado de 5h/semanal, ou suspender tarefas não críticas em horários comerciais de uso humano intenso).
- Se o estado real da cota for `Desconhecido`, aplica-se o **teto conservador de turnos/tempo** definido pelo usuário.

### 2.4. Consumo Proporcional ao Custo Relativo de Tokens e Esforço
O **custo relativo real entre modelos e níveis de esforço deverá ser avaliado empiricamente** conforme evidências forem coletadas em uso autorizado — sem adotar tabelas arbitrárias ou multiplicadores inventados.
- **Políticas de contenção planejadas:**
  - Preferir modelos mais leves quando validados empiricamente para triagem, formatação de planos simples ou tarefas localizadas, reservando modelos mais pesados apenas para arquitetura complexa ou depuração difícil.
  - Compactar/encerrar sessões extensas em vez de reenviar histórico irrelevante a cada turno.
  - Executar 100% das verificações determinísticas fora do LLM.

---

## 3. Separação entre Condição Financeira e Estado de Cota `[CONFIRMADO]`

**Condição financeira desconhecida** e **cota desconhecida** são estados distintos e nunca devem ser fundidos:

- **Condição financeira desconhecida / não verificada:** Significa que não há garantia confiável de que a execução ocorrerá sem cobrança adicional ou API paga. **Ação obrigatória:** bloquear qualquer inferência real (*fail-closed*).
- **Cota desconhecida / indisponível (com condição financeira comprovadamente segura):** Significa que está confirmado que não há risco de faturamento extra, mas o saldo restante na franquia (5h/semanal) não é reportado pelo provedor. **Ação obrigatória:** operar apenas sob orçamento conservador local autorizado pelo usuário e pausar ao primeiro sinal de limite.

### Estados Epistemológicos da Cota `[PROPOSTO]`

Para evitar decisões baseadas em falsas certezas, cada Pool de Cota manterá um estado explícito de confiabilidade da informação (sempre subordinado à verificação prévia da condição financeira):

| Estado | Definição | Comportamento do Orquestrador |
| :--- | :--- | :--- |
| **`OBSERVADO`** | O protocolo/CLI forneceu dado estruturado recente e validado sobre uso/disponibilidade ou bloqueio explícito. | Opera respeitando o limite real menos a reserva manual. |
| **`ESTIMADO_LOCALMENTE`** | Sem leitura direta de saldo no provedor; o Praxis contabiliza localmente turnos, duração e tokens reportados/estimados dentro das janelas de 5h e 7 dias. | Aplica tetos conservadores definidos pelo usuário na configuração local. |
| **`DESATUALIZADO` (*Stale*)** | Houve uso externo manual pelo usuário fora do Praxis ou decorreu tempo sem telemetria confiável. | Reduz concorrência a 1, aplica cautela extra e trata qualquer erro de limite como atualização imediata de bloqueio. |
| **`DESCONHECIDO` / `INDISPONÍVEL`** | Sem histórico local suficiente nem saldo reportado pelo provedor, assumindo condição financeira já comprovada. | Permite execução apenas dentro do orçamento mínimo conservador autorizado pelo usuário; se a condição financeira também for desconhecida, a inferência é bloqueada. |

---

## 4. Ciclo de Pausa e Retomada (*Cooldown & Resume*) `[PROPOSTO]`

```mermaid
stateDiagram-v2
    [*] --> Elegivel
    Elegivel --> ExecutandoTurno: Janela aberta + Abaixo do teto local + Auth segura
    ExecutandoTurno --> Elegivel: Turno concluído (contabiliza uso local 5h/semanal)
    ExecutandoTurno --> PausadoPorCota: Teto conservador atingido OU sinal de limite do provedor
    ExecutandoTurno --> SuspensoSeguranca: Condição financeira ambígua / Auth inválida
    PausadoPorCota --> Elegivel: Expiração da janela de espera (5h / semanal / horário configurado)
    SuspensoSeguranca --> [*]: Requer intervenção humana explícita
```

Regras críticas de pausa e retomada:
1. **Zero Retry Agressivo:** Ao detectar esgotamento de cota ou *rate limit*, o Praxis **não insiste** em loops curtos. Registra o evento em SQLite (futuro), preserva a `git worktree` limpa/checkpointada e agenda a próxima avaliação apenas após janela compatível (ou horário informado pelo erro do provedor, se houver).
2. **Persistência entre Reinicializações:** Contadores locais das janelas de 5 horas e semanal e timestamps de bloqueio serão gravados em SQLite para que reiniciar o binário `praxis` ou a VPS **nunca zere acidentalmente** o controle de orçamento local.
