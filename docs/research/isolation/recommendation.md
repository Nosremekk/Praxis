# Recomendação Arquitetural e Proposta de Interface `ExecutionBackend`

> **Status:** Recomendação técnica fundamentada nas evidências da Fase 1.5D, **aguardando decisão explícita do proprietário** antes de qualquer migração ou liberação de `CheckAgentConfinement`.

## 1. Recomendações Separadas por Contexto

1. **Desenvolvimento Local (Fedora 44, 16 GB RAM):**
   - **Supervisor:** Binário Go nativo (`praxis`), sem containerização obrigatória.
   - **Execução de Agentes Reais:** **Podman Rootless (`5.8.9`, `crun`, `--network=pasta`, `--read-only`, `--rm`, cgroups v2 `--memory`/`--pids-limit`/`--cpus`)** combinando **Arquitetura A + C** (worktree montada em RW + perfil dedicado manual do fornecedor sem `$HOME` real e sem repositório principal).
   - **Validação Independente:** Manter **Bubblewrap (`0.12.0`, `--unshare-net`)** — `~76x` mais rápido no startup para comandos curtos determinísticos (`gofmt`, `go vet`, `go test`, `go build`), 100% offline.

2. **VPS Futura (Hostinger, Ubuntu 24.04, 4 GB RAM compartilhada com Lectoria):**
   - **Supervisor:** Serviço `systemd --user` (ou usuário Linux dedicado `praxis`) com `ProtectHome`, `ProtectSystem=strict`, `NoNewPrivileges`, `MemoryMax` e concorrência máxima `1` (serializando estritamente turno do agente vs. `go test -race`).
   - **Execução de Agentes:** **Podman Rootless** com limites configuráveis de cgroups v2 (hipótese inicial de configuração: `--memory=1536m --pids-limit=256 --cpus=1.5` — **não** constitui garantia absoluta contra OOM no host nem valor definitivo, devendo ser calibrada em testes reais) e `--network=pasta` (isola o loopback do host, mas **não** constitui política completa de filtragem de egress).
   - **Pré-requisitos pendentes na VPS:** (a) confirmação contratual de execução em VPS com OAuth pessoal (`OQ-11`); (b) verificação real na VPS de `podman`, `cgroups v2` delegado, `pasta`/`slirp4netns` e política AppArmor de userns no Ubuntu 24.04.

3. **Validação Independente:**
   - **Manter Bubblewrap (`--unshare-net`)** como backend padrão (opcionalmente combinável com imagens OCI por projeto no futuro quando a toolchain não estiver instalada no host).

4. **Evolução de Longo Prazo:**
   - Manter a arquitetura preparada para migrar gradualmente de **Arquitetura A + C** para **Arquitetura B + C (Broker autenticado + Worker OCI separado sem credenciais)** assim que fornecedores (Antigravity ACP/MCP ou Codex) comprovarem delegação integral de ferramentas sem execução local no processo autenticado.
   - Adicionar **egress proxy** em rede `--internal` do Podman para política de saída verificável (Regime de Rede 4) antes de operar em repositórios não confiáveis.

---

## 2. Proposta de Interface `ExecutionBackend` (Sem Implementação Antecipada)

Para evitar forçar Bubblewrap, Podman e futuras microVMs a aparentarem garantias idênticas, a interface proposta expõe explicitamente **capacidades declaradas e verificadas** (`BackendCapabilities`):

```go
package isolation

import (
    "context"
    "time"
)

type BackendKind string

const (
    BackendBubblewrap     BackendKind = "bubblewrap"
    BackendPodmanRootless BackendKind = "podman_rootless"
)

type NetworkPolicy string

const (
    NetDisabled          NetworkPolicy = "disabled"
    NetIsolatedNoEgress  NetworkPolicy = "isolated_no_egress_filter" // ex.: pasta (bloqueia host loopback)
    NetEgressFiltered    NetworkPolicy = "egress_filtered"           // futuro: rede interna + proxy
)

// BackendCapabilities declara explicitamente o que o backend realmente garante
// (evita equiparar garantias heterogêneas entre bwrap, Podman e microVMs).
type BackendCapabilities struct {
    Kind                    BackendKind
    FilesystemIsolation     bool
    PIDNamespace            bool
    HostLoopbackIsolatedNet bool // true em Podman+pasta; false em bwrap com rede
    CgroupMemoryLimit       bool // true em Podman cgroups v2; false em bwrap puro
    CgroupPIDsLimit         bool
    CgroupCPULimit          bool
    OCIProjectImages        bool
    SeccompDefault          bool
}

type RunSpec struct {
    WorkDir       string
    ReadOnlyBinds []string
    ProfileDir    string // perfil dedicado do fornecedor (opcional, nunca $HOME real)
    ImageDigest   string // opcional para backends OCI
    Network       NetworkPolicy
    MemoryMaxMB   int
    PIDsMax       int
    CPUQuota      float64
    Timeout       time.Duration
    Env           []string // já sanitizado por BuildSafeEnv
    Command       []string
}

type RunOutcome struct {
    ExitCode        int
    Stdout          string
    Stderr          string
    StdoutTruncated bool
    StderrTruncated bool
    Duration        time.Duration
    GuaranteesNote  string
}

type ExecutionBackend interface {
    Capabilities(ctx context.Context) (BackendCapabilities, error)
    Prepare(ctx context.Context, spec RunSpec) error
    Run(ctx context.Context, spec RunSpec) (RunOutcome, error)
    Cleanup(ctx context.Context) error
}
```

---

## 3. Estado Atual de `CheckAgentConfinement` e Próxima Etapa Mínima

- **`CheckAgentConfinement` permanece bloqueado *fail-closed*** (`ExternalConfinementGuaranteed: false`) — nenhuma liberação prematura foi feita.
- **Menor experimento adicional necessário para desbloquear a 1ª contribuição real (após aprovação da ADR 0008 pelo proprietário):**
  1. Proprietário cria manualmente um perfil dedicado mínimo (ex.: `~/.local/share/praxis/profiles/antigravity`) e autentica `agy` nele (sem copiar o `$HOME` pessoal).
  2. Validar offline (`agy --version` e `agy models`, sem inferência) a execução do `agy 1.5.21` dentro de um container Podman rootless (`--network=pasta --read-only --memory=1536m --pids-limit=256`) montando **apenas** a worktree + perfil dedicado, verificando também a compatibilidade com `--sandbox` interno.
  3. Implementar o adaptador `PodmanRootlessBackend` atrás de `ExecutionBackend`, atualizar `CheckAgentConfinement` para liberar execução **somente** quando esse backend estiver verificado e ativo, e então autorizar a 1ª tarefa real `praxis self-contribute` (`Info.Short()` em `internal/version/`).
