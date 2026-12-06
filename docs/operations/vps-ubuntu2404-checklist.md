# Plano Operacional e Checklist para VPS — Fase 3.0 (Ubuntu 24.04, 4 GB RAM, Coexistência com Lectoria)

> **Escopo (Fase 2.6 -> Preparação da Fase 3.0):** Plano operacional e checklist de implantação na VPS Ubuntu 24.04 LTS (`amd64`). **Nenhuma implantação ou acesso à VPS foi executado nesta etapa.**

---

## 0. Arquitetura Operacional Alvo na VPS

- **Host:** VPS Linux Ubuntu 24.04 LTS (`amd64`), 4 GB RAM compartilhada com o **Lectoria**.
- **Isolamento de processos e acesso:** usuário de serviço dedicado `praxis` (sem `sudo` sem senha, sem acesso a diretórios/segredos do Lectoria); acesso administrativo **exclusivamente privado via Tailscale** (nenhuma porta pública exposta pelo Praxis).
- **Orquestração e concorrência:** concorrência global estrita de **1 tarefa por vez** (`concurrency: 1`), acionada por timer `systemd` (`OnCalendar`) na janela noturna (`23:00`–`07:00 America/Sao_Paulo`) com `praxis schedule run -once` — sem daemon em polling agressivo e sem `Restart=always` em loop de IA.
- **Regime financeiro:** `paid_fallback: false` permanente; zero chaves de API pagas no ambiente do serviço; execução vinculada exclusivamente a concessões finitas, revogáveis e à assinatura existente.

---

## 1. Sistema Operacional e Kernel (Ubuntu 24.04 LTS `amd64`)

- [ ] Confirmar kernel Linux `>= 6.8` com **cgroups v2** unificado ativo (`/sys/fs/cgroup/cgroup.controllers` contendo `cpu`, `memory`, `pids`).
- [ ] Confirmar *unprivileged user namespaces* ativos para usuário dedicado `praxis` (verificar `kernel.apparmor_restrict_unprivileged_userns` no Ubuntu 24.04 — pode exigir perfil AppArmor específico para `bwrap` e `podman` rootless!).
- [ ] Confirmar `subuid` e `subgid` configurados para o usuário dedicado (`/etc/subuid`, `/etc/subgid`, faixa mínima `65536`).
- [ ] Habilitar *lingering* apenas quando autorizado para serviços de usuário `systemd`: `loginctl enable-linger praxis`.

## 2. Dependências de Runtime

- [ ] **Go `1.26+`** (ou entrega de binário estático/compilado `linux/amd64` verificado por SHA-256).
- [ ] **Git** (`>= 2.40`) com `worktree` funcional.
- [ ] **Podman rootless (`>= 4.9` / `5.x`)** + `pasta` (`passt`) para isolamento de rede sem acesso ao loopback do host.
- [ ] **Bubblewrap (`bwrap`)** testado fora de containers (`PRAXIS_REAL_BWRAP_TEST=1`).
- [ ] **Antigravity CLI (`agy`)** oficial instalado em caminho imutável monitorado por `ProviderBinaryFingerprint` (desabilitar auto-update silencioso durante janelas operacionais ou aceitar pausa automática ao detectar rotação de SHA-256).
- [ ] **Tailscale** configurado para acesso administrativo privado (zero exposição pública de portas do Praxis).

## 3. Coexistência com o Lectoria (Orçamento de 4 GB de RAM)

> **Regra obrigatória:** limites individuais de containers **não** representam o consumo total do host (o supervisor Go, SQLite, Lectoria, SO e cache de página compartilham os mesmos 4 GB).

- [ ] Medir baseline de RAM/CPU/disco consumida pelo **Lectoria** em operação normal antes de instalar o Praxis.
- [ ] Garantir **swap conservador** (ex.: `2 GB` swapfile com `vm.swappiness=10`) apenas como amortecedor contra picos transitórios, nunca como substituto de limites rígidos.
- [ ] Configurar **concorrência global = 1** (`concurrency: 1`) — nunca executar agente em container Podman simultaneamente com validação pesada (`go test -race` / `pytest`).
- [ ] Aplicar `systemd` slice dedicado (`praxis.slice`) com teto de host:
  - `MemoryHigh=1536M` / `MemoryMax=1800M` (preservando `>= 2 GB` para Ubuntu + Lectoria).
  - `CPUQuota=75%`
  - `TasksMax=256`
- [ ] Definir **janelas de manutenção** (`maintenance_windows`) evitando horários de backup ou pico de uso do Lectoria.

## 4. Autenticação, Credenciais e Armazenamento

- [ ] Usuário Linux dedicado (`praxis`) sem `sudo` sem senha e sem acesso ao diretório de produção/segredos do Lectoria.
- [ ] Diretórios XDG sob `0700` (`~/.config/praxis`, `~/.local/share/praxis`) e arquivos sensíveis (`praxis.db`, ledger, perfil OAuth dedicado) sob `0600`.
- [ ] Perfil OAuth dedicado exclusivo para o container em `~/.local/share/praxis/profiles/antigravity` (nunca montar `$HOME` do host).
- [ ] Zero variáveis de API pagas (`GEMINI_API_KEY`, `OPENAI_API_KEY`, `GOOGLE_APPLICATION_CREDENTIALS`) no ambiente do serviço `systemd`.
- [ ] Monitorar espaço em disco livre (`min_free_disk_mb >= 1024`) e política de retenção/limpeza de `worktrees/` e `evidence/` (`max_evidence_storage_mb <= 512`).

## 5. Recuperação e Encerramento Seguro

- [ ] Configurar `systemd` com `TimeoutStopSec=60s` e `KillMode=mixed` (permitindo encerramento gracioso da tarefa em andamento dentro do tempo limite e limpeza de containers Podman órfãos).
- [ ] **Não** habilitar `Restart=always` agressivo para loops de IA; usar timer `systemd` (`OnCalendar`) alinhado à janela operacional (`23:00`–`07:00 America/Sao_Paulo`), invocando `praxis schedule run -once` sem polling agressivo.
- [ ] Confirmar que reinicializações acionam `RecoverInterrupted` + `MarkOrphanReservationsUncertain` (nunca liberando automaticamente reserva de IA incerta).
- [ ] Confirmar bloqueio contratual resolvido pelo titular (`docs/research/contractual-compatibility.md`) antes de habilitar qualquer concessão real na VPS.

## 6. Backups, Logs e Observabilidade

- [ ] **Backup consistente do SQLite:** agendar backup diário fora da janela operacional usando `sqlite3 ~/.local/share/praxis/praxis.db ".backup '<destino>'"` (nunca copiar `.db` quente com `cp` durante escrita), preservando também `promotion-ledger.json` sob `0600`.
- [ ] **Logs estruturados (`journald`):** direcionar `stdout`/`stderr` (`log/slog`) do serviço `praxis` para `systemd-journald` com retenção limitada (`SystemMaxUse`), sem jamais logar tokens, credenciais ou prompts brutos não sanitizados.
- [ ] **Monitoramento agregado por cgroups v2:** coletar periodicamente `memory.current`, `memory.peak`, `cpu.stat` e `pids.current` do slice `praxis.slice` para auditar o impacto real sobre os 4 GB compartilhados com o Lectoria.
- [ ] **Verificação pós-implantação (somente após Fase 3.0 autorizada):** validar `praxis confinement-test`, `praxis queue run -once -dry-run -verify-confinement` e uma primeira tarefa `T0` puramente determinística antes de habilitar qualquer concessão real de IA na VPS.

## 7. Portabilidade Linux e Instalação Independente (Fase 3.0.3.1 — Ubuntu 24.04)

### 7.1 Toolchains Externos em Diretórios Personalizados
- O executor determinístico (`internal/tools/executor.go`) suporta toolchains oficiais fora de `/usr/bin` (incluindo `/opt/praxis/bin` -> `/opt/praxis/toolchains/go1.26.11/bin/`), configuráveis explicitamente via:
  - `PRAXIS_TRUSTED_BIN_DIRS=/opt/praxis/bin`
  - `PRAXIS_TRUSTED_TOOLCHAIN_DIRS=/opt/praxis/toolchains`
- **Regras de segurança preservadas:** o `PATH` herdado nunca é aceito indiscriminadamente; links simbólicos têm o destino canônico validado contra propriedade (`root` ou UID do supervisor), ausência de permissão world-writable e exclusão de `WorkDir`, `/tmp`, `/var/tmp` e `/dev/shm`.
- No Bubblewrap, montam-se em modo `:ro` **apenas** `GOROOT`, o diretório do symlink confiável (se fora de `/usr`) e `GOMODCACHE` (`/opt/praxis/cache/gomod`). Nunca se monta `/opt` integralmente. `HOME`, `GOCACHE` e `GOPATH` permanecem isolados em `/tmp` efêmero, com `GOPROXY=off`, `GOSUMDB=off` e `GOTOOLCHAIN=local`.

### 7.2 Identidade Git Dedicada
- Promoções locais (`self-promote` e auto-integração N4) exigem identidade Git dedicada explícita (precedência: `-git-author-name`/`-git-author-email` -> `PRAXIS_GIT_AUTHOR_NAME`/`PRAXIS_GIT_AUTHOR_EMAIL` -> `git config --local` do repositório alvo), nunca dependendo de `~/.gitconfig` global do operador.
- Caso `git add` ou `git commit` falhem após `applyPatchStrict`, as alterações aplicadas e staged são revertidas cirurgicamente sem gravar o ledger nem consumir a autorização.

### 7.3 Diferenças Fedora vs. Ubuntu 24.04 (Podman 4.9.3, SELinux, AppArmor e CGO/`-race`)
- **SELinux ausente / AppArmor ativo:** `PodmanRootlessBackend` detecta `selinuxEnabled` via `podman info` (com fallback `/sys/fs/selinux/enforce`) e omite automaticamente `:Z`/`:z` nas montagens quando SELinux está desabilitado no host, preservando o confinamento AppArmor e `--security-opt=no-new-privileges`.
- **Shell POSIX (`dash`):** fixtures de teste usam `printf '%s\n'` em vez de `echo` com `\n`, garantindo portabilidade idêntica entre `bash` (Fedora) e `dash` (Ubuntu `/bin/sh`).
- **CGO e `-race`:** quando `RunRace=true` é habilitado, o validador verifica explicitamente `CGO_ENABLED!=0` e a presença de compilador C (`cc`/`gcc`/`clang`), emitindo diagnóstico explícito (`CheckFailed`) se indisponível — nunca omitindo silenciosamente.
- **Paralelismo e custo de recompilação:** `GOMAXPROCS=1` é validado e propagado com segurança. Como o `GOCACHE` do validador é efêmero dentro do Bubblewrap (para evitar contaminação entre implementador e validador), compilações Go repetidas incorrem em rebuild a frio; em fase futura, pode-se avaliar um cache somente-leitura pré-aquecido de stdlib, mantendo sempre o `GOCACHE` gravável isolado por execução.

### 7.4 Empacotamento Reproduzível, Atualização Segura e Rollback do Binário
- **Build reproduzível com metadados Git:**
  ```bash
  COMMIT=$(git rev-parse --short HEAD)
  BUILT=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
    -ldflags "-s -w -X praxis/internal/version.Version=0.1.0-alpha.1+3031 -X praxis/internal/version.Commit=${COMMIT} -X praxis/internal/version.BuildTime=${BUILT}" \
    -o /tmp/praxis-linux-amd64 ./cmd/praxis
  sha256sum /tmp/praxis-linux-amd64
  ```
- **Atualização segura na VPS:** preservar o binário anterior como `/opt/praxis/bin/praxis.prev`, instalar o novo em arquivo temporário no mesmo filesystem (`/opt/praxis/bin/praxis.new`), verificar SHA-256 e `./praxis.new version`, e trocar atomicamente via `mv -f /opt/praxis/bin/praxis.new /opt/praxis/bin/praxis`.
- **Rollback imediato:** `mv -f /opt/praxis/bin/praxis.prev /opt/praxis/bin/praxis` (o schema SQLite não sofreu alteração na Fase 3.0.3.1).

### 7.5 Bateria Real de Confinamento e Recursos na VPS (Fase 3.0.5.1)
- Executar `TestPodmanBackend_RealSecuritySuite` dentro de `user-$(id -u praxis).slice` utilizando exclusivamente sentinelas sintéticas e perfil fictício (nunca o perfil OAuth real):
  - `PRAXIS_REAL_PODMAN_TEST=1`
  - `PRAXIS_TEST_IMAGE=localhost/praxis-antigravity-agent:bookworm-slim`
  - `PRAXIS_TEST_IMAGE_DIGEST=sha256:fc491a9931178054618b1abbcacac234784afca4cc7cb29d6e93694281852d81`
  - `PRAXIS_TEST_MEMORY_MB=512`
  - `PRAXIS_TEST_PIDS_MAX=64`
  - `PRAXIS_TEST_CPUS=0.5`
  - `PRAXIS_TEST_TIMEOUT=120s`
- Confirmar que a suíte valida boot efetivo, controle positivo em `/workspace`, bloqueio e integridade das sentinelas (HOME real, fora do workspace, políticas, evidências, workspace concorrente, symlinks, sockets Docker/Podman, mounts `:ro`, loopback do host em `none` e `pasta`), limites efetivos `cgroups v2`, cancelamento sincronizado pós-boot e limpeza de containers sem órfãos.
- Executar `TestPodmanBackend_RealAgyModels` separadamente com `PRAXIS_DEDICATED_HOME=/var/lib/praxis/profiles/antigravity` apenas para validação metadata-only do catálogo (`agy models`), sem prompt de inferência.
