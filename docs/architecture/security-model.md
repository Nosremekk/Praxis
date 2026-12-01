# Modelo de Segurança, Autorização e Proteção Financeira

A segurança no **Praxis** parte da premissa de que agentes autônomos operam com modelos probabilísticos sujeitos a alucinações, interpretações excessivamente permissivas, falhas de protocolo e incentivos involuntários para contornar obstáculos (*reward hacking*). Portanto, todas as garantias críticas devem ser impostas **fora do prompt**, por código determinístico do orquestrador e mecanismos do sistema operacional.

---

## 1. Hierarquia de Políticas (Invariantes Supremas) `[CONFIRMADO]`

No Praxis, as regras obedecem a uma precedência estrita e imutável:

1. **Invariantes de Segurança Financeira e Termos de Uso** *(topo absoluto — intransponível)*
2. **Políticas Obrigatórias de Segurança do Sistema** *(proteção de credenciais, proibição de flags irrestritas, integridade da validação independente)*
3. **Concessões Específicas por Tarefa** *(escopo temporário, restrito e revogável)*
4. **Nível de Autorização Base do Projeto/Ambiente (N0–N5)**
5. **Prioridade de Execução e Agendamento** *(influencia apenas a ordem na fila, nunca permissões)*

> **Regra Pétrea:** Nenhum nível de autorização (nem mesmo o Nível 5) e nenhuma concessão específica por tarefa podem desativar restrições financeiras, habilitar APIs pagas não autorizadas, expor credenciais privadas ou suprimir políticas obrigatórias de segurança.

---

## 2. Segurança Financeira (*Fail-Closed*) `[CONFIRMADO]`

### 2.1. Ameaças Identificadas na Auditoria Inicial
A inspeção experimental de `experiments/acp/initialize-response.json` demonstrou que o servidor ACP do Antigravity `1.5.20` anuncia quatro métodos de autenticação:
- `oauth-personal` (*Log in with Google*)
- `oauth-business` (*Log in with Gemini Enterprise*)
- `gemini-api-key` (*Gemini API key* — cobrança potencial por consumo na API)
- `agent-platform` (*Vertex AI com Application Default Credentials* — cobrança potencial em conta GCP)

Isso comprova um risco concreto: se o ambiente do host possuir variáveis como `GEMINI_API_KEY`, `GOOGLE_API_KEY` ou credenciais ADC (`GOOGLE_APPLICATION_CREDENTIALS` / gcloud default credentials), um agente CLI/ACP poderia utilizá-las silenciosamente caso não haja bloqueio determinístico.

### 2.2. Controles Mandatórios
1. **Lista de Permissão Explícita de Autenticação (`Allowlist`):** O usuário declara explicitamente qual modalidade está autorizada (ex.: apenas assinatura pré-paga/plano fixo via `oauth-personal`). Métodos não listados são bloqueados.
2. **Higienização de Ambiente de Subprocessos (`[PROPOSTO]`):** Ao iniciar subprocessos de agentes (`agy`, `codex`, etc.), o Praxis construirá um vetor explícito e mínimo de variáveis de ambiente (`cmd.Env`) a partir de uma allowlist, excluindo variáveis associadas a chaves pagas ou credenciais de nuvem (`GEMINI_API_KEY`, `GOOGLE_API_KEY`, `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `GOOGLE_APPLICATION_CREDENTIALS`, etc.). **Ressalva crítica:** sanitizar variáveis de ambiente reduz vazamento acidental, mas **não comprova, isoladamente, ausência de cobrança adicional** (por exemplo, arquivos de configuração/ADC em disco ou perfil autenticado no fornecedor podem ainda acionar faturamento).
3. **Proibição de Fallback Pago:** Se a cota do método autorizado se esgotar ou falhar, o Praxis **pausa a fila**. Jamais alterna para chave de API paga ou outro provedor faturado por token.
4. **Proibição de Compra ou Expansão de Créditos:** O Praxis não interagirá com fluxos de billing, upgrade de plano ou aquisição automática de créditos adicionais.
5. **Suspensão Preventiva (*Fail-Closed*):** A **ausência de informações financeiras confiáveis bloqueia obrigatoriamente qualquer inferência real**. Sempre que o estado financeiro não estiver comprovadamente seguro antes do despacho, a execução é bloqueada e marcada para verificação humana.
6. **Proteção do Núcleo Crítico contra Automodificação (`[CONFIRMADO]`):** O núcleo de segurança/políticas, o validador independente e quaisquer mecanismos futuros de atualização/promoção **não poderão ser modificados e promovidos autonomamente sem aprovação humana explícita**.
7. **Conformidade com Termos de Uso:** É vedado qualquer mecanismo de contorno artificial de limites (como rotação automatizada não autorizada de contas pessoais ou scraping abusivo).

---

## 3. Separação entre Prioridade e Autorização `[CONFIRMADO]`

No modelo de domínio do Praxis, toda tarefa possui dois atributos ortogonais:

- **`Priority` (ex.: Baixa, Normal, Alta, Crítica):** Determina somente **quando** a tarefa será selecionada pelo agendador diante de recursos livres.
- **`Authorization` (Nível 0..5 + Grants Escopados):** Determina **o que** a tarefa pode realizar no sistema de arquivos, no Git, na rede e em ambientes externos.

Uma tarefa com prioridade `Crítica` em `Nível 1` continua impedida de editar código ou executar commits.

---

## 4. Níveis de Autorização (Proposta Inicial) `[PROPOSTO]`

| Nível | Nome | Ações Permitidas | Restrições Principais |
| :---: | :--- | :--- | :--- |
| **0** | **Observação** | Leitura do repositório, coleta de métricas estáticas, auditoria diagnóstica e geração de relatórios em área interna do Praxis. | Zero escrita na árvore de código ou Git; zero execução de mutações. |
| **1** | **Planejamento** | Tudo do N0 + elaboração de planos de execução, decomposição de tarefas, propostas de ADRs e artefatos de especificação sob revisão. | Proibido modificar código-fonte de produção ou executar operações Git mutáveis no repositório principal. |
| **2** | **Desenvolvimento Isolado** | Tudo do N1 + criação de `git worktree` isolada, edição de código e execução local de builds/testes dentro do sandbox da worktree. | Sem `git push`, sem abertura de PRs, sem alteração da branch principal (`main`), sem acesso externo não autorizado. |
| **3** | **Commits, Push e PRs Autorizados** | Tudo do N2 + criação de commits em branch dedicada da tarefa, `git push` para remoto autorizado e abertura/atualização de Pull Request após aprovação na validação independente. | Proibido merge na branch principal, force-push em branches compartilhadas ou deploy. |
| **4** | **Integração e Merge Condicionados** | Tudo do N3 + integração/merge em branch alvo quando **todas** as pré-condições determinísticas forem cumpridas (validação independente íntegra, suíte verde, políticas satisfeitas). | Qualquer anomalia de teste, queda de cobertura/contagem ou falta de testes suficientes rebaixa para aprovação humana obrigatória. |
| **5** | **Deploy e Operações Explicitamente Autorizadas** | Execução de rotinas de entrega/implantação ou ações operacionais previamente cadastradas e aprovadas para o escopo exato. | Exige grant explícito com escopo fechado, trilha de auditoria completa e continua subordinado às travas financeiras e políticas de segurança. |

---

## 5. Autorizações Específicas por Tarefa (*Task-Scoped Grants*) `[PROPOSTO]`

Além do nível padrão do projeto (por exemplo, operar rotineiramente em **Nível 2**), o operador humano poderá emitir uma autorização pontual para uma única tarefa:

- **Atributos do Grant:**
  - `TaskID`: identificador único da tarefa beneficiada (não transferível para subtarefas sem declaração explícita).
  - `GrantedLevel` ou `AllowedOperations`: permissão exata concedida (ex.: permitir `git push` apenas na branch `praxis/task-42`).
  - `TargetScope`: caminhos, branches ou comandos permitidos.
  - `ExpiresAt` / `MaxUses`: expiração temporal ou uso único.
  - `Revoked`: flag de revogação imediata verificada pelo Praxis antes de cada operação sensível.
- **Revogação:** A revogação por comando humano invalida imediatamente futuras ações da tarefa e interrompe subprocessos em andamento caso aplicável.

---

## 6. Isolamento Operacional e Proteção do Host `[PROPOSTO]`

1. **Separação Operacional de Workspace (`git worktree`):** Agentes em Nível 2+ nunca trabalharão diretamente na árvore de trabalho principal onde o usuário ou outras tarefas operam. Cada tarefa ativa receberá uma `worktree` dedicada em diretório controlado. **Importante:** `git worktree` oferece apenas **separação operacional** de arquivos/branches — **não constitui sandbox de segurança** (um processo filho ainda pode acessar outros caminhos do host se não houver confinamento em nível de SO/sandbox).
2. **Defesa em Profundidade para Subprocessos:**
   - Uso do modo `--sandbox` nativo do provedor (quando disponível e validado no `agy`), combinado a controles impostos pelo próprio Praxis fora do agente.
   - Nunca utilizar `--dangerously-skip-permissions`.
   - Passagem restrita de diretórios de workspace (sem adicionar diretórios sensíveis via `--add-dir`).
   - Execução em grupo de processos dedicado (`Setpgid: true`) para garantir encerramento completo da árvore de processos em timeouts.
   - Em VPS Linux, integração planejada com limites de recursos via `cgroups v2` / `systemd-run --user` (`MemoryMax`, `CPUQuota`, `TasksMax`).
3. **Proteção de Segredos e Configurações Locais:**
   - O Praxis nunca lê nem copia arquivos de credenciais OAuth do Antigravity ou de outros CLIs.
   - Customizações efêmeras de sessão (quando necessárias via CLI) devem priorizar flags de sessão não persistentes (como `--settings` em memória/arquivo temporário não sensível), jamais alterando a configuração global do usuário.
4. **Acesso Remoto Privado (VPS Futura):**
   - A futura interface web e API de controle do Praxis deverão escutar por padrão apenas em loopback (`127.0.0.1`), sendo acessadas remotamente via rede privada/túnel autenticado (ex.: WireGuard, Tailscale ou túnel SSH), nunca expostas abertamente na internet pública sem camada forte de autenticação e criptografia.
