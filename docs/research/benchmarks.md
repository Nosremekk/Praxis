# Benchmarks, Medições de Recursos e Validação de Ambiente

Este documento registra medições reproduzíveis separando explicitamente a origem (**proprietário em host Fedora** vs. **agente em sandbox**). Demonstrações distintas não devem ser comparadas diretamente como benchmarks equivalentes.

---

## 1. Referências Históricas Informativas

### Fase 1.2 — Medição do Proprietário (Host)
- **Cenário:** binário stdlib sem SQLite.
- **Pico RSS:** `3616 KiB`
- **Tamanho do binário:** `~4,2 MiB`
- **Tempo externo exibido:** `0,00 s` | **Exit code:** `0`

### Fase 1.3 — Medição do Agente (Sandbox Aninhado)
- **Cenário:** `demo-persistent` com `modernc.org/sqlite v1.64.0`.
- **Pico RSS (`demo-persistent`):** `11692 KiB`
- **Tamanho do binário:** `~12 MB`
- **Inicialização (`version`):** `2,82 ms`
- **Duração interna (`demo-persistent`):** `62,76 ms`

### Fase 1.3 — Validação Independente do Proprietário (Host Fedora Fora do Sandbox)
Evidências fornecidas diretamente pelo proprietário em execução real no Fedora:
- **Isolamento verificado funcionalmente no host:**
  - `setpgid`: `available=true`
  - **Bubblewrap `0.12.0`**: `functional=true`
  - `unshare`: `functional=true`
  - `systemd-run`: `functional=true`
  - `prlimit`: disponível em `/usr/bin/prlimit`
  - `user.max_user_namespaces`: `54994`
  - **Cgroups v2:** confirmado (`cgroup2fs`)
- **Demonstração `demo-persistent` no Fedora:**
  - Exit status: `0` (recuperação SQLite, criação/limpeza de worktree, execução determinística autorizada e bloqueio de ferramenta não autorizada reproduzidos com sucesso)
  - **Pico RSS:** `9672 KiB`
  - **Duração interna:** `49.12306 ms` | **Duração externa:** `0,05 s`
  - **Tamanho do binário:** `~12 MiB`
- **Ressalva obrigatória de segurança:** A disponibilidade funcional do Bubblewrap no host Fedora **não comprova confinamento completo**. Ainda devem ser validados experimentalmente os limites efetivos de acesso a arquivos, rede, processos, credenciais e diretórios protegidos.

---

## 2. Como Reproduzir Benchmarks Go (Fase 1.4)

```bash
go test -bench=. -benchmem -run=^$ ./internal/bench
```

Compara apenas execuções equivalentes sob condições comparáveis (mesmo hardware, perfil de carga e versão de Go).
