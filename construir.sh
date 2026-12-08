#!/usr/bin/env bash
# Compila o lab-carga num binário estático, sem precisar de bun nem de Go na máquina:
# primeiro o painel (Vue + TypeScript, em web/), que o Go embute; depois o binário.
#   ./construir.sh            # gera ./lab-carga com versão, commit e data
set -euo pipefail
cd "$(dirname "$0")"

MODULO=github.com/bcosta19/lab-carga/internal/version
# Versão sem o "v" da tag, igual à imagem e ao release (ex.: 0.1.0 ou 0.1.0-3-gabc1234).
VERSAO=$(git describe --tags --always --dirty 2>/dev/null | sed 's/^v//' || true)
COMMIT=$(git rev-parse --short HEAD 2>/dev/null || echo desconhecido)
DATA=$(date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS="-s -w -X $MODULO.Version=${VERSAO:-desconhecida} -X $MODULO.Commit=$COMMIT -X $MODULO.Date=$DATA"

docker run --rm \
    -u "$(id -u):$(id -g)" \
    -e HOME=/tmp \
    -v "$PWD/web":/web -v "$PWD/runtime":/runtime:ro -w /web \
    oven/bun:1 \
    sh -c 'bun install --frozen-lockfile && bun run build'

docker run --rm \
    -u "$(id -u):$(id -g)" \
    -e HOME=/tmp -e GOCACHE=/tmp/gocache -e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false \
    -e LDFLAGS="$LDFLAGS" \
    -v "$PWD":/src -w /src \
    golang:1.25-alpine \
    sh -c 'test -z "$(gofmt -l .)" && go vet ./... && go test ./... && go build -trimpath -ldflags "$LDFLAGS" -o lab-carga ./cmd/lab-carga'

ls -lh lab-carga
