# Como publicar uma versão

Versões seguem [SemVer](https://semver.org/lang/pt-BR/) (`X.Y.Z`): incremente `MAJOR` para mudanças incompatíveis, `MINOR` para novas funcionalidades compatíveis e `PATCH` para correções. A tag é `vX.Y.Z`; a imagem e o binário usam `X.Y.Z` sem o `v`.

## Pré-requisitos

- Trabalho integrado na `main` via Pull Request (nunca direto na `main`) e CI verde.
- Seção `## [X.Y.Z] - AAAA-MM-DD` no `CHANGELOG.md`, com a data real. Sem ela, o release falha cedo.
- Permissão de escrita no repositório para criar a tag.

## Passos

1. Crie uma branch `release/X.Y.Z` a partir da `main` atualizada.
2. Mova as entradas de `## [Não lançado]` para `## [X.Y.Z] - AAAA-MM-DD`, deixe `## [Não lançado]` vazio acima e atualize os links de comparação no rodapé.
3. Valide localmente: `scripts/extrair-notas.sh X.Y.Z`.
4. Abra um PR de `release/X.Y.Z` para `main`, aguarde o CI passar e faça o merge.
5. Na `main` atualizada após o merge, crie e envie a tag anotada:

   ```sh
   git checkout main && git pull origin main
   git tag -a vX.Y.Z -m "lab-carga X.Y.Z"
   git push origin vX.Y.Z
   ```

6. O workflow `Release` valida a tag (formato, está na `main`, tem notas), roda o CI, constrói a imagem e os binários e cria um **rascunho** com as notas e os arquivos `lab-carga-vX.Y.Z-linux-{amd64,arm64}.tar.gz` e `checksums.txt`.
7. Confira o rascunho no GitHub. Quando estiver certo, publique:

   ```sh
   gh release edit vX.Y.Z --draft=false --latest
   ```

   Publicar não implanta nada: o laboratório é atualizado pelo painel, como descrito abaixo.

Teste do fluxo sem publicar: rode o workflow `Release` manualmente (`workflow_dispatch`) com a versão. Ele constrói tudo, mas não envia a imagem nem cria rascunho.

## Atualização pelo painel

É o caminho padrão: a rede do laboratório bloqueia o GitHub Actions e o ghcr.io, e o deploy pelo runner ficava preso na fila. Depois de publicar a release, um mantenedor abre **Servidor → Atualizar o laboratório**, prepara a versão e atualiza; os mantenedores também recebem uma notificação quando a release aparece. O painel só enxerga releases publicadas (não rascunhos nem pré-releases) com o `.tar.gz` da arquitetura e o `checksums.txt`. Exige o painel instalado em binário (`scripts/instalar.sh`). Veja [a atualização pelo painel](docs/deploy.md#atualizar-pelo-painel).

## Deploy e rollback

- Em máquinas com imagem Docker e runner funcional, implante uma versão já publicada pelo workflow `Deploy` (`workflow_dispatch` com a tag, ex.: `v0.1.0`) ou com `scripts/deploy.sh 0.1.0` no servidor.
- O deploy drena a fila (para de iniciar testes e espera os em curso, até o prazo de 3h), faz backup do banco em `dados/backups/pre-<versao>`, troca a imagem e verifica `/api/saude`.
- Se a nova versão não subir, o script volta a tag anterior sozinho. O backup fica para restauração manual se o banco tiver mudado de forma incompatível.
- Rollback manual: `scripts/deploy.sh <versao-anterior>`. Atenção: ele traz o `compose.yaml` daquela versão.

## Depois de publicar

- Confira `/api/saude` mostrando a nova versão.
- Se a release tiver saído com erro, não apague a tag: publique uma `X.Y.(Z+1)` com a correção.
