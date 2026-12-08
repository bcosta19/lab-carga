# Como contribuir

## Preparar o ambiente

- Go 1.25+ (ver `go.mod`), bun 1.x e Docker 24+.
- Clone o repositório e instale o front: `cd web && bun install --frozen-lockfile`.

## Antes de abrir um PR

Rode o que o CI roda:

```sh
test -z "$(gofmt -l .)"    # sem saída = formatado
go vet ./...
go test ./...
(cd web && bun run build)
shellcheck construir.sh scripts/*.sh
```

O `construir.sh` roda os mesmos checks de Go e gera o binário em `./lab-carga`.

## Convenções

- Nomes de arquivos, componentes, tipos, funções e variáveis em inglês; textos do painel, mensagens ao usuário e documentação em português do Brasil. Comentários explicam o porquê; frases curtas.
- Não edite `web/bun.lock` à mão; use `bun add` ou `bun remove`.
- O `CHANGELOG.md` registra apenas mudanças importantes para o usuário. Não registre correções de algo introduzido no mesmo PR e ainda não integrado à `main`: elas fazem parte da entrega original. Consolide a entrada da funcionalidade quando ela justificar registro; correções importantes de comportamento já integrado podem entrar em `## [Não lançado]`. Veja `AGENTS.md`.
- Pacotes Go novos ficam em `internal/`. Só `cmd/lab-carga/` tem `main`.

## Branches e PRs

- Nunca commite nem faça push direto na `main`: trabalhe em uma branch a partir da `main` e abra um Pull Request para `main`.
- O CI precisa passar antes do merge.
- Releases seguem [SemVer](https://semver.org/lang/pt-BR/) (`MAJOR.MINOR.PATCH`) e fluxo de PR descrito em `RELEASING.md`.
