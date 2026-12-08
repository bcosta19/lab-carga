# Lab de carga

O Lab de carga é um laboratório de testes de carga para aplicações Laravel. Uma
máquina da equipe constrói ambientes isolados com Docker, executa cenários k6
e reúne os resultados em um painel web. Use-o na rede interna para entender
até onde a aplicação atende às metas e comparar versões em condições equivalentes.

[![Demonstração do lab-carga: preparação, execução simulada, comparação e papéis da equipe](docs/imagens/demo.gif)](docs/imagens/demo.mp4)

Prévia acelerada em GIF. [Vídeo completo em 1080p · 1 min 12 s](docs/imagens/demo.mp4) · [Experimentar sem Docker](#demonstração-sem-docker)

## Demonstração sem Docker

```bash
./lab-carga --demo
# Equivalente: ./lab-carga painel --demo
```

Abra <http://127.0.0.1:8090>. O modo demo cria um laboratório temporário com uma
loja Laravel fictícia, duas versões comparáveis e resultados simulados. A barra
**Demonstração** permite alternar entre dona do projeto, membro, desenvolvedora
visitante, administrador e mantenedora, mantendo as permissões reais de cada
perfil. **Roteiro · ~90 s** conduz uma apresentação curta:

1. **Ana, dona:** projeto, membros, cenários, peças do ambiente e metas.
2. **Bruno, membro:** iniciar um teste e acompanhar etapas e monitor ao vivo; a
   simulação termina em poucos segundos, sem executar a carga configurada.
3. **Carla, visitante:** consultar o relatório, comparar as duas versões e baixar
   o HTML para compartilhar as evidências.
4. **Diego, administrador:** revisar e liberar o pedido de acesso de exemplo.
5. **Elisa, mantenedora:** acompanhar relatos e conhecer a atualização.

Nada é lido de `LAB_RAIZ`, `lab.json` ou dos dados da instalação. O diretório
temporário é removido ao encerrar normalmente; uma nova partida reinicia os
exemplos. A sessão demo usa um cookie separado do painel real. O servidor aceita
apenas loopback (`--endereco 127.0.0.1:8091` muda a porta), sem mDNS nem SSH.
Docker, k6, Git e integrações com GitHub não são executados. Novos repositórios,
ZIPs, importações e atualizações ficam desativados; use o projeto preparado.
**Os números são fictícios: não medem a máquina nem a capacidade de produção.**

## Como o dev usa

1. Em **Novo teste** (ou **Projetos**), cole o link do repositório Git como
   aparece no navegador (`https://gitlab.exemplo.gov.br/grupo/app`,
   `https://github.com/equipe/app`, `git@github.com:equipe/app.git` ou
   `ssh://git@host/equipe/app.git`) e pronto. O nome vem do repositório, a
   branch padrão do HEAD remoto e o banco do `DB_CONNECTION` do `.env.example`
   (MySQL quando não houver). O projeto nasce com o teste automático ligado: o
   primeiro commit da branch padrão que tiver cenários entra na fila com o
   ambiente detectado (ou o `lab-carga/montagem.json`), e cada commit novo é
   testado de novo. Tudo pode ser ajustado nas configurações do projeto, onde
   também ficam as branches acompanhadas e a frequência de busca. Cada
   repositório tem um único projeto: as formas HTTPS e SSH do mesmo endereço
   levam ao projeto existente, com o botão **Participar deste projeto**. O
   laboratório mantém um clone em `dados/projetos/<id>/repo`, busca
   atualizações e aceita webhooks de push.
2. No repositório, prepare cenários k6 em `lab-carga/<fluxo>.js` e, quando
   necessário, `lab-carga/montagem.json` e o seeder
   `database/seeders/LabCargaSeeder.php`. O prompt para agente de IA aparece ao
   colar o link e na página do projeto (aberto enquanto a branch padrão não
   tiver cenários); a página **Ajuda** e o [modelo para download](/modelo.zip)
   explicam a convenção. A alternativa ao Git é o teste avulso por `.zip`, em
   "Prefere enviar um .zip?" na tela **Novo teste**, com cenários no projeto ou
   em um arquivo separado.
3. Para testar outra versão, abra o projeto e escolha a branch na lista
   suspensa, que mostra o estado de cada uma (pronta, sem testes, não
   verificada); tags e commits ficam em "Outra referência". A verificação lista
   os fluxos encontrados e leva a **Configurar teste**; um commit já enviado é
   reaproveitado. A execução registra a ref e o commit escolhidos.

Depois de escolher a versão:

1. **Configurar:** o painel mostra o que encontrou no projeto (Laravel, PHP, seeders, cenários, Dockerfile, `compose.yaml` e os papéis de cada serviço) e pede:
   - cenários;
   - perfil de carga (veja abaixo);
   - níveis de carga: usuários simultâneos de cada rodada (atalhos de leve até "Muito pesada: 50, 100, 200, 400, 800") ou, no perfil "Pessoas por minuto", quantas pessoas chegam por minuto;
   - duração (de 30 s a 60 min);
   - seeder.

   O **perfil de carga** define como os níveis viram rodadas:

   | Perfil | Como roda | Quando usar |
   |---|---|---|
   | **Escada** (padrão) | cada cenário sozinho, um nível por rodada | achar a capacidade de cada fluxo e comparar versões |
   | **Misto** (tráfego real) | todos os cenários ao mesmo tempo, num único k6 por nível; os usuários do nível são divididos pelos pesos de cada cenário (padrão: iguais, ao menos 1 por cenário). O relatório mostra uma linha `misto` por nível, com os endpoints de todos os fluxos | ver os fluxos disputando CPU, banco e cache, como em produção |
   | **Pessoas por minuto** (chegadas) | modelo aberto: o nível é o ritmo de chegada; cada pessoa faz a jornada inteira do cenário (uma iteração) e novas pessoas continuam chegando mesmo que o sistema fique lento. Todos os cenários juntos, com o ritmo dividido pelos pesos (ao menos 1 por minuto em cada). O relatório mostra uma linha `chegadas` por nível (arquivos `chegadas-<n>pm*`) | dimensionar a produção a partir da procura (ex.: 44 mil pessoas na pior hora ≈ 733 por minuto) |
   | **Pico** | cada cenário sozinho; a rodada fica em 20% do nível por um terço do tempo, salta para o nível em 10 s, segura um terço e volta para 20% | ver se a aplicação aguenta um surto e se recupera |
   | **Resistência** | um único nível por 15 a 60 minutos | achar vazamento de memória, filas que crescem e lentidão que aparece com o tempo |

   No perfil **Pessoas por minuto**, a **situação** define como o ritmo se comporta em cada rodada:

   | Situação | Como roda |
   |---|---|
   | **Normal** | entrada gradual e o ritmo do nível pela rodada toda |
   | **Abertura** | 20% do ritmo por um terço da rodada e salto para o nível em 10 s, como na abertura de inscrições |
   | **Sobrecarga (2×)** | um terço no nível, um terço com o dobro e um terço de volta ao nível. Cada fase é um `scenario` do k6 com `startTime` e a tag `fase` (`antes`, `sobrecarga`, `recuperacao`), medida à parte. O nível passa se a fase antes ficou nas metas e a de depois voltou ao normal: p95 até 1,5× o de antes (ou dentro da meta), erros não acima dos de antes (ou da meta) e ninguém sem atendimento |
   | **Uma hora seguida** | um único nível por 60 minutos |

   Cada fluxo usa o executor `ramping-arrival-rate` do k6 (`timeUnit: '1m'`). Uma pessoa ocupa um usuário virtual durante a jornada: o laboratório reserva usuários para jornadas de 30 s no ritmo de pico do fluxo e cria mais, se preciso, até cobrir jornadas de 5 minutos (no máximo 1.000 por fluxo). Quem chega sem usuário livre vira **pessoa sem atendimento** (`dropped_iterations`): qualquer uma reprova o nível. O resultado principal é a **capacidade: N pessoas/min atendidas com tempo bom**, o maior nível (seguindo a ordem, sem pular reprovados) que cumpre todas as metas sem ninguém sem atendimento.

   A estimativa de tempo acompanha o perfil (no misto e em pessoas por minuto, uma rodada por nível) e o painel avisa quando o teste passa de uma hora. No `lab-carga/montagem.json`, as chaves são `"perfil": "misto"` (ou `escada`, `pico`, `resistencia`, `chegadas`), `"situacao": "abertura"` (com `chegadas`) e `"pesos": {"navegar": 8, "comprar": 1}`.

   As **metas** definem o "tempo bom": p95 geral, erros, verificações, `max_ms` (nenhum acesso acima disso; vazio ou 0 desliga) e **metas por tipo de acesso** (`grupos`): cada grupo vale para as requisições cujo nome (método e caminho, como na tabela de endpoints) começa com o prefixo, com p95 calculado sobre todas as requisições do grupo; a meta geral passa a valer só para as demais. No `lab-carga/montagem.json`:

   ```json
   "metas": {
     "p95_ms": 2000, "max_ms": 10000, "erros_pct": 0,
     "grupos": [{ "nome": "Etapas do formulário", "prefixo": "POST /inscricao", "p95_ms": 3000 }]
   }
   ```

   Para as **peças do ambiente**:
   - **Seguir a configuração do projeto (recomendado):** usa o que o laboratório detectou na branch (o compose, se foi entendido; senão, o Dockerfile; senão, o ambiente padrão de Laravel) mais o `lab-carga/montagem.json`. O painel mostra um resumo do que será usado e de onde veio cada peça, sem campos para preencher;
   - **Personalizar:** abre todas as peças (veja abaixo). Cada campo explica o que é, como afeta o resultado e traz um link para a documentação oficial. Voltar para "Seguir" desfaz as mudanças.
   - **Como homolog (suposição):** disponível quando há Dockerfile ou compose utilizável. Usa a imagem/compose do projeto, 0,5 CPU e 500M para a aplicação, processos PHP e KeepAlive no padrão da imagem e sem desativar JIT pelo laboratório. É uma hipótese reproduzível, **não uma detecção da infraestrutura de homologação**; não acrescenta proxies externos nem substitui os ajustes explícitos do projeto. O painel registra a hipótese no teste;
   - **Variantes do projeto:** conjuntos nomeados em `montagem.json`, com descrição e peças específicas. Ao selecionar uma variante, todas as peças partem da configuração do projeto, não da última execução; carga, metas e variáveis extras continuam sendo as escolhidas no formulário.

   Também dá para ajustar metas (veja acima) e variáveis de ambiente.
2. **Rodar:** a execução entra na fila (uma por vez) e a página acompanha ao vivo, sem recarregar: progresso etapa por etapa e o log do teste chegando linha a linha (SSE), com filtros de avisos e erros, busca, etapas recolhíveis e a saída do Docker escondida por padrão.
3. **Relatório:**
   - veredito ("Atende às metas até N usuários simultâneos");
   - pontos de atenção com sugestão do que fazer;
   - gráficos de tempo e vazão por número de usuários;
   - tabelas por rodada e por endpoint, as queries mais pesadas e o uso de CPU e memória de cada serviço.

   Pode ser baixado como um HTML autocontido. Compare de duas a seis versões, com a primeira como referência: a comparação aponta mudanças nas peças e distingue diferenças dentro da faixa de ruído.

Na aba **Histórico** do projeto, escolha uma condição de teste para acompanhar
capacidade e p95 ao longo das versões, marcar uma execução como referência e
comparar resultados. A condição identifica os parâmetros normalizados, o runtime,
a imagem do k6 e a máquina; as metas não fazem parte dela. No resultado concluído,
**Testar outra branch nas mesmas condições** reaproveita a configuração, ajustando
cenários e seeder ao envio da branch escolhida.

Para regerar um relatório concluído a partir dos arquivos brutos, o responsável
pelo teste ou um administrador pode chamar `POST /api/execucoes/{id}/relatorio/regerar`.

Ative **Repetir até reproduzir** para executar uma tentativa por vez, até o limite escolhido (máximo 10), interrompendo quando houver acesso acima do tempo informado, erro fatal/encerramento de processo PHP, erro HTTP ou evidência de requisição/processo demorado. Qualquer condição marcada basta; o tempo máximo considera a rodada inteira, inclusive rampa e encerramento. Cada tentativa fica no histórico, com o motivo da parada e o link para a próxima. Falha, cancelamento ou encerramento do laboratório interrompem a série; ela não é retomada automaticamente.

## Peças do ambiente

Como num carro, o ambiente é montado com peças independentes:

| Peça | O que dá para trocar |
|---|---|
| **Carroceria** (como a aplicação sobe) | **padrão**: nginx com HTTPS + PHP-FPM de produção construídos pelo laboratório; **Dockerfile do projeto**: a imagem do projeto, sozinha; **compose do projeto**: os serviços do `compose.yaml`/`docker-compose.yml`, como o dev roda |
| **Banco** | MySQL 8.4/8.0, MariaDB 11.8/11.4/10.11/10.6, PostgreSQL 18/17/16/15/14 ou outra imagem compatível (PostGIS, pgvector...); CPU, memória e parâmetros do servidor (`work_mem=8MB`, `innodb_flush_log_at_trx_commit=2`...); JIT do PostgreSQL |
| **PHP** | versão e base da imagem (padrão: Debian/glibc, recomendado para produção; ou Alpine/musl, menor), CPU, memória, diretivas do `php.ini` (montadas em `conf.d/zzz-lab-pecas.ini`) e **processos PHP**: `pm.max_children` do PHP-FPM no ambiente padrão; `MaxRequestWorkers` do Apache quando a imagem do projeto é `php:*-apache` (montado em `conf-enabled/zzz-lab-pecas.conf`), com opção de desligar o `KeepAlive`, como atrás de um proxy reverso |
| **Servidor web** | CPU e memória do nginx (padrão) ou do serviço de entrada (compose) |
| **Redis** | ligado/desligado, Redis 7/8, Valkey 8 ou outra imagem; CPU e memória |
| **Filas** | workers (`filas CPU memória`) e agendador |

O laboratório **detecta** Dockerfile e compose e segue o projeto: com um compose legível, usa o compose, com a entrada e o serviço do artisan já escolhidos; sem compose (ou com um compose ilegível), usa a imagem do Dockerfile, na porta do `EXPOSE`; sem nenhum dos dois, o ambiente padrão. Os testes automáticos de projetos sem montagem salva seguem a mesma ordem. A detecção pode ser substituída de dois jeitos:

- **no painel**, a cada teste, em **Personalizar**. Num projeto de repositório, a opção "Salvar como montagem do projeto" guarda as peças para os próximos testes, inclusive os automáticos;
- **no repositório**, com `lab-carga/montagem.json`, versionado junto do código. As chaves são as mesmas do `execucao.json`, e o que não aparece fica com o detectado:

```json
{
  "ambiente": "compose",
  "compose_entrada": "nginx",
  "compose_artisan": "app",
  "porta_app": 80,
  "banco": "pgsql",
  "banco_imagem": "postgis/postgis:17-3.5",
  "banco_ajustes": ["work_mem=8MB", "random_page_cost=1.1"],
  "cpu_app": "2", "mem_app": "2g",
  "php_ini": ["memory_limit=512M"],
  "redis": true, "redis_imagem": "valkey/valkey:8-alpine",
  "niveis": [10, 50, 100], "duracao": "2m",
  "variaveis": {"RECAPTCHA_ENABLED": "false"}
}
```

Para registrar uma hipótese própria, acrescente `variantes` ao mesmo arquivo:

```json
"variantes": {
  "homolog": {
    "descricao": "Suposição da equipe: imagem do projeto com 0,5 CPU e 500M; proxy externo não reproduzido",
    "ambiente": "compose",
    "compose_entrada": "app",
    "compose_artisan": "app",
    "cpu_app": "0.5",
    "mem_app": "500m",
    "sem_keepalive": false,
    "sem_jit": false
  }
}
```

Use os nomes reais dos serviços do projeto. Variantes aceitam apenas peças do ambiente, não cenários, carga, metas ou variáveis extras. A variante reservada `homolog-suposicao` pode ser definida no arquivo para substituir a hipótese oferecida pelo laboratório. Nenhuma variante comprova capacidade em produção: compare versões com o mesmo ambiente, massa, cenários, carga e estado de aquecimento.

### Compose do projeto

O laboratório lê o compose com o próprio `docker compose config`, o que resolve `extends`, anchors, `env_file` e interpolação. Como o `.env` do dev não vem no envio, ele gera um `.env` com as variáveis da aplicação. As variáveis que só existem no servidor de deploy e são usadas em `container_name`/`hostname` (ex.: `${SERVICO}`) recebem um valor neutro.

Cada serviço ganha um papel: **entrada** (recebe as requisições), **artisan** (migrations e seeder), **banco**, **Redis**, **worker** (`queue:work`, `horizon`) e **agendador** (`schedule:work`). Os demais são auxiliares. A partir daí:

- o banco e o Redis do compose são trocados pelas peças escolhidas, com o mesmo nome de serviço. Os scripts em `/docker-entrypoint-initdb.d` continuam valendo. Sem banco no compose, o laboratório adiciona o serviço `db`;
- os serviços da aplicação recebem as variáveis do laboratório (`DB_*`, `REDIS_*`, `APP_KEY`...) e esperam o banco ficar saudável;
- cada serviço recebe CPU e memória: artisan com as do PHP, entrada com as do servidor web, workers com os limites do próprio compose. Todos ficam presos aos núcleos do ambiente;
- saem `container_name`, portas do host (só a entrada fica em `127.0.0.1`), `logging` e os nomes fixos de volumes e redes. O `down -v` do final apaga tudo.

O compose de desenvolvimento (Sail, código montado com `.:/var/www/html`) é sinalizado: ele não mede produção.

## O que o laboratório faz em cada teste

1. **Constrói as imagens** com o Dockerfile padrão (`runtime/laravel/Dockerfile`):
   - PHP-FPM de produção, sem dependências de dev, com OPcache e `config/route/view:cache`;
   - nginx com os assets do `npm run build`;
   - uma imagem de seed com as dependências de dev, porque as factories usam o Faker.

   As imagens ficam em cache pelo hash do zip (ou do commit) mais a versão do PHP. Com o Dockerfile do projeto, o laboratório constrói a imagem dele; com o compose do projeto, roda o `docker compose build` dos serviços.
2. **Sobe o ambiente** (`compose.json` em `dados/trabalho/<id>`):
   - as peças escolhidas: banco, PHP-FPM e nginx (ou os serviços do projeto), mais Redis, workers e agendador se marcados;
   - cada serviço com os limites de CPU e memória escolhidos, presos aos núcleos do ambiente.
3. **Prepara os dados:** `migrate --force`, depois o seeder e o `optimize`. No PostgreSQL, executa `ANALYZE` para atualizar as estatísticas do planner após a carga dos dados, mesmo quando a restauração está desativada; se falhar, a execução é interrompida. Em seguida, se a restauração estiver ativada, guarda uma cópia do banco (`mysqldump` ou `CREATE DATABASE ... TEMPLATE`, já com as estatísticas atualizadas) para restaurá-la antes de cada rodada. Assim, cada rodada não precisa esperar pelo autovacuum para obter um plano representativo da massa.
4. **Roda o k6** em núcleos separados. O cenário do dev descreve só o fluxo de um usuário; o laboratório envolve o script e define a carga (usuários, duração e perfil). No perfil misto, o script gerado importa cada cenário e cria um `scenario` do k6 por fluxo, cada um com seus usuários e a função `default` dele; o `setup`/`teardown` de cada cenário roda com os próprios dados.
5. **Coleta durante cada rodada:**
   - cada requisição (`--out json.gz`), de onde saem p50/p95/p99, erros e códigos HTTP por endpoint. Nos perfis de carga constante (escada, misto e resistência), tempos e req/s contam só as requisições que começaram depois da entrada gradual e antes do fim da duração (**em regime**), sem a rampa e sem o encerramento do k6; erros, códigos, verificações e iterações cobrem a execução inteira;
   - CPU e memória de cada container;
   - processos PHP-FPM ocupados, fila e memória da última requisição de cada processo;
   - queries do banco (slow log do MySQL ou `pg_stat_statements`); no PostgreSQL, o log do servidor guarda as consultas lentas (≥ 100 ms) e uma amostra das demais, com os parâmetros;
   - consultas, memória, tempo de CPU e tempo dentro do PHP por rota do Laravel (as rotas vêm ordenadas pela CPU total), quando o projeto tem o `LabCargaServiceProvider` (`runtime/k6/LabCargaServiceProvider.php`, incluído no prompt para agente de IA). Ele só age com `LAB_CARGA=sim` e enquanto o laboratório mantém `/tmp/lab-carga-rotas.jsonl` no container da aplicação, ou seja, durante a medição.
   - log do PHP e dos workers por rodada, incluindo erros fatais e processos encerrados; essas falhas impedem a aprovação da capacidade, mesmo se as requisições HTTP coletadas tiverem passado;
   - pilhas de requisições lentas: slowlog no PHP-FPM padrão (com `SYS_PTRACE` apenas nesse container isolado) e vigia no provider atualizado, quando a imagem disponibiliza `pcntl` e atende pelo FPM/Apache/CGI. O limite é `max_ms`, arredondado para segundos e limitado a 3–30 s (10 s sem meta). O vigia usa `SIGALRM`; aplicações que já usam esse sinal exigem avaliação de compatibilidade. Servidores concorrentes como Octane não usam o vigia;
   - a cada 5 s, sessões do banco esperando locks, consultas acima de 5 s e, no PostgreSQL, transações abertas e paradas acima de 3 s; logs de espera/deadlock no PostgreSQL;
   - quando o status do FPM encontra uma requisição acima do limite, estado, canal de espera, syscall e CPU do processo em `/proc`, se as permissões permitirem;
   - logins, logouts e iterações por fluxo, inferidos dos nomes das requisições k6. Esses contadores ajudam a conferir a premissa de reaproveitamento, mas não provam que uma sessão permaneceu válida.

   A coleta diagnóstica fica sempre ligada. O relatório e **Copiar diagnóstico para o agente** mostram as evidências e a cobertura de cada fonte (`coletado`, `indisponível` ou `falha`), sem confundir ausência de dados com ausência de falhas. Os arquivos `<rodada>-coleta.json`, `-app.log`, `-php.json`, `-banco-esperas.tsv`, `-banco-log.txt` e `-php-presos.tsv` ficam junto dos resultados. O texto do log tem limite de tamanho; o resumo PHP processa o fluxo inteiro, inclusive erros no trecho omitido. Imagens próprias podem não expor FPM ou permitir `/proc`; o provider precisa ser atualizado no projeto para fornecer o vigia. Amostragem pode perder eventos; uma pilha repetida indica possível recursão, não prova recursão infinita. Logs e caminhos podem conter dados sensíveis: revise antes de compartilhar.

   Depois da rodada, o laboratório roda `EXPLAIN ANALYZE` (MariaDB: `ANALYZE FORMAT=JSON`) nos até 5 padrões `SELECT` que mais somaram tempo, com uma execução real registrada pelo banco, numa transação somente leitura e com limite de 30 s. O plano sai com o banco ocioso: se for rápido e a requisição foi lenta sob carga, o tempo veio da fila.
6. **Avalia e derruba:** compara com as metas, gera `relatorio.json` e derruba tudo (containers, rede, volumes), inclusive em caso de falha ou cancelamento.

## Metas padrão

| Métrica | Dentro da meta | Atenção | Abaixo da meta |
|---|---|---|---|
| p95 do tempo de resposta | ≤ 500 ms | até 2× a meta | acima de 2× |
| Erros (4xx/5xx/sem resposta) | ≤ 1% | até 5% | acima de 5% |
| Verificações (`check`) | ≥ 99% | até 5 pontos abaixo | mais de 5 pontos abaixo |

O dev pode mudar as metas em cada teste. Além delas, o relatório aponta:
- CPU ou memória perto do limite;
- container morto por falta de memória;
- PHP-FPM sem processos livres;
- consultas lentas (média ≥ 100 ms);
- consultas que leem ≥ 10 mil linhas (índice faltando);
- muitas queries por requisição (N+1);
- vazão que parou de crescer;
- o próprio gerador de carga sobrecarregado.

## Instalação e primeiro acesso

Recomendamos a imagem Docker publicada no ghcr.io. A máquina precisa de Linux,
Docker 24+ com BuildKit e compose 2.24+, Git para projetos de repositório e
acesso de saída para imagens e dependências. O painel precisa acessar o socket
Docker; esse acesso equivale a privilégios de root na máquina. Consulte
[deploy](docs/deploy.md) para instalação, configuração, atualização e rollback.

Também é possível instalar o binário da release como serviço de usuário
(`scripts/instalar.sh`, descrito no guia de deploy), ou compilar localmente:

```bash
./construir.sh
./lab-carga painel -endereco :8090
```

Docker continua necessário para executar os testes, mesmo com o painel em binário.

Com o painel em binário, mantenedores atualizam o laboratório pela página
**Servidor → Atualizar o laboratório** assim que uma release é publicada: o painel
baixa e confere o binário, faz backup, espera o teste atual terminar se preferir,
reinicia e volta sozinho para a versão anterior se a nova não subir. É a saída para
redes que bloqueiam o GitHub Actions ou o ghcr.io; veja
[a atualização pelo painel](docs/deploy.md#atualizar-pelo-painel).

No primeiro início, sem usuários cadastrados, o painel imprime no log um
endereço `/configurar?token=...` de uso único. Abra-o para criar o primeiro
administrador; mantenha o token privado. Como alternativa, na raiz do
laboratório, execute `./lab-carga usuario criar --login admin --nome Administrador --admin`
e informe a senha. Veja também [deploy](docs/deploy.md) para o primeiro acesso
em instalações com Docker ou systemd.

Cada pessoa usa seu próprio login. Administradores gerenciam usuários e
permissões; desenvolvedores podem criar projetos e executar testes. Quem cria um
projeto é o dono; outras pessoas entram como membros (**Participar deste
projeto**) ou são adicionadas pelo dono pelo login. Qualquer pessoa vê e testa
qualquer projeto; só membros, o dono e administradores alteram as configurações
e veem a URL do webhook, e só o dono ou um administrador remove o projeto.
Projetos criados antes dos donos continuam compartilhados. A página
**Minha conta** permite trocar a senha e cadastrar chaves SSH públicas.
O painel usa autenticação local por sessão; `LAB_SENHA` e Basic Auth foram removidos.
Mantenha o serviço restrito à rede interna: HTTP não cifra senhas nem sessões.

O executável embute o painel e os arquivos do ambiente padrão e do k6.

### Painel (Go + Vue)

O backend é Go: fila, execuções, relatórios e uma API JSON em `/api/...`, com o acompanhamento ao vivo por SSE (`/api/execucoes/<id>/eventos`). O painel é uma SPA em Vue 3 + TypeScript, em `web/`. O `bun run build` gera `web/dist/painel` (o app) e `web/dist/relatorio` (o relatório avulso), que o Go embute no binário. O relatório baixado é o mesmo componente Vue do painel, num único HTML com os dados dentro, e abre sem o laboratório.

O painel oferece busca e filtros na lista de testes, comparação de resultados e um resumo da configuração antes de enfileirar. Nos relatórios, há abas por cenário, ordenação de endpoints e gráficos com seleção de séries. A página `/metricas` explica os 24 indicadores e parâmetros: o que medem, como interpretar e o que investigar. Os botões `?` mostram a explicação rápida junto aos números. O HTML baixado mantém todos os cenários e as explicações, sem depender do servidor.

O **Monitor** (`/monitor`, atalho `m`) acompanha CPU por grupo e núcleo,
memória, disco, rede, containers, fila e métricas do k6 em tempo real. A execução
atual e a fila mostram a branch e o commit de cada teste de repositório. As teclas
1–6 mostram ou escondem os quadros; a escolha fica salva no navegador. Os gráficos
aproveitam o histórico recente e se ajustam à largura disponível; os de rede
mostram a escala máxima da janela. A conexão ao vivo é retomada automaticamente.
O acesso ao monitor ao vivo exige uma sessão autenticada.

O mesmo monitor está disponível no terminal com `lab-carga top`: ele conecta
ao painel local pela credencial interna em `dados/interno.json`. Para acessar
outro painel, use `lab-carga top --endereco http://servidor:8090` e informe
login e senha; a senha não é exibida. As teclas 1–6 alternam os quadros, `j` e
`k` rolam a tela, `t` troca a paleta e `q` fecha o monitor.
Em terminais de pelo menos 100 colunas, os quadros ocupam uma grade; em telas
menores, ficam empilhados. Os gráficos braille mostram o histórico da CPU e da
rede, e o último backup vem da saúde do painel.

Para oferecer o monitor por SSH, inicie o painel com `-ssh :2222`. Cadastre
uma chave pública na conta do usuário e conecte com `ssh -p 2222 servidor`.
Somente usuários ativos com chave cadastrada entram; não há shell. A chave do
servidor fica em `dados/ssh_host_ed25519` e deve ser preservada nos deploys.
O compose de deploy habilita o SSH na porta 2222. Proteja o acesso de rede e,
para conexões remotas HTTP, use HTTPS para não transmitir a senha em texto claro.

Exemplo de uso no terminal:

```text
lab-carga top
1 CPU   2 Memória, disco e rede   3 Teste   4 Containers   5 Fila   6 Versão
j/k rolar   t tema   q sair
```


### Desenvolvimento

O backend é Go e o painel usa Vue 3, TypeScript e bun. Para trabalhar com
recarga automática (em outro terminal, com a API em execução):

```bash
cd web && bun install --frozen-lockfile && bun run build
cd .. && CGO_ENABLED=0 go build -o lab-carga ./cmd/lab-carga
./lab-carga painel -endereco 127.0.0.1:8090
# Em outro terminal:
cd web && bun run dev
```

O Vite serve `http://localhost:5173` e encaminha `/api` para `:8090`.
Veja [CONTRIBUTING](CONTRIBUTING.md) e [RELEASING](RELEASING.md).

### Rede: mDNS, TLS e diagnóstico

O painel anuncia `lab-carga.local` na rede local por mDNS (`_http._tcp`, IPv4), pela flag `-mdns` (padrão `lab-carga`; `-mdns ""` desliga). O anúncio usa só as interfaces da LAN: loopback, `docker0`, `br-*`, `veth*`, `virbr*`, `tailscale*`, `wg*`, `cni*` e `flannel*` ficam de fora. `-mdns-interface <nome>` força uma interface. Clientes Linux precisam de `avahi-daemon` e `nss-mdns`; macOS e Windows 10+ resolvem `.local` sem configuração. Não há anúncio se `-endereco` escutar apenas em loopback.

Para HTTPS direto no painel, passe `-tls-cert` e `-tls-key` juntos (arquivos PEM). Com TLS, os cookies saem com `Secure`.

`lab-carga diagnostico -raiz <dir>` confere Docker, compose, buildx, git, núcleos, memória, disco, escrita em `dados/`, o caminho dos dados e o acesso à imagem do teste. A mesma verificação aparece em `/ajuda` (`GET /api/diagnostico`), que hoje não exige login.

### lab.json (opcional)

```json
{
  "cpus_alvo": "2-9",
  "cpus_gerador": "10-11",
  "k6_imagem": "grafana/k6:1.4.2",
  "k6_memoria": "1g",
  "porta_app": 18600,
  "porta_k6_api": 18665,
  "proxy": "",
  "limite_zip_mb": 500,
  "backup": {"intervalo": "1h", "horarios": 24, "diarios": 14, "semanais": 8, "destino": ""}
}
```

Por padrão, os núcleos lógicos 0–1 ficam para o sistema e o painel, os dois últimos para o k6 e o resto para o ambiente testado. Numa máquina com poucos núcleos, confira a divisão no log de início do painel.

A API REST do k6 é publicada apenas em `127.0.0.1` na porta `porta_k6_api`,
usada pelo monitor durante cada rodada.

O backup automático usa o intervalo e a retenção acima; `destino` vazio usa
`dados/backups`. Para copiar o banco com o painel em funcionamento, rode
`lab-carga backup` ou `lab-carga backup --nome pre-0.1.0`. Para restaurar,
pare o painel e rode `lab-carga restaurar <arquivo>`; o banco anterior é
preservado. `lab-carga drenar --prazo 3h` impede novos testes enquanto estiver
conectado e aguarda o atual terminar. `lab-carga versao` mostra os metadados
do binário; `/api/saude` informa saúde, execução e último backup.

O backup do SQLite não inclui envios, arquivos de execução, clones ou chaves.
Para recuperação completa, preserve também o diretório `dados/`.

Para mudar de máquina, administradores usam **Servidor → Migrar para outra máquina**:
exportam um `.tar.gz`, importam no destino e conferem o resumo antes de aplicar.
O pacote leva usuários, projetos, integrações e anexos; envios e resultados dos
testes são opcionais. A importação substitui o estado do destino, conserva o banco
anterior e os diretórios substituídos e exige fila vazia. Veja
[os cuidados da migração](docs/deploy.md#migrar-para-outra-máquina).
Com o painel parado, a alternativa é `lab-carga importar <arquivo.tar.gz>`.

### Comandos

Além de `painel`, `top`, `diagnostico`, `backup`, `restaurar`, `drenar` e
`versao`, use `lab-carga usuario criar|listar|senha|remover` para administrar
contas. Execute `lab-carga` sem argumentos para consultar as opções. `LAB_RAIZ`
define a raiz dos dados para comandos que a utilizam.


### Como serviço (systemd)

```ini
# ~/.config/systemd/user/lab-carga.service
[Unit]
Description=Lab de carga

[Service]
WorkingDirectory=%h/lab-carga
ExecStart=%h/lab-carga/lab-carga painel -endereco :8090
Restart=on-failure
# SIGTERM: o painel termina a execução atual derrubando o ambiente antes de sair.
TimeoutStopSec=300

[Install]
WantedBy=default.target
```

```bash
systemctl --user daemon-reload && systemctl --user enable --now lab-carga
loginctl enable-linger $USER   # continua rodando sem ninguém logado
```

O usuário do serviço precisa estar no grupo `docker`, o que equivale a acesso root na máquina. Não exponha o painel fora da rede interna.

### Acesso aos repositórios

O clone e as buscas rodam como o usuário do serviço, sem terminal: nada pede senha. Os desenvolvedores colam o link do repositório como aparece no navegador; links de páginas de branch ou arquivo do GitLab (`/-/tree/...`) e do github.com são reduzidos ao repositório. Se o link HTTPS não responder, como acontece com repositórios privados, o laboratório tenta o endereço SSH equivalente (`git@host:grupo/projeto.git`, no mesmo host, com usuário `git` e a porta padrão do SSH) com a chave do servidor e guarda esse endereço no projeto. Se o SSH do provedor usa outro host, porta ou usuário, informe o endereço completo (`ssh://usuario@host:porta/grupo/projeto.git`) ou configure o host em `~/.ssh/config` do usuário do serviço.

O acesso usa a chave do servidor, não a conta de quem cadastra o projeto: qualquer pessoa que crie projetos consegue importar o que essa chave lê. Prefira *deploy keys* só de leitura nos projetos que devem ser testados. Para repositórios privados:

- **SSH** (recomendado): crie uma chave sem senha para o usuário do laboratório (`ssh-keygen -t ed25519`) e cadastre a pública como *deploy key* só de leitura em cada projeto do GitLab/GitHub, ou numa conta com acesso de leitura aos grupos usados. O host é aceito na primeira conexão (`StrictHostKeyChecking=accept-new`);
- **HTTPS**: repositórios públicos funcionam direto; para privados sem SSH, use um token de leitura na URL (`https://oauth2:<token>@gitlab.local/grupo/projeto.git`) ou um *credential helper* do git. O painel mostra o endereço sem o token.

O exportado é o `git archive` do commit: só o que está versionado, sem `.env`, `vendor/` e `node_modules/`. Submódulos e arquivos do Git LFS não entram.

**Webhook:** cada projeto tem uma URL `POST /gancho/<id>?token=...` (na página do projeto). Eventos de push do GitHub, GitLab e Gitea acionam a busca apenas para branches acompanhadas. Ela fica fora da senha do painel e se autentica pelo token do projeto (na URL ou no `X-Gitlab-Token`) ou pela assinatura HMAC do GitHub/Gitea com o token como *secret*.

## Dados e limpeza

Os metadados de projetos, envios, execuções e relatórios ficam em
`dados/lab.db` (SQLite). Na primeira abertura de um banco vazio, os JSON
legados são importados automaticamente sem apagá-los. Os arquivos grandes
continuam em disco:

| Caminho | Conteúdo |
|---|---|
| `backups/` | cópias consistentes do banco; não incluem arquivos grandes |
| `projetos/<id>/repo/` | clone atualizado |
| `envios/<id>/` | código extraído e cenários |
| `execucoes/<id>/` | `log.txt`, `app.log` e, por rodada: `.json.gz` do k6, relatório HTML do k6, stats, status do PHP-FPM, queries, planos de execução (`-planos.json`) e métricas por rota da aplicação (`-rotas-app.json`) |

Para liberar disco:

```bash
docker images 'lab-*'                                     # imagens em cache (uma por zip + PHP)
docker rmi $(docker images 'lab-*' -q)                    # apaga todas; o próximo teste reconstrói
```

`exemplos/portal-inscricoes/` mostra um exemplo preparado de portal de inscrições: cenários k6 com login, CSRF e upload de PDFs, além de um seeder que gera 30 mil participantes e 40 mil inscrições.
