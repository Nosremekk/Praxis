# Resultados Consolidados dos Benchmarks (Host Fedora 44, 2026-12-01)

Dados brutos preservados em `experiments/isolation/phase-1.5d/benchmarks-raw.json`. Preparação única da imagem local `FROM scratch` no Podman: `148,32 ms` (`0 bytes` baixados).

## 1. Tabela Consolidada (Tempo de Parede — Mediana e Dispersão)

| Workload | N | Nativo (Mediana [Min–Max]) | Bubblewrap 0.12.0 (Mediana [Min–Max]) | Podman Rootless 5.8.9 / crun (Mediana [Min–Max]) | Docker Rootless |
| :--- | :---: | :--- | :--- | :--- | :---: |
| **Comando simples (`/usr/bin/true`)** | 5 | `1,16 ms` `[1,05–1,36]` | `5,36 ms` `[4,59–5,65]` | `410,33 ms` `[334,93–899,85]` | Indisponível |
| **I/O 100 arquivos (`create+sha256+rm`)** | 5 | `7,67 ms` `[7,55–23,21]` | `11,84 ms` `[11,70–12,75]` | `393,62 ms` `[378,54–412,94]` | Indisponível |
| **Git (`git status --porcelain`)** | 3 | `3,14 ms` `[2,98–3,59]` | `7,75 ms` `[7,27–7,79]` | `401,79 ms` `[382,15–455,52]` | Indisponível |
| **Go test `./internal/version` (cache frio)** | 3 | `4181,76 ms` `[4116,36–4274,29]` | `4178,92 ms` `[3880,15–4267,28]` | `4199,11 ms` `[4182,39–4297,68]` | Indisponível |
| **Go test `./internal/version` (cache quente)** | 3 | `120,50 ms` `[118,72–3935,32*]` | `125,22 ms` `[124,04–126,74]` | `486,15 ms` `[477,98–742,71]` | Indisponível |

*\*Nota: na primeira iteração de `gotest_warm_native` o diretório `warm-gocache` ainda estava sendo populado (`3935,32 ms`); as 2 iterações quentes seguintes levaram `120,50 ms` e `118,72 ms`.*

## 2. Memória Observada (com Ressalva Metodológica)

- **Nativo (`go test` frio):** pico RSS do processo/árvore = `305.432 KiB` (`~298 MiB`); `go test` quente = `87.140 KiB` (`~85 MiB`).
- **Wrapper `bwrap`:** `~2.300 KiB` (overhead do próprio wrapper, excluindo filhos no PID namespace).
- **Cliente CLI `podman`:** `~49.500 KiB` (`~48 MiB` de overhead do cliente `podman` durante criação/espera do container, excluindo filhos dentro do cgroup).
- **Consumo residual após encerramento (`--rm` + `podman rmi`):** `0` containers ativos, `0` processos órfãos, `0` espaço residual em disco.

## 3. Conclusões Empíricas de Desempenho

1. **Validação determinística (múltiplos comandos rápidos e offline):** Bubblewrap impõe apenas `~4 ms` de overhead por invocação (`~76x` menor que o startup do Podman), sendo claramente superior para o pipeline de validação determinística (`gofmt`, `go vet`, `go test`, `go build`).
2. **Sessões de agentes reais (segundos a minutos):** Em workloads de `> 4 s` (`gotest_cold`), o tempo total do Podman rootless (`4199 ms`) é praticamente indistinguível do nativo (`4182 ms`) e do Bubblewrap (`4179 ms`). O overhead fixo de `~350–410 ms` por container é desprezível frente a uma sessão de agente (`5,4 s` a vários minutos).
