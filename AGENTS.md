# Orientações para agentes

## Ideia do projeto

O lab-carga é um laboratório de testes de carga para aplicações Laravel, executado em uma máquina da equipe na rede interna. Os desenvolvedores conectam repositórios Git ou enviam ZIPs, escolhem a versão da aplicação e executam cenários k6 em ambientes Docker isolados.

O ambiente funciona como um conjunto de peças ajustáveis: banco, PHP, servidor web, Redis, workers, agendador e limites de recursos. Detectar Dockerfile e Compose deve facilitar a configuração, sem retirar o controle do desenvolvedor.

O objetivo é identificar gargalos e comparar branches e commits em condições equivalentes, com fila de execução, monitoramento ao vivo, histórico e relatórios exportáveis. Resultados descrevem o ambiente testado; não garantem capacidade em produção.

## Código e interface

- Use nomes em inglês para arquivos, componentes, tipos, funções e variáveis.
- Mantenha textos do painel, mensagens ao usuário e documentação em português do Brasil. Traduzir a codebase não significa traduzir o produto.
- Renomes internos não devem alterar implicitamente rotas, comandos, chaves JSON, formatos persistidos ou outros contratos públicos.
- Use bun para o frontend; não introduza npm ou yarn como fluxo de desenvolvimento.
- Mudanças no esquema do SQLite usam [golang-migrate](https://github.com/golang-migrate/migrate): crie `internal/database/migrations/NNNN_descricao.up.sql` com o próximo número; nunca edite uma migração já publicada. Cada migração roda numa transação; não escreva scripts `.down.sql`, porque a reversão de uma atualização é a restauração do backup.

## Testes

- Toda correção de falha observada numa execução real, como o k6 encerrado por falta de memória, uma coleta incompleta ou um container que cai, ganha um teste de regressão no mesmo PR.
- O teste reproduz o estado real que causou a falha, como a saída do `docker inspect` e os arquivos da execução em `dados/execucoes/<id>`, e verifica o que o usuário vê: o erro da execução, a linha do log, o status da etapa e o veredito do relatório.
- Docker, k6 e outros comandos externos são simulados por um executável falso no `PATH`, como em `internal/lab/warmup_test.go` e `TestRunK6ReportsGeneratorKilledFromOutside`; os testes não dependem de Docker real.
- Cubra também o caso vizinho que deve continuar como antes, por exemplo o código 99 dos limites do próprio k6, que não pode ser tratado como encerramento externo.

## Changelog

- O `CHANGELOG.md` registra apenas mudanças importantes para quem usa o produto, não um diário de commits ou ajustes internos.
- Não acrescente entradas para correções de algo introduzido no mesmo PR e que ainda não chegou à `main`. Essas correções fazem parte da entrega original, não de uma mudança separada para a próxima release.
- Quando a funcionalidade do PR justificar uma entrada, descreva o resultado final de forma consolidada, sem listar os ajustes feitos durante a revisão.
- Correções importantes de comportamento já integrado à `main` podem ser registradas em `## [Não lançado]`.

## Release e deploy

- **Nunca commite nem envie alterações diretamente para `main`**: toda alteração deve partir de uma branch descritiva (`feat/...`, `fix/...`, `docs/...`, `release/X.Y.Z`), passar pelas verificações locais (`CONTRIBUTING.md`) e entrar na `main` por Pull Request com o CI verde.
- O versionamento segue [SemVer](https://semver.org/lang/pt-BR/) (`X.Y.Z`): incremente `MAJOR` para quebras/mudanças incompatíveis, `MINOR` para novas funcionalidades compatíveis e `PATCH` para correções de bugs.
- Acumule alterações na `main` e publique versões deliberadamente seguindo `RELEASING.md`: atualize o `CHANGELOG.md` em um PR `release/X.Y.Z` → `main`, valide com `scripts/extrair-notas.sh X.Y.Z` e só crie/envie a tag anotada `vX.Y.Z` após o merge na `main` com CI verde. Push ou merge na `main` roda CI, não deploy.
- A tag `vX.Y.Z` dispara validação e empacotamento e cria uma release em rascunho. Publicar a release não dispara deploy.
- O laboratório se atualiza pelo painel (**Servidor → Atualizar o laboratório**), feito por um mantenedor depois da publicação: a rede da máquina bloqueia a entrega de jobs do GitHub Actions e o ghcr.io, e o runner self-hosted fica travado. Depois de publicar uma release, avise o usuário para atualizar pelo painel; não rode o workflow `Deploy` (só `workflow_dispatch`, para máquinas com runner funcional) nem volte a ligá-lo à publicação.
- Preserve a drenagem dos testes em andamento, o backup e a recuperação em caso de falha durante a atualização.
- Não publique releases nem execute deploys sem solicitação do usuário.

## Referências

- Visão de uso e peças do ambiente: `README.md`.
- Organização dos pacotes: `docs/ARQUITETURA.md`.
- Ambiente de desenvolvimento e verificações: `CONTRIBUTING.md`.
- Publicação de versões: `RELEASING.md`.
- Instalação e operação: `docs/deploy.md`.
