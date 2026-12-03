# Checklist de Preparação para VPS — Ubuntu 24.04 (4 GB RAM, Coexistência com Lectoria)

> **Escopo (Fase 2.5):** Checklist operacional de preparação antes da Fase 3.0. **Nenhuma implantação ou acesso à VPS foi executado nesta fase.**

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
