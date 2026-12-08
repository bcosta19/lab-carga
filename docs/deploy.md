# Deploy do laboratório

O laboratório roda numa máquina da equipe. Há duas formas de instalar e atualizar: binário com [atualização pelo painel](#atualizar-pelo-painel), que é a usada hoje porque a rede do laboratório bloqueia o GitHub Actions e o ghcr.io; ou imagem Docker publicada no ghcr.io, implantada por um runner self-hosted do GitHub Actions. Publicar uma release não dispara deploy em nenhuma das duas.

## Requisitos da máquina

- Linux com Docker 24+ e plugin compose 2.24+.
- Acesso de saída ao ghcr.io e ao GitHub.
- Usuário com acesso ao grupo `docker`.

## Instalação inicial

Como root, na máquina, a partir de um clone do repositório:

```sh
sudo RUNNER_TOKEN=<token> scripts/instalar-runner.sh --cpus 0-1
```

O token é gerado em *Settings > Actions > Runners > New self-hosted runner* e vale 1 hora. Sem a variável, o script pede o token no terminal.

Em Arch/Omarchy, mantenha o sistema atualizado (`sudo pacman -Syu`) antes da
instalação. O script instala `icu`, `krb5`, `openssl` e `zlib` com
`pacman -S --needed`; nas demais distribuições, usa o instalador de dependências
do GitHub. As mensagens e falhas ficam visíveis. Se a instalação parar antes de
pedir o token, corrija o erro mostrado e repita o mesmo comando: o runner já
baixado é reaproveitado.

O script:

- cria o usuário `lab-runner` (no grupo `docker`) e registra o runner com as labels `self-hosted,lab-carga`;
- fixa o serviço do runner nos núcleos de `--cpus`, deixando o restante para os testes;
- cria `/srv/lab-carga` com `compose.yaml`, `dados/` e um `.env` a partir de `deploy/.env.exemplo`.

Depois da instalação:

1. Após o primeiro deploy, consulte o log do painel para obter o endereço de configuração inicial e criar o primeiro administrador.
2. Se o projeto for clonado por SSH, crie a chave do container: `sudo -u lab-runner ssh-keygen -t ed25519 -N '' -f /srv/lab-carga/dados/home/.ssh/id_ed25519`, e cadastre a pública no GitHub ou no provedor.
3. Confirme que o runner aparece como online em *Settings > Actions > Runners*.

### Variáveis do `.env`

| Variável | Uso |
|---|---|
| `LAB_RAIZ` | Raiz do laboratório. Padrão `/srv/lab-carga`. Mesmo caminho no host e no container. |
| `LAB_UID`, `LAB_GID` | Dono dos dados (usuário do runner). |
| `DOCKER_GID` | Grupo do socket do docker, dado ao container. |
| `LAB_CPUS_SISTEMA` | Núcleos do painel (`cpuset`). |
| `LAB_CARGA_TAG` | Versão em execução. Preenchida pelo deploy. |
| `LAB_GITHUB_TOKEN`, `LAB_GITHUB_REPO` | Alternativa à conexão feita por um mantenedor na página Relatos (GitHub App com token renovado automaticamente), que tem prioridade. Transformam os relatos do painel em issues (`dono/repositório`). Use um token fine-grained só deste repositório, com **Issues** e **Contents** em leitura e escrita; os prints ficam na branch `anexos-relatos`. Sem eles, os relatos ficam guardados no painel e são enviados depois. O workflow de deploy grava `LAB_GITHUB_TOKEN` a partir do segredo de mesmo nome do repositório (`gh secret set LAB_GITHUB_TOKEN`) e `LAB_GITHUB_REPO` com o próprio repositório; sem o segredo, o valor do `.env` é mantido. |

## Deploy

Pelo GitHub: rode o workflow `Deploy` (`workflow_dispatch`) com a tag publicada. No servidor:

```sh
scripts/deploy.sh 0.1.0            # aceita também v0.1.0
scripts/deploy.sh 0.1.0 --prazo 1h # prazo da drenagem (padrão 3h)
```

Ordem do script:

1. Se a versão já está no ar e saudável, não faz nada.
2. Baixa a imagem.
3. Drena: o painel para de iniciar testes e espera os em curso. Enquanto o processo `lab-carga drenar` estiver vivo, a drenagem se mantém.
4. Faz backup do banco em `dados/backups/pre-<versao>`.
5. Troca a tag no `.env`, sobe o container e espera `/api/saude` mostrar a versão nova.
6. Se falhar, volta a tag anterior e para com erro. O backup fica para restauração.

Se a drenagem não terminar no prazo, o script cancela e a fila volta a aceitar testes.

### Primeiro acesso

Com o banco ainda sem usuários, o painel registra no log um endereço
`/configurar?token=...` de uso único. Consulte-o com
`docker logs lab-carga`, abra o endereço na rede interna e crie o primeiro
administrador. O token é sensível: não compartilhe o log.

Como alternativa, crie um administrador pela linha de comando, com o mesmo
diretório de dados do painel:

```sh
cd /srv/lab-carga
docker compose --project-name lab-carga --env-file .env -f compose.yaml exec -it lab-carga lab-carga usuario criar --login admin --nome Administrador --admin
```

Na instalação sem Docker, use `journalctl --user -u lab-carga` para consultar
o log ou execute `~/lab-carga/lab-carga usuario criar --login admin --nome Administrador --admin`
a partir de `~/lab-carga`.

## Rede

O painel anuncia `lab-carga.local` por mDNS (UDP 5353) apenas nas interfaces da LAN; `-mdns-interface` força uma interface específica. Libere essa porta na rede se o firewall bloquear; o compose já usa `network_mode: host`.

Com TLS (`-tls-cert`/`-tls-key`), o `HEALTHCHECK` da imagem e o `scripts/deploy.sh` (que consulta `http://127.0.0.1:8090/api/saude`) não funcionam, porque falam HTTP simples. Ajuste essas verificações antes de ativar TLS.

## Restaurar um backup

```sh
cd /srv/lab-carga
docker compose --project-name lab-carga --env-file .env -f compose.yaml stop
docker compose --project-name lab-carga --env-file .env -f compose.yaml run --rm --no-deps lab-carga restaurar dados/backups/<arquivo>
docker compose --project-name lab-carga --env-file .env -f compose.yaml up -d
```

## Migrar para outra máquina

1. Na origem, entre como administrador e abra **Servidor → Migrar para outra máquina**.
   Confira os tamanhos e baixe **Exportar estado**. Inclua envios e resultados para
   preservar os arquivos completos dos testes antigos.
2. Instale a mesma versão ou uma mais nova no destino e configure o primeiro
   administrador.
3. No destino, envie o `.tar.gz` nessa mesma página. Confira origem, versão,
   usuários, projetos e execuções antes de confirmar.
4. Com a fila vazia, escolha **Aplicar e reiniciar**. Entre novamente com uma
   conta da origem. O administrador provisório do destino é substituído.

Se envios e resultados forem omitidos, o histórico e as comparações permanecem,
mas os arquivos antigos não acompanham. Clones não são transferidos: o destino
os recria na sincronização. Para repetir um ZIP antigo, envie-o outra vez.
Execuções que estavam na fila ou rodando na origem são importadas como
interrompidas, sem execução automática.

O arquivo contém hashes de senhas e segredos das integrações, incluindo tokens do
GitHub: trate-o como um backup confidencial. Não publique nem envie a terceiros.
O destino mantém uma cópia do banco anterior em `dados/backups` e os diretórios
substituídos em `dados/importacao/anterior-*`.

O pacote não leva `lab.json`, variáveis do serviço, imagens/volumes Docker, backups,
logs, arquivos temporários nem chaves SSH de `dados/home/.ssh`. Configure os
recursos de CPU e memória para a máquina nova, cadastre sua chave SSH e atualize
as URLs dos webhooks dos projetos. Não mantenha as duas máquinas usando a mesma
conexão renovável do GitHub: reconecte no destino para evitar disputa de tokens.

Com o painel parado, também é possível importar pela linha de comando:

```sh
LAB_RAIZ=/srv/lab-carga lab-carga importar /caminho/estado.tar.gz
```

O arquivo é validado antes da substituição. Uma falha deixa o estado anterior
disponível; não apague `dados/importacao` enquanto houver aplicação pendente.

## Sem Docker para o painel

`scripts/instalar.sh` instala o binário da release como serviço de usuário (`systemd --user`), sem Docker para o painel. Precisa de `gh` autenticado (o repositório é privado). O laboratório continua exigindo o daemon docker e o grupo `docker`, porque os testes sobem containers. Sem linger, o serviço para no logout; o script avisa como ativar.

```sh
scripts/instalar.sh          # última release
scripts/instalar.sh 0.1.0    # versão específica
```

## Atualizar pelo painel

Em redes que bloqueiam `*.actions.githubusercontent.com` (entrega de jobs do GitHub Actions) e `pkg-containers.githubusercontent.com` (camadas de imagem do ghcr.io), o deploy pelo runner não funciona. Nelas, o laboratório se atualiza sozinho a partir do painel, logo depois de a release ser publicada: só precisa alcançar `api.github.com` e o download dos arquivos da release.

Requisitos:

- Instalação por binário (`scripts/instalar.sh`, seção acima), com o executável e o diretório dele graváveis pelo usuário do serviço. Em container (imagem Docker), o painel explica que as versões chegam pela imagem e não oferece a atualização.
- Acesso HTTPS à API e aos arquivos de release do repositório oficial `bcosta19/lab-carga`. Como o repositório é privado, o painel usa a conexão feita por um mantenedor na página Relatos (GitHub App) ou `LAB_GITHUB_TOKEN`, quando apontam para esse repositório, com **Contents** em leitura (o mesmo que os relatos já usam para os prints). Para separar os acessos, defina `LAB_UPDATE_GITHUB_TOKEN` em `~/lab-carga/lab-carga.env` (permissão `0600`), com **Contents** somente em leitura; ele tem prioridade. Com o mesmo acesso, **Novidades** mostra o que já está na `main` e as versões publicadas ainda não instaladas.
- A release publicada (não rascunho nem pré-release) com `lab-carga-vX.Y.Z-linux-<arquitetura>.tar.gz` e `checksums.txt`, como o workflow `Release` gera.

Fluxo, como mantenedor, em **Servidor → Atualizar o laboratório**:

1. O painel consulta o GitHub ao iniciar e a cada 30 minutos; ao surgir uma versão nova, os mantenedores recebem a notificação "Nova versão vX disponível", uma vez por versão. **Verificar de novo** consulta na hora.
2. **Preparar** baixa o `.tar.gz` e o `checksums.txt` para `dados/atualizacao/<tag>/`, confere o SHA-256 e extrai somente o binário, sem executá-lo. O checksum vem da mesma publicação e não é uma assinatura independente. Versões preparadas antes desse controle de origem precisam ser baixadas novamente.
3. **Atualizar agora** só vale com a fila vazia. **Atualizar quando o teste atual terminar** impede o início de novos testes, espera o teste em andamento acabar e então atualiza; os testes que estavam na fila continuam na fila e seguem depois do reinício. **Cancelar agendamento** devolve a fila ao normal. A tela mostra o teste em andamento, a fila e quem pediu cada teste.
4. Na aplicação, o painel volta a verificar o binário e roda `lab-carga versao`. Se estiver correto, faz um backup do banco (`dados/backups/lab-pre-<versão>-*.db`), grava `dados/atualizacao/pendente.json`, guarda o binário atual como `lab-carga.anterior`, troca o executável por renomeação atômica e reinicia. A página espera o painel voltar e recarrega.

Recuperação automática: a versão nova só é confirmada depois de abrir o banco e servir por alguns segundos. Se ela falhar antes disso (ou o processo cair antes da confirmação), a atualização é desfeita: o binário anterior volta ao lugar, o banco é restaurado do backup apenas se a versão do esquema mudou, o resultado fica em `dados/atualizacao/ultima.json` e os mantenedores são avisados ("falhou e o laboratório voltou para a versão anterior"). A volta acontece uma vez só, sem laços de reinício. Para desfazer à mão uma atualização já confirmada: pare o serviço, copie `lab-carga.anterior` sobre `lab-carga` e, se a versão nova tiver migrado o banco, restaure o backup `pre-<versão>` (`lab-carga restaurar`).

O arquivo `lab-carga.service` do pacote não é reinstalado pela atualização; se uma release mudar a unidade, rode `scripts/instalar.sh <versão>` uma vez.

O deploy pelo runner e a atualização pelo painel são alternativas: não use os dois na mesma máquina, porque trocando a versão ao mesmo tempo só atrapalham. O checksum vem da própria release e protege contra download corrompido, não contra quem consegue publicar releases no repositório.

## Arquivos

- `Dockerfile`: imagem do painel (front com bun, binário Go, base `docker:29-cli`).
- `deploy/compose.yaml`: serviço `lab-carga` (rede do host, usuário do runner, socket do docker).
- `deploy/.env.exemplo`: modelo do `.env`.
- `deploy/lab-carga.service`: unidade systemd de usuário para a instalação sem Docker.
- `scripts/deploy.sh`, `scripts/instalar-runner.sh`, `scripts/instalar.sh`: operação.
- `.github/workflows/deploy.yml`: deploy manual pelo runner.
