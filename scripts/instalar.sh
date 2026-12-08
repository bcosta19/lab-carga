#!/usr/bin/env bash
# Instala o lab-carga como serviço do usuário (systemd --user), a partir do binário da release.
# Alternativa à imagem Docker. O laboratório continua precisando do daemon docker, porque
# sobe os containers dos testes; o usuário precisa estar no grupo docker.
#   scripts/instalar.sh [versao]     # sem versão: a última release
# Requer gh autenticado (o repositório é privado).
set -euo pipefail

REPO=bcosta19/lab-carga
DESTINO="$HOME/lab-carga"

[ $# -le 1 ] || { echo "uso: scripts/instalar.sh [versao]" >&2; exit 2; }
command -v gh >/dev/null || { echo "instale o gh e rode gh auth login" >&2; exit 1; }

if [ $# -eq 1 ]; then
    TAG="v${1#v}"
else
    TAG=$(gh release view --repo "$REPO" --json tagName --jq .tagName)
fi
VERSAO=${TAG#v}

case $(uname -m) in
    x86_64) ARCH=amd64 ;;
    aarch64) ARCH=arm64 ;;
    *) echo "arquitetura não suportada: $(uname -m)" >&2; exit 1 ;;
esac
TAR="lab-carga-v$VERSAO-linux-$ARCH.tar.gz"

BAIXADOS=$(mktemp -d)
trap 'rm -rf "$BAIXADOS"' EXIT
gh release download "$TAG" --repo "$REPO" --pattern "$TAR" --pattern checksums.txt --dir "$BAIXADOS"
(cd "$BAIXADOS" && sha256sum --ignore-missing -c checksums.txt)

mkdir -p "$DESTINO"
tar -xzf "$BAIXADOS/$TAR" -C "$DESTINO"
chmod 0755 "$DESTINO/lab-carga"

UNIT="$HOME/.config/systemd/user"
mkdir -p "$UNIT"
install -m 0644 "$DESTINO/lab-carga.service" "$UNIT/lab-carga.service"

systemctl --user daemon-reload
systemctl --user enable --now lab-carga.service

# Sem linger, o serviço para quando o usuário sai da sessão.
if ! loginctl enable-linger "$USER" 2>/dev/null; then
    echo "aviso: não consegui ativar o linger; rode 'sudo loginctl enable-linger $USER' para o painel sobreviver ao logout" >&2
fi

echo "lab-carga $VERSAO instalado em $DESTINO (serviço lab-carga.service)"
