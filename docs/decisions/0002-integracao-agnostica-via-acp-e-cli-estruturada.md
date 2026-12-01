# ADR 0002: Abstração Agnóstica de Fornecedores com ACP Preferencial e CLI Alternativa

- **Data:** 2026-12-01
- **Status:** **Proposta** *(Independência de fornecedor confirmada; fluxos pós-handshake pendentes de validação experimental)*

---

## Contexto

O Praxis deve suportar inicialmente o **Antigravity CLI (`agy 1.5.20`)** e preservar capacidade real de integrar futuramente **Codex** e outros agentes de engenharia de software.

A auditoria inicial mostrou que:
1. O handshake JSON-RPC `initialize` via `stdio` no `agy acp` já foi experimentalmente validado (`experiments/acp/initialize-response.json`), retornando `protocolVersion: 1`.
2. Entretanto, os métodos subsequentes de sessão, envio de prompts e controle de ferramentas via ACP foram apenas anunciados em `agentCapabilities`, não validados experimentalmente ainda.
3. Além disso, `agy --help` anuncia flags de execução não-interativa estruturada (`--print`, `--output-format json|stream-json`, `--json-schema`, `--sandbox`, `--settings`), e futuros fornecedores podem suportar apenas CLI estruturada ou dialetos distintos.

## Decisão

### Confirmado
1. **Desacoplamento de Fornecedor:** O núcleo do Praxis interagirá exclusivamente com uma interface interna neutra (`Provider`), nunca importando detalhes específicos do Antigravity nas regras de orquestração, segurança, cotas ou validação.
2. **Não-Implementação Prematura na Fase 1.0:** Nenhuma comunicação ACP real é implementada antes que o protocolo completo de sessão seja experimentalmente documentado.

### Proposto
1. **ACP como Transporte Preferencial:** Adotar o **Agent Client Protocol (ACP)** via JSON-RPC 2.0 sobre `stdio` como candidato primário para agentes que o suportem adequadamente.
2. **CLI Estruturada como Alternativa Técnica:** Manter no desenho da camada de adaptadores suporte à invocação por **CLI não-interativa estruturada** (`json` / `stream-json`), servindo tanto para fornecedores sem ACP quanto como contingência técnica para o mesmo fornecedor autorizado.
3. **Proibição de Confusão com Fallback Financeiro:** A alternativa entre ACP e CLI restringe-se estritamente ao protocolo local de comunicação; jamais autoriza migração para APIs HTTP cobradas por uso.

### Pendente
- Validação experimental reproduzível dos métodos de sessão ACP no `agy 1.5.20` (`OQ-02`, `OQ-03`, `OQ-04`).
- Validação experimental da saída `--output-format stream-json` e do comportamento real da flag `--sandbox` (`OQ-03`).

## Consequências

- **Positivas:** Protege o projeto contra mudanças nas flags/metadados transitórios observados no `agy 1.5.20` (como campos duplicados `camelCase`/`snake_case`) e viabiliza suporte futuro ao Codex sem refatoração estrutural.
- **Negativas / Trade-offs:** Exige manter um mapeamento canônico de eventos e erros que represente o denominador comum útil entre ACP e CLI estruturada.
