# Compatibilidade Contratual e Financeira — Antigravity CLI & Google AI Pro (Fases 2.4–2.5)

**Data da revisão:** `2026-12-03`
**Versão observada do cliente oficial:** `agy 1.5.23` (`linux/amd64`)

---

## 1. Matriz de Modalidades de Uso (Classificação Epistemológica)

| Modalidade | Capacidade Técnica | Status Contratual | Limitação / Condição |
| :--- | :--- | :--- | :--- |
| **Uso interativo local** | **Confirmado** | **Esperado pelo produto** *(verificar texto integral oficial)* | Uso individual padrão na máquina do titular. |
| **CLI headless (`agy -p` / `--print`)** | **Confirmado** (`1.5.22` / `1.5.23`) | **Indicado em citações secundárias da Seção 6 (`antigravity.google/terms`); texto integral não verificado diretamente** | Proibido usar tokens OAuth fora do binário oficial, atuar como proxy bruto de modelo ou compartilhar assinatura. |
| **Execução supervisionada (1 chamada explícita)** | **Confirmado** (`praxis contribute`) | **Requer confirmação direta do titular nos termos oficiais** | Depende de verificação de `antigravity.google/terms` e `one.google.com/terms-of-service` pelo titular. |
| **Execução não assistida (madrugada / fila)** | **Implementado e testado em simulação** | **NÃO confirmado — bloqueado fail-closed** | Planos consumer (*Google One / Google AI Pro*) possuem cláusulas anti-abuso e detecção automática de padrões de tráfego; não pode ser presumida sem leitura direta dos termos oficiais vigentes. |
| **Utilização em servidor remoto (VPS)** | **Não implantado ainda** | **NÃO confirmado — bloqueado fail-closed** | Além dos termos do Antigravity/Google One, exige confirmação explícita quanto à operação contínua em servidor remoto com conta individual. |

---

## 2. Fontes Oficiais a Verificar Diretamente pelo Titular

> **Limitação metodológica obrigatória (`2026-12-03`):** nesta sessão não houve leitura direta do documento integral (HTML/PDF verbatim) publicado nas URLs oficiais abaixo; apenas resumos e citações secundárias foram retornados por busca web. Portanto, **a compatibilidade contratual NÃO é declarada confirmada**.

1. **Google Antigravity Additional Terms of Service:** `https://antigravity.google/terms`
   - *Trecho citado em fonte secundária (não verificado diretamente no domínio oficial):* a Seção 6 vedaria: (a) uso de tokens OAuth/entitlements fora do runtime oficial; (b) modificação do runtime ou uso como proxy bruto de modelos para loops externos; (c) compartilhamento/pooling/revenda de assinatura; e permitiria executar o harness oficial não modificado via interfaces suportadas (ACP, chamada como ferramenta/subagente, CLI headless).
2. **Google One Additional Terms of Service (planos Google AI Pro):** `https://one.google.com/terms-of-service`
   - *Limitação:* planos de assinatura individual podem impor restrições a uso comercial, automatização contínua não assistida ou tráfego de servidor; exige leitura direta da versão vigente no país da conta (Brasil).
3. **Google Terms of Service (inclui termos de IA generativa):** `https://policies.google.com/terms`
   - *Restrições conhecidas:* proibição de abuso automatizado, contorno de medidas técnicas de proteção e uso de saídas para treinar modelos concorrentes.

---

## 3. Separação entre Dimensões e Política Fail-Closed

- **Capacidade técnica** (`Confirmado`) ≠ **Configuração financeira local** (`useG1Credits: false`, `paid_fallback: false` — `Confirmado localmente`) ≠ **Confirmação externa de cobrança** (`Desconhecido`) ≠ **Autorização contratual** (`Não confirmada`).
- **Ausência de proibição encontrada ≠ autorização confirmada.**
- O bloqueio em `scheduler.ValidateGrantForRealInference` (`ContractualCompatibilityOK` exigido explicitamente) **permanece intacto e não foi enfraquecido**.
