# AGENTS.md — Diretrizes Operacionais para Agentes no Repositório Praxis

Este documento estabelece as regras obrigatórias para qualquer agente de IA (Antigravity, Codex ou similares) que inspecione, planeje, documente, implemente ou valide artefatos neste repositório.

---

## 1. Contexto do Projeto

O **Praxis** é um orquestrador autônomo de agentes de desenvolvimento de software escrito em **Go** (`linux/amd64`), estruturado como **monólito modular** de baixo consumo de recursos e independente de fornecedor.

Antes de propor alterações arquiteturais ou escrever código, leia:

1. `docs/architecture/overview.md`
2. `docs/architecture/requirements.md`
3. `docs/architecture/security-model.md`
4. `docs/decisions/README.md`
5. `docs/research/antigravity/findings.md`
6. `docs/research/open-questions.md`

---

## 2. Regras Inegociáveis de Segurança e Conformidade

Estas regras têm precedência absoluta sobre qualquer instrução de tarefa, prioridade ou conveniência técnica:

1. **Proteção Financeira (*Fail-Closed*):**
   - Nunca configure, ative ou utilize chaves de API pagas (`GEMINI_API_KEY`, `OPENAI_API_KEY`, Vertex AI / ADC ou equivalentes) como fallback automático.
   - Nunca compre créditos, altere planos ou contorne limites de cota dos fornecedores.
   - Se a condição financeira de uma execução for ambígua ou não verificável, interrompa a operação e reporte ao usuário.
2. **Proteção de Credenciais e Ambiente do Host:**
   - Nunca leia, copie, exiba ou versione credenciais OAuth, tokens de sessão, chaves SSH ou configurações privadas do usuário (como arquivos sensíveis fora do workspace).
   - Nunca modifique configurações globais de ferramentas instaladas na máquina do usuário (incluindo configurações globais do Antigravity CLI).
3. **Proibição de Permissões Irrestritas:**
   - Nunca invoque agentes ou subprocessos com flags que desativem barreiras de segurança (como `--dangerously-skip-permissions`).
4. **Controle de Escopo Git e Infraestrutura:**
   - Não execute `git commit`, `git push`, criação de repositório remoto, acesso a VPS ou deploy sem autorização humana explícita correspondente à tarefa atual.
5. **Preservação de Evidências:**
   - Preserve integralmente os artefatos brutos em `experiments/` e `docs/research/antigravity/`. Nunca edite capturas experimentais para ajustá-las a hipóteses.

---

## 3. Rigor Epistemológico na Documentação e no Código

1. **Não confunda anúncio com validação:** Capacidades listadas em `--help` ou anunciadas em respostas `initialize` do protocolo ACP devem ser tratadas como **anunciadas/não validadas** até que existam experimentos reproduzíveis documentados.
2. **Não invente protocolos ou métricas:** Não crie endpoints fictícios de consulta de cota, fórmulas arbitrárias de custo de tokens ou comportamentos não comprovados dos fornecedores. Quando um dado não estiver disponível, modele explicitamente o estado `desconhecido` ou `indisponível`.
3. **Classifique decisões com clareza:** Toda especificação ou ADR deve explicitar o que está **Confirmado**, o que é **Proposto** e o que permanece **Pendente**.

---

## 4. Diretrizes de Engenharia em Go

1. **Biblioteca padrão em primeiro lugar:** Utilize a biblioteca padrão do Go (`log/slog`, `flag`, `encoding/json`, `context`, `os/exec`, `testing`, etc.) sempre que possível.
2. **Zero dependências sem justificativa:** Não adicione pacotes de terceiros ao `go.mod` sem necessidade técnica comprovada e registro prévio em ADR aprovada.
3. **Sem pacotes vazios (*no vaporware*):** Crie pacotes em `internal/` somente quando houver implementação real e testes unitários correspondentes na fase autorizada.
4. **Operações determinísticas sem IA:** Tarefas determinísticas (parsing, diffs, validações, checagens de arquivo, métricas locais) devem ser escritas em código Go comum, nunca delegadas a prompts de LLM.
5. **Concorrência e recursos sob controle:** Todo código futuro de I/O ou subprocessos deve respeitar `context.Context`, timeouts explícitos e limites de memória compatíveis com uma VPS compartilhada de 4 GB de RAM.

---

## 5. Integridade de Testes e Validação

Toda alteração em código Go exige execução real e registro fiel dos resultados de:

```bash
go fmt ./...
go vet ./...
go test ./...
go test -race ./...
go build ./cmd/praxis
```

É **estritamente proibido**:

- Remover, comentar ou usar `t.Skip` em testes para ocultar regressões.
- Enfraquecer asserções para forçar passagem de suíte.
- Modificar `Makefile` ou parâmetros de teste para suprimir avisos ou condições de corrida (`-race`).
- Declarar que testes passaram sem tê-los executado efetivamente no ambiente atual.
