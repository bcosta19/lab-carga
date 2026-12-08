# Changelog

Mudanças notáveis do projeto. Formato baseado em [Keep a Changelog](https://keepachangelog.com/pt-BR/1.1.0/); versões seguem [SemVer](https://semver.org/lang/pt-BR/).

## [Não lançado]

## [0.8.0] - 2026-12-08

### Adicionado
- Publicação open source sob licença MIT (`LICENSE`) e política de relato responsável de vulnerabilidades (`SECURITY.md`).
- Exemplo genérico de preparação de projetos Laravel em `exemplos/portal-inscricoes/` com cenários k6 de login, CSRF e upload de PDF.

### Alterado
- Fixtures e casos de teste sanitizados para uso público, sem referências a ambientes internos.

## [0.7.1] - 2026-11-18

### Alterado
- A migração para outra máquina passa a ser feita por administradores. Clones e sessões não são transferidos: o destino clona os repositórios de novo e todos entram outra vez.
- O preparo de uma atualização baixa e confere o binário sem executá-lo; a versão é conferida ao aplicar. Para separar o acesso às releases do usado pelos relatos, defina `LAB_UPDATE_GITHUB_TOKEN` (leitura em Contents); sem ele, o painel segue usando a conexão dos Relatos.
- Regerar um relatório é `POST /api/execucoes/{id}/relatorio/regerar`, do responsável pelo teste ou de um administrador; o endereço com `?regerar=1` deixou de regerar.
- A partir da quinta senha errada para a mesma conta e IP, o login espera um intervalo crescente, de 1 segundo até 5 minutos; um login certo zera a contagem.

### Corrigido
- Erros do Git ao buscar branches ou clonar mostram o motivo (por exemplo, `Permission denied (publickey)`), não só o código de saída, e escondem o token de URLs HTTPS.
- O histórico e as referências de um projeto usam o vínculo do envio com o projeto: um projeto recriado com o mesmo identificador não herda execuções do anterior.
- Contas novas não reaproveitam o ID de uma conta excluída, e o monitoramento ao vivo de uma sessão encerrada é desconectado.
- A restauração de um backup confere o banco antes de substituí-lo e encerra as sessões que estavam nele.
- A análise de cenários k6 roda com limites de CPU e memória e o HTML de resultados abre isolado do painel.

## [0.7.0] - 2026-11-16

### Adicionado
- Diagnóstico automático por rodada: erros fatais e encerramentos de processos PHP, pilhas de requisições lentas, esperas/locks do banco, estado dos processos PHP demorados e contagem de logins por fluxo. O relatório, o HTML exportado e **Copiar diagnóstico para o agente** incluem as evidências e as limitações da coleta; erros fatais impedem a aprovação da capacidade mesmo com HTTP aparentemente saudável. Pilhas da aplicação exigem o `LabCargaServiceProvider` atualizado e `pcntl`; imagens próprias podem limitar a coleta.
- Opção **Como homolog (suposição)** e variantes de ambiente em `lab-carga/montagem.json`, registradas como hipóteses não verificadas. A seleção resolve as peças a partir do projeto, sem herdar ajustes de outra execução, para comparar otimizações em condições reproduzíveis.
- **Repetir até reproduzir**: até 10 tentativas sequenciais nas mesmas condições, com parada por tempo máximo, erro fatal, erro HTTP ou evidência de requisição/processo demorado. Cada tentativa registra seu resultado e o vínculo com a próxima, sem scripts externos.

### Alterado
- A página do teste abre com o veredito e os indicadores de cada cenário; a comparação com a referência, a exportação do relatório técnico e a identificação vêm depois. Na comparação com a referência e na página de comparação, melhoras e pioras aparecem em cor, e diferenças menores que a faixa de ruído contam como empate nas duas telas. Os cabeçalhos das tabelas de comparação mostram a branch e o commit de cada versão.

### Corrigido
- O relatório volta a destacar o veredito (ícone e metas separadas), os números grandes dos indicadores, as barras de CPU e memória do PHP (vermelhas perto do limite) e o filtro de endpoints. Os filtros, contadores e destaques do visualizador de log também voltaram. Esses estilos tinham se perdido desde a 0.2.0.

## [0.6.1] - 2026-11-15

### Corrigido
- No ambiente padrão, com mais de um nível e a restauração do banco ligada, os arquivos da aplicação em `storage/app` também voltam ao estado logo após o seeder antes de cada nível. Antes, só o banco era restaurado: documentos que a aplicação apagava num nível (por exemplo, ao aprovar um recurso) sumiam dos níveis seguintes, cujo banco ainda apontava para eles, e os downloads respondiam 404, o que inflava os erros de todo nível depois do primeiro. Os arquivos enviados num nível também deixam de se acumular nos próximos. Se a restauração dos arquivos falhar, a rodada é interrompida com um aviso no log.

## [0.6.0] - 2026-11-15

### Adicionado
- O relatório e o texto **Copiar diagnóstico para o agente** mostram, por rota do Laravel, o tempo de CPU por requisição, a CPU total e o tempo dentro do PHP, e ordenam as rotas pela CPU total. Sob saturação o tempo do k6 é quase todo espera em fila, e a CPU mostra qual rota realmente consome processamento. As colunas aparecem quando o projeto tem o `LabCargaServiceProvider` atualizado, que vem no prompt para agente de IA; versões anteriores do provider continuam funcionando, sem essas colunas.

### Alterado
- Nos perfis de carga constante (escada, misto e resistência), p50, p95, p99, máximo e req/s passam a ser medidos **em regime**: só contam as requisições que começaram depois da entrada gradual e antes do fim da duração. Antes, a rampa (todos os usuários entrando de uma vez) piorava os percentis, e o encerramento do k6, com as últimas iterações terminando num sistema ocioso, os melhorava. Erros, códigos HTTP, verificações e iterações continuam cobrindo a execução inteira, e o relatório informa quantas requisições entraram nos tempos. Os perfis pico e pessoas por minuto não mudam.

### Corrigido
- No ambiente padrão, os workers da fila e o agendador rodam como `www-data`, o mesmo usuário do PHP-FPM. Antes rodavam como root e, quando criavam primeiro uma pasta em `storage/app` (por exemplo, `private/pdfs`), a aplicação não conseguia gravar nela e as requisições respondiam 500.
- O `app.log` da execução mantém os erros, avisos, stack traces e a saída dos workers de toda a medição. Antes guardava só as últimas 300 linhas, quase todas de acesso do PHP-FPM, e a exceção das respostas 500 se perdia. O ambiente padrão deixou de registrar o acesso do PHP-FPM, e as linhas de acesso 2xx/3xx de imagens do projeto são omitidas do arquivo, com um aviso do total.
- O achado "Processos PHP-FPM esgotados" deixa de afirmar que a CPU tem folga quando a média ficou baixa, mas o pico chegou perto do limite (a média incluía os períodos ociosos da entrada e do encerramento).

## [0.5.1] - 2026-11-14

### Corrigido
- No ambiente padrão, os arquivos que o seeder grava em `storage/app` (documentos nos discos `local` e `public`) passam a existir para a aplicação, os workers e o nginx. Antes o seeder rodava num container à parte e todos os documentos semeados respondiam 404. Só `public/` era compartilhado.

## [0.5.0] - 2026-11-14

### Adicionado
- O relatório e o texto **Copiar diagnóstico para o agente** trazem o que um agente de IA precisa para investigar gargalos:
  - as consultas que mais somaram tempo, com os valores literais trocados por marcadores;
  - planos de execução (`EXPLAIN ANALYZE`) dos `SELECT` mais pesados, rodados depois de cada rodada com o banco ocioso e numa transação somente leitura;
  - consultas e memória por rota do Laravel, quando o projeto instala o `LabCargaServiceProvider`. O provider vem no prompt para agente de IA e não faz nada fora do laboratório;
  - a maior memória de uma requisição no PHP-FPM e a soma estimada dos processos.
- Campo **Pico real em produção** nas metas (`pico_producao` no `montagem.json`), mostrado no relatório e no diagnóstico para comparar a carga testada com a real. O campo não é avaliado.

## [0.4.2] - 2026-11-14

### Alterado
- Publicar uma release não dispara mais o deploy pelo runner: o laboratório é atualizado pelo painel, em **Servidor → Atualizar o laboratório**. O workflow `Deploy` continua disponível para execução manual.
- O prompt para agente de IA e a **Ajuda** explicam o custo de memória do k6 no tráfego misto: `setup()` enxuto, contas calculadas pelo índice, listas grandes em `SharedArray` e anexos pequenos.

### Corrigido
- Quando o k6 fica sem memória ou é encerrado de fora, a rodada falha na hora com a causa no log e no relatório (por exemplo, "o k6 ficou sem memória: atingiu o limite de 1,0 GB do gerador após 3,4s"), com orientação para reduzir os dados do `setup()` ou aumentar `k6_memoria`. Antes aparecia só "k6 terminou com código 137" e "EOF", e a etapa ficava marcada como concluída.
- Fluxos repetidos em `cenarios` (por exemplo, no `montagem.json`) rodam uma vez só. Antes, no tráfego misto, cada repetição rodava como mais um fluxo, com usuários e `setup()` próprios, fora da proporção dos pesos.
- No ambiente padrão, arquivos que o seeder grava em `public/` (por exemplo, `public/lab-carga/massa.json`) passam a ser servidos pelo nginx. Antes o seeder rodava num container à parte, o nginx respondia 404 e todos os `setup()` que liam o arquivo falhavam.

## [0.4.1] - 2026-11-13

### Alterado
- Textos do painel mais curtos: a explicação do fluxo pelo link do repositório aparece uma vez por tela, as ajudas dos campos da configuração do teste dizem só o efeito no resultado e os passos "Enviar o projeto, Configurar, Resultado" aparecem apenas em testes por .zip.

### Corrigido
- Relatos enviados depois de o laboratório ser reiniciado do zero ou migrado deixam de mostrar na issue a imagem de um relato antigo com o mesmo número.

## [0.4.0] - 2026-11-13

### Adicionado
- Opção **Bateria curta (diagnóstico rápido)** na configuração da carga: executa todos os cenários juntos em uma rodada de 30 s (perfil misto) para identificar queries lentas, N+1 e erros rapidamente.

### Alterado
- A **Ajuda** segue o fluxo real: colar o link, deixar um agente de IA preparar os fluxos com o prompt da página do projeto e acompanhar os testes automáticos. A sintaxe dos cenários, o `montagem.json` e a massa de dados viram referência para revisar o que o agente gerou.
- A lista de branches do projeto começa pela branch padrão, depois main/master e homolog, e segue das mais recentes para as mais antigas.
- Na página do teste em andamento, a saída ao vivo aparece logo abaixo da barra de progresso e cenários com vários níveis de carga ficam agrupados em menus recolhíveis.

### Corrigido
- Aumentado de 10 para 30 o limite de grupos de metas por tipo de acesso.
- Erros de validação e envio nos formulários do painel são exibidos diretamente junto ao campo ou bloco correspondente (abrindo seções recolhidas e rolando até o erro), em vez de apenas no topo da página.

## [0.3.0] - 2026-11-13

O dev cola o link do repositório e o laboratório faz o resto: acessa repositórios privados pela chave SSH do servidor, roda o primeiro teste e testa de novo a cada commit.

### Adicionado
- Filtro **Cancelados** na lista de testes.
- Modo `--demo` local e descartável, sem Docker, com projetos e resultados simulados, testes acelerados e roteiro curto para explorar os papéis da equipe. O README apresenta o produto em GIF e vídeo.
- Projetos privados pelo link do navegador: se o link HTTPS não abrir, o laboratório tenta o endereço SSH equivalente com a chave do servidor e o guarda no projeto. Links de páginas de branch ou arquivo do GitLab e do GitHub são reduzidos ao repositório.
- **Novo teste** começa pelo link do repositório: o projeto é criado com testes automáticos ligados, o primeiro commit da branch padrão com cenários já entra na fila e cada commit novo é testado de novo. O prompt para agente de IA aparece ao colar o link e na página do projeto, aberto quando a branch padrão ainda não tem cenários. O envio por .zip continua disponível como teste avulso.
- **Novidades** mostra o que já está na main e ainda não chegou ao laboratório (lido do GitHub, com a mesma conexão da atualização pelo painel) e as versões publicadas ainda não instaladas. A página ganhou busca por palavras, sem diferenciar acentos, e filtros por versão e por tipo de mudança.

### Corrigido
- Testes interrompidos pelo encerramento do painel ou pela importação de estado deixam de mostrar etapas em andamento e duração que continua aumentando. Falhas antes do início também registram o encerramento e notificam quem solicitou o teste.
- Relatórios de coletas incompletas preservados com sucesso deixam de mostrar falha na etapa de geração do relatório; o teste continua sinalizando a coleta incompleta.
- Desativar uma conta que aguardava aprovação remove a pendência de acesso.

## [0.2.1] - 2026-11-12

### Corrigido
- Trechos em negrito das notas de versão aparecem formatados em Novidades e em Servidor → Atualizar o laboratório, em vez de mostrar os asteriscos.

## [0.2.0] - 2026-11-12

Atualização do laboratório direto pelo painel, para máquinas cuja rede bloqueia o deploy pelo GitHub Actions.

### Adicionado
- **Atualização pelo painel** para instalações por binário, para redes que bloqueiam o GitHub Actions ou o ghcr.io: em **Servidor → Atualizar o laboratório**, mantenedores veem a última release publicada com as notas, preparam a versão (download do GitHub, checksum e teste do binário, sem tocar no que está rodando) e atualizam **agora** ou **quando o teste atual terminar**, vendo o teste em andamento, a fila e quem pediu cada teste. A atualização faz backup do banco, guarda o binário anterior e reinicia no mesmo processo; os testes na fila continuam depois do reinício. Se a versão nova não conseguir subir, o laboratório volta sozinho para a anterior (e restaura o backup quando o esquema do banco mudou) e avisa os mantenedores. O painel verifica novas releases a cada 30 minutos e avisa os mantenedores uma vez por versão. Em container, a tela explica que as versões chegam pela imagem.

## [0.1.0] - 2026-11-12

Primeira versão do laboratório de testes de carga para aplicações Laravel: preparação do projeto, execução isolada em Docker, monitoramento ao vivo e relatórios para investigar gargalos e comparar versões em condições equivalentes. Resultados descrevem o ambiente testado, não garantem capacidade em produção.

### Adicionado
- Contas locais com papéis `admin` e `dev`, sessões, configuração do primeiro administrador por token, troca de senha e chaves SSH. O botão **Solicitar acesso** cria um pedido que depende da liberação de um administrador.
- Marcador de **mantenedor**, independente do papel: recebe os relatos e configura a integração com o GitHub. O primeiro administrador já é mantenedor.
- Projetos por link HTTPS ou SSH, com exemplos de formatos aceitos, nome e branch padrão detectados do repositório e banco detectado do `.env.example`. Cada repositório tem um projeto único, com dono e membros; todos podem testar, mas só membros autorizados editam e veem os segredos do webhook.
- Seleção de branch numa lista com o estado dos scripts de carga. Branches sem cenários mostram os arquivos necessários, modelo para baixar e prompt para agente de código; tags, commits e envio por ZIP também são aceitos. Versões do mesmo commit são reaproveitadas.
- Prompt que investiga o projeto e entrevista o desenvolvedor antes de escrever os testes: fluxos críticos e prioridades, proporção de uso, demanda normal e de pico, volume de dados, integrações e metas. Cenários e pesos ficam em `lab-carga/montagem.json`.
- Escolha entre **Seguir a configuração do projeto** e **Personalizar**. A detecção prioriza Compose, depois Dockerfile e, por último, o ambiente padrão do laboratório. Cada peça personalizável tem explicação, impacto no teste e referência à documentação.
- Ambientes isolados com versões de PHP e banco, servidor web, Redis/Valkey, workers e agendador; limites de CPU e memória, processos PHP, ajustes do banco e do PHP. Migrations, massa de dados, aquecimento e restauração do banco entre rodadas.
- Perfis de carga **escada**, **misto** com pesos por fluxo, **pico** e **resistência**, com durações de até uma hora e estimativa do tempo total.
- Execução por **pessoas por minuto**, com chegadas contínuas e jornadas completas. Situações normal, abertura, sobrecarga com recuperação e uma hora seguida; o relatório registra pessoas sem atendimento e capacidade medida em pessoas/min.
- Metas de p95, erros, verificações, tempo máximo e grupos de requisições. Relatórios com tempos por rota, erros, recursos, consultas, filas, processos PHP e fases de recuperação.
- **Relatório técnico** com identificação de branch e commit, rotas afetadas e comparação com as metas; emissão em PDF pela impressão e diagnóstico pronto para copiar e colar num agente de código, com evidências e orientações de investigação.
- Histórico por versão, referências por projeto e condição de teste, comparação de até seis versões, faixa de ruído e repetição noutra branch mantendo as condições.
- Monitor ao vivo no painel e no terminal (`lab-carga top`), com CPU por grupo de núcleos, memória, disco, rede, containers, gerador k6 e fila. Acesso remoto ao monitor por SSH com as chaves cadastradas.
- Página **Servidor** com versão, fila, drenagem, pendências, disco do Docker, diagnóstico e backups manuais e automáticos com retenção configurável.
- **Exportação e importação do estado** para migrar entre máquinas, disponíveis aos mantenedores: pacote com banco, projetos e anexos, com envios e resultados opcionais. Validação antes da aplicação e preservação do estado anterior; alternativa por `lab-carga importar`.
- **Relatos e sugestões** com etiquetas, prints e fotos, inclusive colados da área de transferência. Envio automático como issues no GitHub com labels e templates; conexão pelo painel com GitHub App e renovação de token, ou token fornecido pelo ambiente do deploy.
- **Notificações** ao vivo: pedidos de acesso para administradores; relatos e falhas de envio para mantenedores; comentários e fechamento de issues para o autor; conclusão, falha e cancelamento de testes para quem iniciou.
- Interface com temas claros e escuros, ícones nas cores do tema, código com realce de sintaxe, atalhos de teclado, guia interativo de métricas e página de novidades organizada por versão e categoria.
- Persistência SQLite com `golang-migrate`, importação dos dados legados, backup consistente com verificação de integridade e comandos de administração de usuários, diagnóstico, drenagem e restauração.
- Descoberta por `lab-carga.local` na LAN, HTTPS opcional e endpoints de saúde e versão. A drenagem preserva os testes em andamento durante atualizações.
- CI, binários Linux amd64/arm64 e imagem Docker. Instalador do runner com dependências para Arch/Omarchy e distribuições reconhecidas pelo instalador do GitHub, incluindo Debian, com erros visíveis. A tag gera um rascunho; publicar a release dispara o deploy no runner self-hosted, com drenagem, backup e recuperação em caso de falha.

### Alterado
- A identificação de quem solicitou um teste vem da sessão; não há mais campo livre de solicitante nem senha compartilhada por HTTP Basic.
- Código organizado em `cmd/lab-carga` e `internal/`; frontend desenvolvido com bun. Binários registram versão, commit e data de compilação.

[Não lançado]: https://github.com/bcosta19/lab-carga/compare/v0.7.1...HEAD
[0.7.1]: https://github.com/bcosta19/lab-carga/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/bcosta19/lab-carga/compare/v0.6.1...v0.7.0
[0.6.1]: https://github.com/bcosta19/lab-carga/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/bcosta19/lab-carga/compare/v0.5.1...v0.6.0
[0.5.1]: https://github.com/bcosta19/lab-carga/compare/v0.5.0...v0.5.1
[0.5.0]: https://github.com/bcosta19/lab-carga/compare/v0.4.2...v0.5.0
[0.4.2]: https://github.com/bcosta19/lab-carga/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/bcosta19/lab-carga/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/bcosta19/lab-carga/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/bcosta19/lab-carga/compare/v0.2.1...v0.3.0
[0.2.1]: https://github.com/bcosta19/lab-carga/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/bcosta19/lab-carga/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/bcosta19/lab-carga/releases/tag/v0.1.0
