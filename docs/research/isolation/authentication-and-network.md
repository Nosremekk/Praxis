# Autenticação de Fornecedores e Política de Rede

## 1. Estratégia de Autenticação (Zero Cópia de Credenciais)

Regras inegociáveis mantidas: o Praxis **jamais** lê, copia, imprime, exporta ou armazena tokens OAuth, API keys ou cookies em argumentos, prompts, SQLite, relatórios ou evidências.

- **Perfil dedicado manual (sem copiar o `$HOME` pessoal do proprietário):**
  - Para rodar o cliente oficial `agy` dentro de um container Podman rootless, o proprietário cria e autentica manualmente um diretório dedicado mínimo no host (ex.: `~/.local/share/praxis/profiles/antigravity/`), montado como `HOME=/agent-home` (ou `XDG_*` dedicado) **somente** na sessão do agente daquele fornecedor.
  - Benefícios:
    - O `$HOME` pessoal real (`~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.config`, documentos, outros projetos) **nunca** é montado no container.
    - Separação limpa entre fornecedores futuros (`profiles/antigravity/`, `profiles/codex/`).
    - Revogação simples e imediata (encerrar sessão ou apagar o diretório do perfil dedicado sem afetar o ambiente pessoal).
  - **Risco residual documentado (Arquitetura A):** Enquanto o `agy` executar ferramentas no mesmo container que seu diretório de sessão, uma ferramenta comprometida dentro do container poderia ler os arquivos do perfil dedicado em `/agent-home/.gemini/antigravity-cli`. Mitigação parcial imediata: perfil dedicado + `--sandbox` interno + revisão de diff/validação externa; eliminação completa apenas na futura Arquitetura B (Broker + Worker separado).
  - **Nota de compatibilidade a validar antes da 1ª execução em container:** Verificar se o `--sandbox` interno do `agy 1.5.21` funciona dentro de um container Podman rootless (userns aninhado) ou se requer configuração específica sem desativar barreiras globais.

## 2. Classificação Rigorosa de Regimes de Rede

| Regime de Rede | Onde Usar | Protege `127.0.0.1` do Host? | Impede Exfiltração para Internet? | Observação |
| :--- | :--- | :---: | :---: | :--- |
| **1. Rede desabilitada (`--unshare-net` / `--network=none`)** | **Validador Independente** (sempre) e builds offline | **Sim** | **Sim** | Comprovado em Bubblewrap e Podman. |
| **2. Rede compartilhada (host network, ex.: `bwrap` sem `--unshare-net`)** | **Rejeitado para agentes** | **Não** *(comprovado: conectou em `127.0.0.1` do host!)* | **Não** | Risco inaceitável na VPS compartilhada com Lectoria. |
| **3. Rede isolada sem filtragem de destinos (`podman --network=pasta`)** | **Agentes reais (curto prazo, supervisionado)** | **Sim** *(comprovado: bloqueou `127.0.0.1` do host!)* | **Não** *(saída HTTPS ampla)* | **Ressalva:** NAT/namespace `pasta` isola o loopback do host, mas **não** equivale a filtragem de destinos externos. |
| **4. Rede restrita por política verificável (egress proxy HTTP/HTTPS + rede interna sem rota direta)** | **Evolução futura (produção / VPS)** | **Sim** | **Sim (por allowlist de domínios)** | Compatível com Podman rootless via sidecar proxy na mesma rede interna `--internal` (sem inventar lista de endpoints; allowlist configurada após observação oficial). |

## 3. Riscos Residuais de Rede no Curto Prazo

Enquanto o agente operar no regime 3 (`--network=pasta` sem egress proxy), um código malicioso no repositório alvo ainda poderia tentar exfiltrar arquivos da **worktree isolada** para a internet externa. Isso é mitigado parcialmente operando inicialmente apenas em projetos confiáveis do próprio proprietário (Project Self), com supervisão humana e sem segredos na worktree.
