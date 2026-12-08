#!/usr/bin/env bash
# Gera os binários de release (linux amd64 e arm64) com o painel já compilado em web/dist.
#   scripts/empacotar.sh <versao> <saida>
# Cada tar.gz traz o binário e o unit do systemd; checksums.txt cobre os tar.gz.
set -euo pipefail
cd "$(dirname "$0")/.."

[ $# -eq 2 ] || { echo "uso: scripts/empacotar.sh <versao> <saida>" >&2; exit 2; }
VERSAO=${1#v}
SAIDA=$2
[[ $VERSAO =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "versão inválida: $VERSAO" >&2; exit 2; }
# O painel precisa estar compilado: o Go embute web/dist no binário.
[ -f web/dist/painel/index.html ] || { echo "web/dist/painel ausente: rode bun run build em web/ antes" >&2; exit 1; }

MODULO=github.com/bcosta19/lab-carga/internal/version
COMMIT=$(git rev-parse --short HEAD)
DATA=$(date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS="-s -w -X $MODULO.Version=$VERSAO -X $MODULO.Commit=$COMMIT -X $MODULO.Date=$DATA"

mkdir -p "$SAIDA"
PASTAS=$(mktemp -d)
trap 'rm -rf "$PASTAS"' EXIT

for arch in amd64 arm64; do
    pasta="$PASTAS/$arch"
    mkdir -p "$pasta"
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -buildvcs=false \
        -ldflags "$LDFLAGS" -o "$pasta/lab-carga" ./cmd/lab-carga
    install -m 0644 deploy/lab-carga.service "$pasta/lab-carga.service"
    # Arquivos na raiz do tar: o instalar.sh extrai direto em ~/lab-carga.
    tar -C "$pasta" -czf "$SAIDA/lab-carga-v$VERSAO-linux-$arch.tar.gz" lab-carga lab-carga.service
done

(cd "$SAIDA" && sha256sum "lab-carga-v$VERSAO-linux-"*.tar.gz > checksums.txt)
ls -l "$SAIDA"
