# Matriz de Decisão e Análise de Sensibilidade (Fase 1.5D)

## 1. Requisitos Obrigatórios (Gates Eliminatórios para Execução de Agentes Reais)

Nenhuma pontuação alta em desempenho compensa falha em um requisito obrigatório:
- **G1:** Isolamento de `$HOME` real, credenciais privadas e repositório principal.
- **G2:** Bloqueio de acesso a serviços locais do host (`127.0.0.1`) mesmo com rede de saída habilitada para o fornecedor.
- **G3:** Limites efetivos de RAM, CPU e PIDs (cgroups v2) para proteger serviços vizinhos na VPS de 4 GB.
- **G4:** Operação rootless sem daemon rootful privilegiado obrigatório e sem exigir `/dev/kvm` na VPS.

## 2. Matriz Ponderada (Escala 0–10; intervalos onde há incerteza real)

Pesos base: **Segurança e isolamento (30%)**, **Compatibilidade com fornecedores e auth (20%)**, **Manutenção e complexidade operacional (15%)**, **Consumo de recursos e desempenho (15%)**, **Reprodutibilidade (10%)**, **Portabilidade e extensibilidade (10%)**.

| Solução (para Agentes Reais) | Seg./Isol. (30%) | Compat./Auth (20%) | Manut./Compl. (15%) | Recursos/Desemp. (15%) | Reprod. (10%) | Port./Ext. (10%) | Score Ponderado | Elegível p/ Agentes? |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **Podman Rootless (Arq. A + C)** | `8,0` | `7,0–8,0`* | `7,5` | `7,5` | `9,0` | `9,0` | **`7,93–8,13`** | **Candidato preferencial** *(compatibilidade com `agy` pendente)* |
| **Bubblewrap (config. testada c/ rede host)** | `4,5` *(falha G2/G3 na config. testada)* | `6,5–7,5` | `6,5` | `9,5` | `3,0` | `6,0` | `5,95–6,15` | **Inelegível na config. testada** *(combinações com systemd/cgroups/netns permanecem possíveis)* |
| **Bubblewrap + `systemd-run --user`** | `5,5` *(sem netns isolado)* | `6,5–7,5` | `5,5` | `9,0` | `3,0` | `5,5` | `5,98–6,18` | **Inelegível sem netns** *(expõe `127.0.0.1` sem namespace de rede dedicado)* |
| **Docker Rootless** | `7,5` *(estimado)* | `7,0–8,0` | `6,0` *(daemon)* | `6,0` *(estimado)* | `9,0` | `8,0` | `7,25–7,45` | **Não avaliado experimentalmente** *(indisponível no host; não demonstrado inferior ao Podman)* |
| **Podman + gVisor (`runsc`)** | `9,0` | `5,0–7,0` *(desconhecido)* | `5,0` | `5,0–6,5` | `9,0` | `7,5` | `6,85–7,48` | **Inconclusivo** *(não instalado; sobrecarga não medida)* |
| **Firecracker / microVMs** | `9,5` | `5,0–6,5` *(desconhecido)* | `3,0` | `4,5–6,0` | `7,5` | `4,0` *(KVM)* | `6,13–6,65` | **Inelegível na VPS** *(falha G4: requer KVM)* |
| **Broker ACP + Worker (Arq. B)** | `9,5` | `2,0–4,0` *(inconclusivo)* | `4,5` | `7,0–8,0` | `8,5` | `8,5` | `6,68–7,23` | **Inconclusivo** *(delegação integral via ACP não comprovada nem refutada)* |

*\*Intervalo em Compat./Auth do Podman Rootless reflete a verificação pendente de execução real do binário `agy` dentro de container Podman (interação com `--sandbox` interno e perfil dedicado).*

### Justificativa Resumida das Notas Principais
- **Podman Rootless:** Passou em 15/15 testes de segurança (incluindo bloqueio de `127.0.0.1` via `pasta` e limites reais de RAM/PIDs/CPU via cgroups v2); overhead de `~410 ms` desprezível em sessões de agentes; imagens OCI fixadas por digest habilitam Go/Python/Java/C++/Web; nativo em Fedora e Ubuntu 24.04 sem daemon central permanente.
- **Bubblewrap:** Excelente em desempenho (`5,36 ms`) e 11/11 checks com `--unshare-net` (vencedor absoluto para o **Validador Independente**), mas inelegível para agentes reais com rede porque expõe `127.0.0.1` do host e não aplica cgroups v2 nativamente.

## 3. Análise de Sensibilidade

Testando variações de pesos sobre o ponto médio das notas:

| Cenário de Pesos | Podman Rootless (A+C) | Bubblewrap + systemd | Docker Rootless | Firecracker | Vencedor Elegível |
| :--- | :---: | :---: | :---: | :---: | :--- |
| **Base (30/20/15/15/10/10)** | **8,03** | 6,08 *(ineleg.)* | 7,35 | 6,39 *(ineleg.)* | **Podman Rootless** |
| **Foco Segurança (45/15/10/10/10/10)** | **8,08** | 5,93 *(ineleg.)* | 7,45 | 7,03 *(ineleg.)* | **Podman Rootless** |
| **Foco Recursos/VPS (20/15/15/30/10/10)** | **7,95** | 6,65 *(ineleg.)* | 7,05 | 5,93 *(ineleg.)* | **Podman Rootless** |
| **Foco Simplicidade (20/20/30/15/5/10)** | **7,88** | 6,15 *(ineleg.)* | 7,00 | 5,65 *(ineleg.)* | **Podman Rootless** |

**Conclusão da sensibilidade:** A liderança do **Podman Rootless (Arquitetura A + C)** para execução de agentes reais é **robusta** sob todas as variações razoáveis de peso, e a superioridade do **Bubblewrap (`--unshare-net`)** para o **Validador Independente** permanece incontestável por velocidade (`~4 ms` vs `~410 ms`) e simplicidade offline.
