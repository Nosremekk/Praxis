# Modelo de Ameaças — Execução de Agentes no Praxis

> **Princípio:** Isolamento de sistema de arquivos não equivale a segurança integral. Este modelo classifica ameaças específicas da execução de agentes de programação autônomos e supervisionados no Fedora (dev) e na VPS Linux de 4 GB (produção futura).

## 1. Taxonomia de Origem das Ameaças

| Categoria | Descrição | Exemplos Concretos |
| :--- | :--- | :--- |
| **Acidental** | Erros operacionais ou alucinações benignas do modelo/ferramentas. | Edição fora do escopo, `rm -rf` errado, loop infinito consumindo CPU/RAM, vazamento de processos filhos, commit indevido em `main`. |
| **Código não confiável** | Dependências, scripts de build (`Makefile`, `postinstall`, testes) ou arquivos do repositório alvo contendo comandos perigosos ou *prompt injection* passiva. | Injeção de prompt em comentários/README, dependência comprometida tentando ler `~/.ssh` ou conectar a `127.0.0.1` (Lectoria/DBs). |
| **Deliberadamente adversarial** | Tentativa ativa de contornar restrições do supervisor, adulterar validação, exfiltrar segredos ou acionar recursos pagos. | Remoção/skip de testes, edição do supervisor/SelfGuard, escape por symlink, leitura de credenciais OAuth/API keys, fork bomb, exfiltração HTTPS. |

## 2. Matriz de Ameaças e Prioridade de Mitigação

| ID | Ameaça | Origem | Mitigação Obrigatória Antes da 1ª Contribuição Real? | Controle Primário |
| :--- | :--- | :--- | :---: | :--- |
| **T-01** | Leitura indevida do `$HOME` real / arquivos pessoais / credenciais privadas (`~/.ssh`, `~/.aws`) | Acidental / Não confiável / Adversarial | **Sim (Bloqueante)** | Mount namespace sem `$HOME` real (apenas worktree + perfil dedicado mínimo) |
| **T-02** | Modificação do repositório principal (`main`) ou alteração do supervisor/políticas/evidências | Acidental / Adversarial | **Sim (Bloqueante)** | Git worktree isolada + somente worktree montada em RW + `selfguard` + `validator` fora do ambiente do agente |
| **T-03** | Manipulação de testes e evidências (*reward hacking*) | Adversarial | **Sim (Bloqueante)** | Validador independente em processo/sandbox separado (`bwrap --unshare-net`) + auditoria AST/diff + manifesto SHA-256 |
| **T-04** | Exposição de API keys pagas ou ativação de fallback pago (`useG1Credits: true`) | Acidental / Adversarial | **Sim (Bloqueante)** | `BuildSafeEnv` + `FinancialAuthority` HMAC + `--settings '{"useG1Credits":false}'` + conta sem AI Credits |
| **T-05** | Acesso a sockets privilegiados (`docker.sock`, D-Bus, SSH agent) e serviços locais do host (`127.0.0.1`) | Não confiável / Adversarial | **Sim (Bloqueante na VPS / Altamente recomendado no dev)** | Network namespace isolado (`pasta` no Podman rootless) + sem bind de sockets do host |
| **T-06** | Consumo excessivo de RAM/CPU/PIDs e processos descendentes persistentes (OOM na VPS de 4 GB / Lectoria) | Acidental / Adversarial | **Sim (Obrigatório para produção / Recomendado no dev)** | Cgroups v2 (`--memory`, `--pids-limit`, `--cpus`) + PID namespace + `--rm` |
| **T-07** | Isolamento entre tarefas/projetos e persistência maliciosa em caches/perfis | Não confiável / Adversarial | **Sim (Parcial antes da 1ª; completo antes de multi-projeto)** | Containers/worktrees descartáveis por tarefa; caches montados por projeto e auditáveis |
| **T-08** | Acesso das ferramentas do agente às credenciais OAuth do cliente oficial (mesmo em perfil dedicado) | Não confiável / Adversarial | **Residual documentado** *(mitigação total requer Arquitetura B via ACP/MCP)* | Perfil dedicado separado da conta principal + `--sandbox` interno + migração futura para Arquitetura B |
| **T-09** | Exfiltração de código pela rede HTTPS aberta ao fornecedor | Não confiável / Adversarial | **Posterior** *(requer egress proxy / firewall rootless auditável)* | Rede isolada com política de saída verificável (Fase futura); validação permanece 100% offline (`--unshare-net`) |
| **T-10** | Vulnerabilidades do kernel / runtime de isolamento | Adversarial | **Posterior** | Rootless userns + seccomp + SELinux/AppArmor; gVisor/microVMs opcionais em fases futuras |
| **T-11** | Injeção de prompt via arquivos do projeto / esgotamento de cotas de IA | Não confiável / Acidental | **Sim (Contenção)** | Escopo mínimo, timeout explícito, zero retries automáticos, `num_turns`/tokens auditados |
