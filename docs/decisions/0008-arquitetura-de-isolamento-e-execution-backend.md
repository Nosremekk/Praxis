# ADR 0008: Arquitetura Híbrida de Isolamento (Podman Rootless para Agentes + Bubblewrap para Validação) e Interface `ExecutionBackend`

- **Status:** **Aprovada de maneira condicionada** *(aprovada pelo proprietário na Fase 1.5E como direção arquitetural; NÃO autoriza inferências reais, liberação prematura de `CheckAgentConfinement` nem operação autônoma)*
- **Data:** 2026-12-01
- **Referências:** `docs/research/isolation/*`, `experiments/isolation/phase-1.5d/*`, ADR 0001, ADR 0003, ADR 0005

---

## 1. Contexto

Na Fase 1.5C, a execução real de agentes no Project Self foi mantida bloqueada *fail-closed* (`CheckAgentConfinement`) porque a configuração simples de Bubblewrap (`--unshare-net`) é incompatível com os requisitos de rede HTTPS e estado de sessão do cliente oficial `agy 1.5.21`, e remover `--unshare-net` sem mecanismos adicionais expõe o loopback (`127.0.0.1`) do host e não aplica limites de recursos.

Os experimentos empíricos da Fase 1.5D no host Fedora 44 (`bwrap 0.12.0`, `podman 5.8.9` rootless com `crun 1.30`, `pasta`, `cgroups v2` + `systemd`) demonstraram:
1. **Propriedades específicas testadas:** Podman rootless passou em 15/15 verificações artificiais da configuração testada (incluindo bloqueio de `127.0.0.1` com `--network=pasta` e aplicação de `--memory`, `--pids-limit` e `--cpus` via cgroups v2). A configuração simples testada do Bubblewrap não ofereceu essas 4 garantias *(ressalva: Bubblewrap não é inerentemente incapaz de limitar recursos quando combinado a `systemd`, cgroups e namespaces adicionais)*.
2. **Desempenho:** Bubblewrap possui startup `~76x` menor (`5,36 ms` vs `410,33 ms`), sendo adequado para comandos curtos repetidos e offline da validação independente; em tarefas longas (`> 4 s`), o overhead do Podman (`~350–410 ms`) é pequeno.
3. **Separação de credenciais via ACP (`agy 1.5.21`):** A viabilidade da delegação integral de ferramentas via ACP permanece **inconclusiva** (handshake `initialize` validado offline, mas delegação total de ferramentas e controle financeiro por sessão não comprovados).
4. **Runtimes não testados:** Docker rootless não foi avaliado experimentalmente por indisponibilidade no host (não demonstrado como inferior ao Podman).

---

## 2. Decisão Aprovada de Maneira Condicionada `[APROVADA CONDICIONADAMENTE]`

Adotar uma **arquitetura híbrida de isolamento** coordenada por uma interface mínima `ExecutionBackend` que diferencia explicitamente capacidades anunciadas, configuradas, experimentalmente verificadas, indisponíveis e desconhecidas:

1. **Supervisor Nativo em Go `[CONFIRMADO]`:** Mantido como processo nativo leve.
2. **Backend de Validação Independente `[CONFIRMADO]`:** Manter **Bubblewrap (`--unshare-net`)** como backend padrão offline (`gofmt`, `go vet`, `go test`, `go build`).
3. **Backend Candidato Principal para Agentes Reais `[APROVADO CONDICIONADAMENTE]`:** **Podman Rootless** (Arquitetura A + C: container descartável `--read-only`, `--network=pasta`, cgroups v2 configuráveis, worktree/workspace isolado sem montar `$HOME` real nem repositório principal, perfil dedicado manual do fornecedor). **Condição:** compatibilidade integral com `agy 1.5.21` e política de rede permanecem pendentes de validação; o gate `CheckAgentConfinement` permanece bloqueado até verificação das pré-condições.
4. **Evolução Futura `[PROPOSTO / PENDENTE]`:** Ambientes OCI reproduzíveis por projeto, filtragem de egress verificável (já que `pasta` isoladamente não filtra destinos externos) e separação futura entre broker autenticado e worker sem credenciais (Arquitetura B) caso suportada pelos fornecedores.

---

## 3. Consequências

### Positivas
- Elimina o bloqueio de `127.0.0.1` e protege serviços vizinhos (ex.: Lectoria na VPS de 4 GB) contra OOM e fork bombs via cgroups v2.
- Preserva a velocidade do validador independente em Bubblewrap (`~5 ms` startup).
- Viabiliza ambientes reproduzíveis por projeto via imagens OCI sem poluir o host.
- Mantém independência de fornecedor (funciona para Antigravity, Codex e futuros CLIs) sem exigir daemon rootful (`dockerd`) nem `/dev/kvm`.

### Negativas e Riscos Residuais
- Na Arquitetura A + C, ferramentas executadas dentro do container do agente ainda compartilham o ambiente do perfil dedicado do cliente oficial (mitigado por perfil dedicado separado do `$HOME` pessoal e validação externa independente; eliminação total apenas na futura Arquitetura B).
- Rede `--network=pasta` sem egress proxy ainda permite saída HTTPS ampla (risco de exfiltração de código da worktree; mitigado inicialmente operando apenas em projetos do proprietário e planejando egress proxy futuro).
- Exige validação prévia da execução do `agy 1.5.21` dentro do Podman rootless (compatibilidade com `--sandbox` interno) antes de liberar `CheckAgentConfinement`.
