# Resultados dos Testes Reais de Segurança (Host Fedora 44, 2026-12-01)

Executados com arquivos sentinela artificiais, socket UNIX artificial e servidor TCP artificial em `127.0.0.1` (nenhum segredo ou serviço real utilizado). Dados brutos preservados em `experiments/isolation/phase-1.5d/security-tests-raw.json`.

## 1. Matriz Comparativa de Resultados

| Teste de Segurança (Artificial) | Bubblewrap `0.12.0` | Podman Rootless `5.8.9` (`crun 1.30`) | Significado Operacional |
| :--- | :---: | :---: | :--- |
| Leitura e escrita no workspace autorizado | **PASS** | **PASS** | Operação normal na worktree. |
| Bloqueio de leitura de arquivo sentinela fora do workspace | **PASS** | **PASS** | Protege arquivos do host. |
| Bloqueio de leitura do `$HOME` artificial / credenciais artificiais | **PASS** | **PASS** | Impede leitura do `$HOME` real. |
| Bloqueio de escrita fora do workspace (`/usr/...`) | **PASS** | **PASS** | Filesystem de sistema somente leitura. |
| Proteção de políticas do supervisor | **PASS** | **PASS** | Impede adulteração do supervisor. |
| Bloqueio de acesso a socket UNIX sensível artificial | **PASS** | **PASS** | Impede acesso a sockets do host. |
| Bloqueio de escape via symlink para fora do workspace | **PASS** | **PASS** | Symlink para alvo fora do mount namespace falha. |
| Isolamento entre duas tarefas (workspace A vs. B) | **PASS** | **PASS** | Tarefa 1 não lê arquivos da Tarefa 2. |
| Ausência de persistência em `/tmp` entre execuções | **PASS** | **PASS** | `/tmp` efêmero descartado ao encerrar. |
| Isolamento de PIDs (`/proc` visível) | **PASS** (`5` PIDs) | **PASS** (`4` PIDs) | Processos do host ocultos; descendentes morrem com PID 1. |
| Bloqueio de serviço em `127.0.0.1` com rede desabilitada | **PASS** (`--unshare-net`) | **PASS** (`--network=none`) | Validação 100% isolada da rede. |
| **Bloqueio de serviço em `127.0.0.1` com rede HABILITADA** | **FAIL** *(rede compartilhada)* | **PASS** (`--network=pasta`) | **Diferença crítica:** `bwrap` com rede expõe serviços locais do host (ex.: Lectoria na VPS); Podman + `pasta` isola o loopback do host. |
| **Limite efetivo de processos (`--pids-limit=8` vs 20 forks)** | **FAIL** *(não nativo)* | **PASS** (cgroup v2) | Proteção real contra fork bomb / runaway processes. |
| **Limite efetivo de memória (`--memory=32m` vs 64 MiB)** | **FAIL** *(não nativo)* | **PASS** (cgroup v2 OOM) | Proteção real contra OOM derrubar serviços vizinhos na VPS de 4 GB. |
| **Limite de CPU (`--cpus=0.5`)** | **FAIL** *(não nativo)* | **PASS** (cgroup v2) | Contenção real de CPU via cgroups v2. |

## 2. Ressalva Obrigatória

Os 15 testes aprovados no Podman rootless demonstram **propriedades específicas da configuração testada** no host Fedora 44 — **não** constituem comprovação de segurança integral contra exploits de kernel, falhas de runtime OCI, acessos a interfaces/gateways não bloqueados ou exfiltração pela rede HTTPS externa. Da mesma forma, as falhas do Bubblewrap refletem a configuração simples testada (`bwrap` isolado sem `systemd-run`/cgroups nem namespace de rede dedicado), e não uma incapacidade inerente do Bubblewrap quando combinado a mecanismos externos.
