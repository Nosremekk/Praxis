# Prompt Autorizado — Primeira Contribuição Documental no INAOMI (`inaomi-doc-001`)

Você está executando uma tarefa supervisionada e exclusivamente documental no repositório **INAOMI** (projeto de jogo em GameMaker/GML).

## Objetivo

Criar exclusivamente o arquivo `docs/architecture.md`, redigido em **português brasileiro**, com linguagem técnica, natural e objetiva, descrevendo a arquitetura observável do jogo **INAOMI** a partir dos arquivos reais presentes na baseline do repositório.

## Escopo Autorizado (Estrito)

- **Único arquivo permitido:** `docs/architecture.md`
- **Proibido criar, editar ou remover** qualquer outro arquivo (`.gml`, `.yy`, `.yyp`, `.resource_order`, `.gitignore`, `.gitattributes`, shaders, sprites, sons, fontes, rooms, `datafiles/`, `options/`, `prefabs/`).
- **Não executar o jogo**, não compilar e não propor refatorações de código nesta tarefa.

## Inventário Determinístico da Baseline (Guia de Investigação)

Use o mapa abaixo para orientar sua leitura de forma seletiva e eficiente — **não** tente ler indiscriminadamente todos os 717 arquivos `.gml`, sprites, sons ou recursos binários:

- **Arquivo principal do projeto:** `Inaomi..yyp` (2.144 arquivos rastreados no total; `projeto_contexto_gml.txt` está fora da baseline).
- **Scripts próprios do INAOMI (`scripts/scr_*`, 21 subsistemas prioritários):**
  - Núcleo, estado e utilitários: `scr_state_machine`, `scr_var`, `scr_utilitarios`, `scr_config_sys`, `scr_save_game`, `scr_idiomas_jogo`, `scr_video_renderer`
  - Jogabilidade e combate: `scr_combate`, `scr_fisica`, `scr_player_stats`, `scr_inimigos`, `scr_efeitos`, `scr_bestiario`
  - Interface, mundo e narrativa: `scr_ui_hud`, `scr_menu`, `scr_inventario`, `scr_itens_db`, `scr_mapa`, `scr_cutscenes_acoes`, `scr_audio_sys`, `scr_input_sys`
- **Objetos principais (`objects/`, ~106 objetos):** priorize controladores globais (`obj_init`, `obj_sistema_jogo`, `obj_cam`, `obj_hud`, `obj_menu`, `obj_save`, `obj_transicao_mestre`, `obj_controla_luz`, `obj_controla_musica`, `obj_cutscene_mestre`, `obj_dialogo`, `obj_inventario`, `obj_loja`, `obj_fast_travel`), hierarquias base (`obj_player`, `obj_entidade`, `obj_entidade_npc`, `obj_inimigo_pai`, `obj_escudo_pai`, `obj_quebravel_pai`) e encontros/chefes (`obj_primeiro_boss`, `obj_segundo_boss`).
- **Salas (`rooms/`, 117 arquivos):** fluxo inicial (`rm_init`, `rm_logo`, `rm_frase_inicio`, `rm_menu`, `rm_autosave`) e regiões/fases observáveis (praia, barravento, forte, ruínas, arena/demo).
- **Bibliotecas externas integradas (não confundir com código próprio):**
  - **Bulb** (iluminação 2D e shaders `__shdBulb*`, licença em `datafiles/bulb_license.txt`)
  - **Input** (gerenciamento de controles/bindings `__Input*` e `objects/__InputUpdateController`, licença em `datafiles/input_license.txt`, `datafiles/gamecontrollerdb.txt`)
  - **Scribble** (renderização de texto, licença em `datafiles/scribble_license.txt`)
  - Prefab `prefabs/io.gamemaker.sdfshaders-1.0.0/io.gamemaker.sdfshaders-1.0.0.yyp`
- **Arquivos legados/antigos rastreados (não confundir com recursos ativos):** existem 20 arquivos `*.old.png` e `*.old.yy` dentro de `fonts/` (`fnt_acessibilidade`, `fnt_dialogo`, `fnt_inventario`, `fnt_pixel`, `fnt_resolucao`, `fnt_versao`). Registre sua existência como artefatos antigos sem tratá-los como fontes ativas e sem sugerir remoção fora de escopo.

## Estrutura Obrigatória de `docs/architecture.md`

1. `# Arquitetura Técnica — INAOMI`
2. `## Visão Geral do Projeto`: estrutura do projeto GameMaker (`Inaomi..yyp`), organização dos diretórios e separação entre código próprio do INAOMI, bibliotecas externas e artefatos antigos.
3. `## Inicialização e Fluxo de Rooms`: sequência de boot (`rm_init`, `obj_init`, `obj_sistema_jogo`), telas iniciais (`rm_logo`, `rm_menu`), transições entre rooms e organização macro das áreas do jogo.
4. `## Subsistemas Próprios (Scripts GML)`: responsabilidades, entradas/saídas e integrações dos principais subsistemas `scr_*` efetivamente usados pelo jogo (máquina de estados, combate, física, atributos do jogador, inimigos, inventário/itens, save/configuração, mapa, HUD/menu, áudio, input, cutscenes e idiomas).
5. `## Hierarquia e Responsabilidades de Objetos`: arquitetura de objetos de controle, jogador, entidades/NPCs, hierarquia de inimigos e chefes, câmera, iluminação, diálogos e persistência.
6. `## Bibliotecas Externas e Recursos Legados`: delimitação clara do papel de **Bulb**, **Input**, **Scribble** e do prefab `io.gamemaker.sdfshaders-1.0.0`, além da nota sobre arquivos antigos (`fonts/*/*.old.{png,yy}`).
7. `## Limitações e Pontos Não Confirmados`: registre explicitamente tudo o que não pôde ser confirmado apenas por leitura estática (comportamento em runtime no GameMaker, ordem dinâmica de instâncias em rooms não inspecionadas integralmente, sistemas parciais ou não verificados).

## Regras de Rigor e Verificação

- **Somente fatos verificados na baseline:** não invente mecânicas, scripts, objetos ou fluxos que não estejam comprovados nos arquivos lidos.
- **Referências verificáveis:** cite caminhos reais relativos à raiz do repositório (ex.: `Inaomi..yyp`, `scripts/scr_combate/scr_combate.gml`, `objects/obj_player/Create_0.gml`). Só cite intervalos de linha (`arquivo#L1-L20` ou `arquivo:1-20`) após conferir que existem no arquivo.
- **Links locais válidos:** todo link Markdown local deve apontar para um arquivo existente na baseline do repositório.
- **Sem escopo extra:** não sugira refatorações nem altere nenhum arquivo fora de `docs/architecture.md`.
- Ao concluir, apresente um resumo objetivo do documento criado e das principais fontes consultadas.
