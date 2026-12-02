# Requisitos Futuros — Seleção Inteligente de Modelos e Roteamento Multi-Fornecedor

> **Classificação:** **Proposto / Futuro** (não implementado na Fase 1.5G.4).  
> Este documento consolida os requisitos definidos pelo proprietário para o futuro subsistema de seleção inteligente de modelos do Praxis, preservando rigor epistemológico e proteção financeira *fail-closed*.

---

## 1. Descoberta Dinâmica de Catálogo

- **Descoberta dinâmica de modelos disponíveis:** consultar periodicamente o catálogo real exposto por cada fornecedor autorizado (ex.: `agy models` confinado, sem inferência), nunca dependendo exclusivamente de listas estáticas hardcoded.
- **Identificação de modelos adicionados e removidos:** detectar automaticamente inclusões, remoções ou deprecações no catálogo de cada fornecedor, marcando modelos ausentes como indisponíveis sem substituição silenciosa insegura.

---

## 2. Classificação Empírica e Decomposição de Tarefas

- **Classificação baseada em capacidades e resultados observados:** classificar modelos por evidências reais observadas pelo Praxis (taxa de sucesso, aderência a escopo, qualidade de diff, retrabalho, duração e tokens), e não apenas por rótulos de marketing ou nome do modelo.
- **Separação por classe de complexidade:** distinguir explicitamente:
  1. **Tarefas determinísticas (sem IA):** executadas diretamente em código Go comum (parsing, diffs, validações, métricas, checagens de arquivo).
  2. **Tarefas leves:** documentação pontual, ajustes localizados, resumos estruturados.
  3. **Tarefas intermediárias:** implementação de funcionalidades bem delimitadas e testes unitários.
  4. **Tarefas complexas:** arquitetura, refatorações amplas, depuração de concorrência ou decisões de segurança.
- **Decomposição em subtarefas com seleção individual:** decompor objetivos maiores em subtarefas menores, selecionando individualmente o modelo mais adequado para cada subtarefa (por exemplo, modelos avançados para arquitetura e modelos leves para documentação quando adequado).
- **Otimização de granularidade:** equilibrar o tamanho das subtarefas para evitar repetição desnecessária de contexto (re-envio excessivo de prompt/sistema/arquivos a cada turno).

---

## 3. Telemetria Histórica e Economia de Recursos

- **Histórico observável por modelo e classe de tarefa:** registrar localmente (SQLite) sucesso/falha, tokens observados (`input`, `output`, `thinking`, `cache_read`, `total`), duração, taxa de retrabalho e consumo observado de cota.
- **Não assumir correlação linear com o tamanho do modelo:** o roteador **não deve assumir** que modelos menores sempre consomem menos tokens ou menos cota (um modelo menor pode gerar mais turnos, mais *thinking tokens* ou mais retrabalho em tarefas fora da sua faixa ideal).
- **Preferência por economia de recursos em execução noturna:** em janelas autônomas noturnas ou de baixa urgência, priorizar eficiência de cota/recursos e respeito a limites de memória/CPU da VPS.

---

## 4. Multi-Fornecedor, Grupos de Cotas e Proteção Financeira

- **Integração futura do Codex como fornecedor independente:** suportar múltiplos fornecedores agnósticos (ex.: Antigravity CLI e Codex) por trás da mesma interface `Provider` e dos mesmos gates de confinamento e validação.
- **Gerenciamento separado de grupos de cotas:** isolar o acompanhamento de cota e janelas de renovação por fornecedor e por grupo/família de modelos (quando aplicável), registrando estado `desconhecido` sempre que o fornecedor não expuser telemetria confiável.
- **Proibição absoluta de fallback pago não autorizado:** jamais ativar chaves de API pagas (`GEMINI_API_KEY`, `OPENAI_API_KEY`, Vertex AI/ADC ou `useG1Credits=true`) nem alternar silenciosamente para rotas faturadas por uso quando um grupo de cota estiver esgotado ou indisponível. O comportamento padrão permanece estritamente *fail-closed*.

---

## 5. Recuperação Determinística Antes de Nova Inferência

- **Prioridade determinística sobre re-execução de IA:** antes de solicitar qualquer nova inferência a um modelo de IA após uma falha, o futuro orquestrador inteligente deverá avaliar deterministicamente se a falha pode ser resolvida por:
  1. **Revalidação** do candidato existente sobre baseline corrigida;
  2. **Correção de infraestrutura** (ambiente, sandbox, container, limites);
  3. **Recuperação de artefatos** preservados com verificação de integridade (manifesto e hash de diff);
  4. **Reexecução de ferramentas determinísticas** (`gofmt`, `go vet`, `go test`, `go build`);
  5. **Retomada de etapa interrompida** sem descartar trabalho válido já produzido.
- **Critério estrito para nova inferência:** somente solicitar nova inferência quando houver necessidade comprovada de novo trabalho semântico ou de implementação (ex.: defeito lógico no código produzido ou conflito não resolvível deterministicamente).
- **Sem retries automáticos nesta fase:** o mecanismo atual (`praxis self-revalidate`) exige autorização explícita do proprietário e preserva integralmente o histórico e o veredito anterior.
