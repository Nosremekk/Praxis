# ADR 0007: Comparativo de Drivers SQLite em Go e Estratégia de Persistência

- **Data:** 2026-12-01
- **Status:** **Proposta / Pendente de Aprovação Humana** *(A escolha do driver exige autorização explícita antes da adição ao `go.mod`)*

---

## Contexto

O Praxis precisa persistir tarefas, dependências, histórico de tentativas, métricas e estado de recuperação em SQLite sobre Linux `amd64` (incluindo VPS de 4 GB RAM), preservando o modelo de monólito modular em binário único e a disciplina de zero dependências externas sem aprovação prévia.

## Comparativo Objetivo de Drivers SQLite para Go

| Critério | `modernc.org/sqlite` | `mattn/go-sqlite3` | `ncruces/go-sqlite3` (via `wazero`) |
| :--- | :--- | :--- | :--- |
| **Necessidade de `cgo`** | Não (Go puro via transpiler C->Go) | Sim (requer `gcc`/libc no build) | Não (SQLite compilado para WebAssembly) |
| **Dependências transitivas** | Moderadas (~6–10 pacotes `modernc.org/*`, `uuid`) | Mínimas (praticamente zero em Go; depende de toolchain C) | Baixas (`tetratelabs/wazero` puro Go) |
| **Portabilidade / Binário único** | Excelente (binário estático puro, cross-compile simples) | Boa em Linux nativo; cross-compile exige toolchain C alvo | Excelente (binário estático puro, cross-compile simples) |
| **Manutenção** | Ativa e amplamente adotada no ecossistema Go | Consolidada e madura (referência histórica) | Ativa e moderna, base de usuários menor que as anteriores |
| **Licenciamento** | BSD-3-Clause (SQLite em domínio público) | MIT (SQLite em domínio público) | MIT / Apache-2.0 (`wazero`) |
| **Segurança** | Sem superfície `cgo` direta; código transpilado grande | C nativo maduro (amalgamation oficial do SQLite) | Sandbox WASM adicional sobre o código C do SQLite |
| **Consumo de recursos (VPS 4 GB)** | Baixo em runtime; build um pouco mais lento | Muito baixo em runtime e build rápido (com `gcc`) | Overhead moderado de memória da VM WASM (~dezenas de MB) |

### Recomendação Proposta `[PROPOSTO]`
- **Candidato principal:** **`modernc.org/sqlite`** (pela combinação de binário estático puro sem `cgo`, baixo consumo em runtime na VPS de 4 GB, licença BSD-3-Clause permissiva e manutenção ativa).
- **Alternativa pragmática:** **`mattn/go-sqlite3`** caso o proprietário prefira o menor número possível de dependências Go e aceite `cgo`/`gcc` no ambiente Linux `amd64`.
- **Estado atual na Fase 1.2:** Nenhuma dependência externa foi adicionada ao `go.mod`. Implementa-se apenas a interface `task.Store` e um `MemoryStore` determinístico para testes até aprovação explícita do driver pelo proprietário.

---

## Estratégia de Transações, Recuperação e Migrações `[PROPOSTO]`

1. **Transações ACID e WAL:**
   - Habilitar `PRAGMA journal_mode=WAL`, `PRAGMA foreign_keys=ON` e `PRAGMA busy_timeout=5000`.
   - Toda transição de estado de tarefa + registro de tentativa ocorrerá dentro de uma única transação SQLite (`BEGIN IMMEDIATE`), impedindo execução duplicada ou perda silenciosa.
2. **Recuperação de Tarefas Interrompidas (Pós-Queda / Reinicialização):**
   - Na inicialização do motor (`RecoverInterrupted`), qualquer tarefa encontrada em estado `Running` é movida atomicamente para `Interrupted` com motivo explícito.
   - **Proibição de retomada automática insegura:** Tarefas em `Interrupted` nunca retornam automaticamente para `Ready` ou `Running`; exigem inspeção/reconciliação ou aprovação explícita.
3. **Migrações Versionadas Determinísticas:**
   - Tabela `schema_migrations(version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)` gerenciada por código Go nativo com arquivos SQL embutidos (`embed.FS`), aplicadas sequencialmente em transação na subida.
