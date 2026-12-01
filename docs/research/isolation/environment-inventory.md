# Inventário Real do Ambiente — Host Fedora (2026-12-01)

Inspeção determinística executada diretamente no host Fedora sem `sudo`, sem instalação de pacotes e sem iniciar daemons permanentes.

## 1. Hardware e Sistema Operacional

- **SO:** Fedora Linux 44 (Workstation Edition)
- **Kernel:** `7.3.6-200.fc44.x86_64` (`x86_64`)
- **CPU:** AMD Ryzen 5 5600GT with Radeon Graphics (12 threads, virtualização `AMD-V`)
- **Memória:** `13 GiB` RAM utilizável (`16 GB` físicos com vídeo integrado), `8,0 GiB` Swap (`0 B` em uso)
- **Go:** `go1.26.11-X:nodwarf5 linux/amd64` | **Git:** `2.56.1` | **Antigravity CLI (`agy`):** `1.5.21`

## 2. Runtimes e Recursos de Isolamento

| Componente | Estado | Caminho / Versão | Observações |
| :--- | :---: | :--- | :--- |
| **Bubblewrap (`bwrap`)** | **Disponível** | `/usr/bin/bwrap` (`0.12.0`) | Funcional em modo rootless; já validado em 11/11 testes de confinamento. |
| **Podman** | **Disponível** | `/usr/bin/podman` (`5.8.9`) | **Rootless ativo**, `ociRuntime=crun`, `cgroupVersion=v2`, `cgroupManager=systemd`, `graphDriver=overlay`, `networkBackend=netavark`, `selinux=true`, `seccomp=/usr/share/containers/seccomp.json`. Nenhuma imagem remota baixada. |
| **crun** | **Disponível** | `/usr/bin/crun` (`1.30`) | Runtime OCI padrão do Podman rootless. |
| **runc** | **Disponível** | `/usr/bin/runc` (`1.5.3`) | Instalado no host. |
| **pasta** | **Disponível** | `/usr/bin/pasta` (`0^20261002.gcba3570-1.fc44`) | Networking rootless moderno do Podman 5 (substitui `slirp4netns`). |
| **slirp4netns** | Indisponível | `NOT_FOUND` | Não necessário no Fedora 44 devido ao `pasta`. |
| **fuse-overlayfs** | **Disponível** | `/usr/bin/fuse-overlayfs` (`fusermount3 3.18.3`) | Overlay nativo do kernel já ativo no Podman (`graphDriver=overlay`). |
| **Docker** | **Indisponível (rootless)** | `/usr/bin/docker` (`29.9.3`) | Daemon rootful em `/var/run/docker.sock` (`permission denied` sem root). Docker rootless **não** configurado. |
| **systemd-run** | **Disponível** | `/usr/bin/systemd-run` (`systemd 259`) | Cgroups v2 delegados ao usuário (`cgroup2fs`). |
| **unshare / prlimit / time** | **Disponíveis** | `util-linux 2.41.6`, `GNU Time 1.9` | Funcionais para isolamento auxiliar e medição. |
| **SELinux** | **Ativo** | `Enforcing` | Suportado nativamente pelo Podman (`label=disable` usado apenas em testes sobre `/usr` host-bind; imagens OCI usam labels SELinux padrão). |
| **User namespaces** | **Ativo** | `user.max_user_namespaces = 54994` | Suporte completo para rootless containers e `bwrap`. |
| **KVM (`/dev/kvm`)** | **Disponível (Fedora)** | `crw-rw-rw- root:kvm` | Disponível neste desktop Fedora; **não presumir** disponibilidade na VPS Hostinger. |
| **gVisor (`runsc`)** | Indisponível | `NOT_FOUND` | Instalação manual posterior exigiria binário `runsc` + configuração OCI. |
| **Firecracker** | Indisponível | `NOT_FOUND` | Instalação manual posterior exigiria binário `firecracker`, kernel Linux guest e rootfs. |

## 3. Instruções Manuais Caso Necessário Futuramente (NÃO EXECUTADO)

- **Docker rootless (não recomendado frente ao Podman já instalado):** exigiria `dockerd-rootless-setuptool.sh install`.
- **gVisor (`runsc`):** instalação manual do binário oficial `runsc` em `/usr/local/bin` e uso via `podman --runtime=runsc`.
- **Ubuntu 24.04 (VPS futura — não acessada nesta fase):** validar oportunamente `podman`, `crun`, `passt`/`pasta` (ou `slirp4netns`), `bubblewrap`, `cgroups v2` delegado ao usuário (`loginctl enable-linger`) e disponibilidade de AppArmor/userns (`kernel.apparmor_restrict_unprivileged_userns`).
