# Metodologia de Benchmarks Comparativos (Fase 1.5D)

## 1. Princípios

- **100% determinístico, sem chamadas de IA** (zero consumo de cota, zero rede externa).
- **Zero downloads de imagens:** Para o Podman rootless, foi construída localmente uma micro-imagem `FROM scratch` (`localhost/praxis-scratch:15d`, tempo de build `148,32 ms`, `0 bytes` baixados), montando `/usr`, `/etc`, `/bin`, `/sbin`, `/lib`, `/lib64` em `:ro` — garantindo paridade 1:1 de binários (`go`, `git`, `sh`) com Nativo e Bubblewrap.
- **Separação clara:** Tempo de preparação da imagem (`148,32 ms`) separado do tempo de execução; cache frio (`GOCACHE` vazio novo por repetição) separado de cache quente (`GOCACHE` compartilhado).
- **Repetições:** `N = 5` para workloads rápidos (`noop`, `io100`) e `N = 3` para workloads de repositório/compilação (`git_status`, `gotest_cold`, `gotest_warm`), reportando mediana, mínimo e máximo.
- **Limpeza verificada:** Imagem `localhost/praxis-scratch:15d` e diretório temporário removidos integralmente após os testes (consumo residual em disco = `0`).

## 2. Limitações Metodológicas Registradas

1. **Medição de RSS via `/usr/bin/time -f %M`:** No modo nativo, mede o pico RSS real do processo filho (`go test` frio: `305432 KiB`). No `bwrap --unshare-pid` (`~2300 KiB`) e no `podman run` (`~49500 KiB`), `/usr/bin/time` captura o RSS do processo wrapper/cliente (`bwrap` ou `podman` CLI), **não** a memória agregada da árvore de processos dentro do namespace/cgroup (`conmon` + `crun` + compilador Go). Portanto, os valores de RSS entre Nativo, Bubblewrap e Podman **não** representam a mesma grandeza agregada e não devem ser comparados como consumo total equivalente de RAM.
2. **Sem extrapolação direta para a VPS:** Os tempos abaixo foram medidos em um AMD Ryzen 5 5600GT (12 threads, 13 GiB RAM utilizável, Fedora 44) e **não** devem ser extrapolados linearmente para a VPS Hostinger (Ubuntu 24.04, 4 GB RAM compartilhada).
3. **Docker rootless não medido:** Indisponível no host (daemon Docker configurado apenas como rootful em `/var/run/docker.sock`).
4. **Arquivo bruto preservado:** `experiments/isolation/phase-1.5d/benchmarks-raw.json`.
