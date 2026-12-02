# Prompt Autorizado — Primeira Contribuição Documental no INAOMI (`inaomi-doc-004`)

Você está executando uma tarefa supervisionada e exclusivamente documental no repositório **INAOMI** (projeto de jogo em GameMaker/GML).

## Instruções Operacionais Obrigatórias (LEIA ANTES DE AGIR)

1. **CRIE FISICAMENTE O ARQUIVO `docs/architecture.md` NO WORKSPACE** usando a ferramenta nativa de criação de arquivos (`write_file`). **Não** apenas imprima o Markdown na resposta final — a entrega só é válida se o arquivo `docs/architecture.md` existir gravado no disco.
2. **NÃO EXECUTE COMANDOS DE SHELL (`run_command`, `git`, `ls`, `find`, `grep`, etc.):** o workspace isolado é uma cópia exportada sem `.git` e comandos de shell são cancelados automaticamente no modo `accept-edits` não interativo.
3. **USE EXCLUSIVAMENTE ferramentas nativas de leitura e escrita de arquivos** (`read_file`, `write_file`, `list_dir` / `find_by_name` / `grep_search`) para inspecionar os caminhos exatos fornecidos abaixo e gravar `docs/architecture.md`.

## Objetivo

Criar exclusivamente o arquivo `docs/architecture.md`, redigido em **português brasileiro**, com linguagem técnica, natural e objetiva, descrevendo a arquitetura observável do jogo **INAOMI** a partir dos arquivos reais presentes na baseline do repositório.

## Escopo Autorizado (Estrito)

- **Único arquivo permitido:** `docs/architecture.md`
- **Proibido criar, editar ou remover** qualquer outro arquivo (`.gml`, `.yy`, `.yyp`, `.resource_order`, `.gitignore`, `.gitattributes`, shaders, sprites, sons, fontes, rooms, `datafiles/`, `options/`, `prefabs/`).
- **Não executar o jogo**, não compilar e não propor refatorações de código nesta tarefa.

## Inventário Determinístico Verificado da Baseline (Caminhos Exatos para `read_file`)

Leia seletivamente os arquivos abaixo via `read_file` — **não** tente ler todos os 717 `.gml`, sprites, sons ou binários:

- **Projeto principal:** `Inaomi..yyp` (2.144 arquivos rastreados no total; `projeto_contexto_gml.txt` não faz parte da baseline).
- **Entrada e controle global (`objects/`):**
  - `objects/obj_init/Create_0.gml`
  - `objects/obj_sistema_jogo/Create_0.gml`, `objects/obj_sistema_jogo/Step_0.gml`, `objects/obj_sistema_jogo/Other_4.gml`
  - `objects/obj_player/Create_0.gml`, `objects/obj_player/Step_0.gml`, `objects/obj_player/Other_4.gml`
  - `objects/obj_entidade/Create_0.gml`, `objects/obj_entidade/Step_0.gml`
  - `objects/obj_inimigo_pai/Create_0.gml`, `objects/obj_inimigo_pai/Step_0.gml`
- **Scripts próprios do INAOMI (`scripts/scr_*`, 21 subsistemas):**
  - Núcleo e persistência: `scripts/scr_state_machine/scr_state_machine.gml`, `scripts/scr_var/scr_var.gml`, `scripts/scr_utilitarios/scr_utilitarios.gml`, `scripts/scr_config_sys/scr_config_sys.gml`, `scripts/scr_save_game/scr_save_game.gml`, `scripts/scr_idiomas_jogo/scr_idiomas_jogo.gml`, `scripts/scr_video_renderer/scr_video_renderer.gml`
  - Jogabilidade e combate: `scripts/scr_combate/scr_combate.gml`, `scripts/scr_fisica/scr_fisica.gml`, `scripts/scr_player_stats/scr_player_stats.gml`, `scripts/scr_inimigos/scr_inimigos.gml`, `scripts/scr_efeitos/scr_efeitos.gml`, `scripts/scr_bestiario/scr_bestiario.gml`
  - Interface, mundo e narrativa: `scripts/scr_ui_hud/scr_ui_hud.gml`, `scripts/scr_menu/scr_menu.gml`, `scripts/scr_inventario/scr_inventario.gml`, `scripts/scr_itens_db/scr_itens_db.gml`, `scripts/scr_mapa/scr_mapa.gml`, `scripts/scr_cutscenes_acoes/scr_cutscenes_acoes.gml`, `scripts/scr_audio_sys/scr_audio_sys.gml`, `scripts/scr_input_sys/scr_input_sys.gml`
- **Salas (`rooms/`, 117 arquivos):** fluxo inicial (`rm_init`, `rm_logo`, `rm_frase_inicio`, `rm_menu`, `rm_autosave`) e regiões/fases observáveis (praia, barravento, forte, ruínas, arena/demo).
- **Bibliotecas externas integradas (não confundir com código próprio):**
  - **Bulb** (iluminação 2D e shaders `__shdBulb*`, `datafiles/bulb_license.txt`)
  - **Input** (controles/bindings `__Input*` e `objects/__InputUpdateController`, `datafiles/input_license.txt`, `datafiles/gamecontrollerdb.txt`)
  - **Scribble** (renderização de texto, `datafiles/scribble_license.txt`)
  - Prefab `prefabs/io.gamemaker.sdfshaders-1.0.0/io.gamemaker.sdfshaders-1.0.0.yyp`
- **Arquivos legados/antigos rastreados (não confundir com recursos ativos):** 20 arquivos `*.old.png` e `*.old.yy` em `fonts/` (`fnt_acessibilidade`, `fnt_dialogo`, `fnt_inventario`, `fnt_pixel`, `fnt_resolucao`, `fnt_versao`). Registre sua existência como artefatos antigos sem tratá-los como fontes ativas e sem sugerir remoção fora de escopo.

## Estrutura Obrigatória de `docs/architecture.md`

1. `# Arquitetura Técnica — INAOMI`
2. `## Visão Geral do Projeto`
3. `## Inicialização e Fluxo de Rooms`
4. `## Subsistemas Próprios (Scripts GML)`
5. `## Hierarquia e Responsabilidades de Objetos`
6. `## Bibliotecas Externas e Recursos Legados`
7. `## Limitações e Pontos Não Confirmados`

## Regras de Rigor e Verificação

- **Somente fatos verificados na baseline:** não invente mecânicas, scripts, objetos ou fluxos não comprovados nos arquivos lidos.
- **Referências verificáveis:** cite caminhos reais relativos à raiz do repositório. Só cite intervalos de linha (`arquivo#L1-L20` ou `arquivo:1-20`) após conferir que existem no arquivo lido.
- **Links locais válidos:** todo link Markdown local deve apontar para um arquivo existente na baseline.
- **Entrega obrigatória:** confirme que `docs/architecture.md` foi efetivamente gravado via `write_file` antes de encerrar e apresente um resumo objetivo das fontes consultadas.
