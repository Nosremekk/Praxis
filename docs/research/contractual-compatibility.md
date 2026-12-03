# Compatibilidade Contratual e Financeira — Antigravity CLI & Google AI Pro (Fase 2.4)

**Data da consulta:** `2026-12-02`  
**Escopo:** Execução automatizada e não assistida (incluindo servidor remoto/VPS) utilizando o executável oficial `agy` vinculado a assinatura individual Google AI Pro.

---

## 1. Separação Epistemológica Obrigatória

| Dimensão | Estado Atual | Evidência / Observação |
| :--- | :--- | :--- |
| **Capacidade técnica** | **Confirmado** | `agy 1.5.22` suporta `--print`, `--output-format json`, `--sandbox`, `--settings '{"useG1Credits":false}'`, `agy models` e `agy usage --json`. |
| **Configuração financeira local** | **Confirmado (local)** | `useG1Credits: false`, allowlist de ambiente sem chaves de API e bloqueio *fail-closed* de fallback pago estão ativos localmente no Praxis. |
| **Confirmação externa de cobrança** | **Desconhecido** | O servidor do provedor não retorna atestação criptográfica de cobrança zero via CLI (`confirmed_externally: "unknown"`). |
| **Autorização contratual para execução noturna não assistida em VPS** | **Pendente de verificação direta do titular** | Os resumos de busca em `antigravity.google` e `policies.google.com` indicam permissão para uso headless do executável oficial `agy` em uso individual e proibição de compartilhamento de credenciais, proxies de modelo e loops ilimitados; contudo, o texto integral verbatim da Seção 6 dos *Google Antigravity Additional Terms of Service* e dos termos vigentes da assinatura *Google AI Pro* **não foi lido na íntegra** nesta sessão. |

---

## 2. Fontes Consultadas (2026-12-02)

1. **`antigravity.google`** (*Google Antigravity Additional Terms of Service*, Seção 6 / documentação oficial de CLI headless e cotas — obtido via resumo de busca em `2026-12-02`):
   - Indica permissão para invocar o executável oficial não modificado `agy` em modo headless (`agy -p` / `--print`) e integração via ACP.
   - Indica proibição explícita de: (a) colher ou reutilizar tokens OAuth fora do runtime oficial; (b) usar o Antigravity como proxy bruto de modelos; (c) compartilhar ou fazer *pooling* de assinatura entre múltiplos usuários; (d) loops autônomos ilimitados para contornar limites.
2. **`policies.google.com`** (*Google Terms of Service*, incorporando termos de IA generativa — obtido via resumo de busca em `2026-12-02`):
   - Proíbe abuso automatizado, contorno de medidas de proteção e uso de saídas para treinar modelos concorrentes.

---

## 3. Política Fail-Closed Adotada no Praxis

1. **Ausência de proibição encontrada ≠ autorização confirmada.**
2. Enquanto o titular da conta não revisar diretamente o texto integral dos termos aplicáveis à sua assinatura e emitir explicitamente `-contractual-confirmed` na concessão (`OperationalGrant.ContractualCompatibilityOK`), **a execução real não assistida permanece bloqueada fail-closed** em `ValidateGrantForRealInference`.
3. O Praxis nunca implementa mecanismos para contornar limites de cota, autenticação, restrições do provedor ou faturamento.
