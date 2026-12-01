# ADR 0003: Segurança Financeira Fail-Closed e Gestão Conservadora de Cotas

- **Data:** 2026-12-01
- **Status:** **Confirmada** *(Políticas financeiras)* / **Proposta** *(Modelo de pools e estimativa local)*

---

## Contexto

Agentes autônomos operando em background (inclusive em janelas noturnas) podem consumir grandes volumes de tokens rapidamente. Dois fatos constatados na auditoria inicial tornam este ponto crítico:
1. O servidor `agy acp` anuncia métodos de autenticação faturáveis (`gemini-api-key` e `agent-platform`/Vertex AI ADC) ao lado dos métodos OAuth (`oauth-personal`, `oauth-business`).
2. O `agy 1.5.20` não expõe comando documentado na CLI para consulta direta de saldo restante nas janelas de 5 horas ou semanal, nem detalha nos metadados de `models.txt` o agrupamento de cotas entre os 27 modelos listados.

Inventar endpoints não oficiais violaria tanto o rigor técnico quanto potencialmente os termos de utilização dos fornecedores.

## Decisão

### Confirmado
1. **Postura *Fail-Closed* Absoluta:** Se o Praxis não puder confirmar que a execução ocorrerá sob recurso/autenticação explicitamente autorizado pelo usuário e sem cobrança adicional, a execução **deve ser suspensa imediatamente**.
2. **Vedação de Cobrança e Contorno:** É proibido comprar créditos, habilitar cobrança extra, usar chaves pagas como fallback automático ou tentar contornar limites de cota dos fornecedores.
3. **Ausência de Invenção:** Nenhuma URL não documentada, fórmula fictícia ou scraping será criado para simular leitura de saldo. Estados não verificáveis serão representados explicitamente como `desconhecido`, `indisponível` ou `desatualizado`.

### Proposto
1. **Sanitização Determinística de Ambiente:** Subprocessos de agentes serão iniciados com ambiente mínimo construído por allowlist, excluindo chaves de API pagas ou credenciais ADC não autorizadas — reconhecendo explicitamente que a sanitização de variáveis **não comprova, isoladamente, ausência de cobrança adicional** (ex.: arquivos locais de credenciais ou plano ativo no provedor).
2. **Modelo Multidimensional de Cotas:** Estruturar o gestor futuro de cotas considerando:
   - Limites de janela curta (**5 horas**) e janela longa (**semanal**);
   - **Pools compartilhados de modelos** configuráveis pelo usuário;
   - **Reservas obrigatórias para uso manual** humano;
   - Ponderação conservadora por tamanho de contexto/nível de esforço (`effort`);
   - Persistência dos contadores locais e estados de *cooldown* em SQLite para sobreviver a reinicializações sem zerar tetos.

### Pendente
- Identificação empírica das mensagens/códigos exatos de esgotamento de cota emitidos pelo `agy` (`OQ-06`) e verificação do campo `_meta.antigravity.tier` (`OQ-04`).

## Consequências

- **Positivas:** Risco zero de surpresa financeira em fatura de cartão/nuvem e preservação da usabilidade diária da ferramenta para o desenvolvedor humano.
- **Negativas / Trade-offs:** Em estado `desconhecido` ou `desatualizado`, o Praxis poderá pausar preventivamente antes do limite real do servidor ser atingido (falso positivo conservador), priorizando segurança sobre vazão máxima.
