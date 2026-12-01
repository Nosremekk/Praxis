# Requisitos Arquiteturais e Operacionais

Este documento consolida os requisitos funcionais, não-funcionais e restrições mandatórias do **Praxis**, distinguindo requisitos confirmados do projeto, propostas de desenho inicial e pontos pendentes de validação.

---

## 1. Requisitos Funcionais (RF)

### 1.1. Fundação Atual (Fase 1.0) `[CONFIRMADO]`
- **RF-01 (Comandos Básicos):** O binário `praxis` deve expor os comandos `help` e `version` com códigos de saída previsíveis e sem realizar chamadas de rede ou inferências.
- **RF-02 (Configuração Mínima):** Suportar estrutura mínima validada de configuração (padrões seguros, arquivo JSON opcional e variáveis de ambiente explícitas `PRAXIS_*`).
- **RF-03 (Logging Estruturado):** Emitir registros estruturados utilizando `log/slog` da biblioteca padrão, com suporte aos formatos `text` e `json` e níveis `debug`, `info`, `warn` e `error`.

### 1.2. Orquestração Futura `[CONFIRMADO como objetivo / PROPOSTO no detalhamento]`
- **RF-04 (Ingestão e Decomposição de Objetivos):** Receber objetivos de engenharia de alto nível e decompô-los em tarefas menores, rastreáveis e com critérios objetivos de verificação.
- **RF-05 (Geração Estruturada de Prompts):** Construir prompts enxutos contendo apenas o contexto relevante, restrições aplicáveis, escopo de arquivos e critérios de validação da tarefa.
- **RF-06 (Seleção Adequada de Modelos):** Escolher dinamicamente o modelo e nível de esforço compatíveis com a complexidade da tarefa e com a disponibilidade do grupo de cota.
- **RF-07 (Gestão de Dependências):** Ordenar tarefas em grafo de dependências (DAG), bloqueando dependentes caso uma tarefa precedente falhe na validação ou aguarde aprovação.
- **RF-08 (Agendamento Configurável):** Executar tarefas respeitando janelas de horário definidas pelo usuário (incluindo execução noturna autônoma).
- **RF-09 (Pausa, Retomada e Recuperação):** Pausar tarefas por limite de cota, fim de janela horária ou solicitação de aprovação humana, retomando do ponto seguro mesmo após reinicialização do processo ou do sistema operacional.
- **RF-10 (Aprovação Humana Sob Demanda):** Suspender operações que excedam o nível de autorização vigente ou não possuam validação automatizada suficiente, aguardando decisão explícita do usuário.
- **RF-11 (Relatórios Auditáveis):** Produzir relatórios objetivos contendo ações executadas, diffs, resultados de validação independente, consumo estimado/observado e pendências.
- **RF-12 (Interface Web Futura):** Oferecer futuramente uma interface web responsiva, leve e acessível apenas de forma privada para acompanhamento, revisão de relatórios e aprovação de tarefas.

---

## 2. Requisitos Não-Funcionais (RNF)

### 2.1. Eficiência e Frugalidade de Recursos `[CONFIRMADO]`
- **RNF-01 (Hardware Alvo Restrito):** Operar com estabilidade em computadores pessoais modestos e em **VPS Linux `amd64` com 4 GB de RAM compartilhada** com outros serviços.
- **RNF-02 (Baixo Overhead do Orquestrador):** O processo principal do Praxis (em repouso ou coordenando) deve manter pegada mínima de memória RAM e CPU quase nula quando aguardando timers ou respostas de subprocessos. *(Meta proposta `[PROPOSTO]`: < 50 MB de RSS para o daemon do Praxis isoladamente, excluindo o subprocesso do agente externo).*
- **RNF-03 (Controle de Concorrência):** Limitar estritamente o número de sessões simultâneas de agentes e execuções paralelas de compilação/teste (com padrão conservador de concorrência `1` em perfis de 4 GB de RAM `[PROPOSTO]`).
- **RNF-04 (Parcimônia de Armazenamento):** Controlar crescimento de logs, bancos SQLite e `git worktrees` temporárias, prevendo políticas de rotação e limpeza segura após conclusão/arquivamento.

### 2.2. Confiabilidade e Recuperação `[CONFIRMADO]`
- **RNF-05 (Timeouts Obrigatórios):** Nenhuma chamada externa (sessão ACP, comando CLI de agente ou comando de validação/teste) poderá executar com tempo ilimitado por padrão.
- **RNF-06 (Isolamento e Limpeza de Processos):** Subprocessos iniciados pelo Praxis devem ser agrupados e encerrados integralmente (incluindo processos filhos) em caso de timeout, cancelamento ou encerramento gracioso (`SIGTERM`/`SIGINT`).
- **RNF-07 (Consistência Pós-Reinicialização):** Com a futura camada SQLite, uma queda abrupta do host deverá permitir reconciliação determinística na subida (identificando tarefas órfãs/interrompidas e `worktrees` pendentes sem corromper o repositório principal).

### 2.3. Portabilidade e Manutenibilidade `[CONFIRMADO]`
- **RNF-08 (Independência de Fornecedor):** O núcleo de orquestração, validação, autorização e cotas não deve depender de pacotes ou estruturas específicas do Antigravity CLI, permitindo acoplamento futuro do Codex e similares.
- **RNF-09 (Dependências Mínimas):** Priorizar a biblioteca padrão do Go; qualquer dependência externa futura exigirá justificativa explícita de custo-benefício, manutenção ativa e auditoria de segurança.
- **RNF-10 (Compatibilidade Inicial):** Garantir suporte sólido em `linux/amd64` na primeira geração do sistema, evitando acoplamentos desnecessários que impeçam futura portabilidade para outras arquiteturas POSIX (`linux/arm64`, macOS).

---

## 3. Restrições Mandatórias (Invariantes do Sistema) `[CONFIRMADO]`

| Código | Categoria | Regra Mandatória |
| :--- | :--- | :--- |
| **RES-01** | Financeira | Utilizar exclusivamente recursos e métodos de autenticação previamente autorizados pelo usuário. |
| **RES-02** | Financeira | Jamais comprar créditos, habilitar faturamento excedente ou recorrer automaticamente a APIs pagas como fallback. |
| **RES-03** | Financeira | Suspender imediatamente novas execuções (*fail-closed*) se não for possível confirmar uma condição financeira segura. |
| **RES-04** | Conformidade | Respeitar integralmente os termos de utilização dos fornecedores; nunca tentar burlar ou contornar limites de cota. |
| **RES-05** | Autorização | Manter separação absoluta entre prioridade de agendamento e nível de autorização operacional. |
| **RES-06** | Autorização | Nenhum nível de autorização ou concessão por tarefa poderá anular restrições financeiras ou políticas obrigatórias de segurança. |
| **RES-07** | Validação | Jamais aceitar apenas a autodeclaração de sucesso de um agente sem verificação independente ou revisão humana explícita. |
| **RES-08** | Economia | Não acionar modelos de IA para operações puramente determinísticas. |

---

## 4. Pontos Pendentes de Calibração `[PENDENTE]`

1. **Orçamento real de memória do `agy acp` e `agy --print`:** Medir em Fase 1.1+ o consumo real de RSS/VSZ do Antigravity CLI 1.5.20 (com e sem `--process-per-session` e `--sandbox`) para calibrar limites de `cgroup`/memória em VPS de 4 GB.
2. **Driver SQLite em Go:** Decidir oportunamente (quando a persistência for autorizada) entre driver SQLite puro em Go (sem `cgo`, facilitando binário estático) ou via `cgo`, mediante ADR específica.
3. **Mecanismo exato de isolamento em Linux sem root:** Validar disponibilidade prática de `systemd-run --user` (cgroups v2) e namespaces de usuário em distribuições alvo de PCs e VPS.
