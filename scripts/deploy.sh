#!/usr/bin/env bash
# Troca a versão do lab-carga no host: drena a fila, faz backup e sobe a nova imagem.
# Se a versão nova não responder, volta para a anterior.
#   scripts/deploy.sh 0.1.0 [--prazo 3h]
# Roda no host, pelo usuário do runner (que está no grupo docker).
set -euo pipefail

IMAGEM=ghcr.io/bcosta19/lab-carga
CONTAINER=lab-carga
RAIZ=${LAB_RAIZ:-/srv/lab-carga}
PRAZO=3h

uso() {
    echo "uso: scripts/deploy.sh <versao> [--prazo 3h]" >&2
    exit 2
}

[ $# -ge 1 ] || uso
VERSAO=${1#v}
shift
while [ $# -gt 0 ]; do
    case $1 in
        --prazo) [ $# -ge 2 ] || uso; PRAZO=$2; shift 2 ;;
        *) uso ;;
    esac
done
[[ $VERSAO =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "versão inválida: $VERSAO" >&2; exit 2; }
[[ $PRAZO =~ ^[0-9]+[smh]$ ]] || { echo "prazo inválido: $PRAZO (use 90s, 30m ou 3h)" >&2; exit 2; }

DEPLOY_DIR=$(cd "$(dirname "$0")/../deploy" && pwd)
[ -f "$RAIZ/.env" ] || { echo "falta $RAIZ/.env (rode scripts/instalar-runner.sh)" >&2; exit 1; }

# Estado de drenagem: o processo `lab-carga drenar` fica no container; o trap o cancela em qualquer falha.
DRENANDO=0
DRENAR_PID=""
LOG_DRENAGEM=""
# shellcheck disable=SC2329 # chamada pelo trap EXIT, que o shellcheck não segue
limpar() {
    if [ "$DRENANDO" = 1 ]; then
        [ -n "$DRENAR_PID" ] && kill "$DRENAR_PID" 2>/dev/null || true
        docker exec "$CONTAINER" sh -c 'kill "$(cat /tmp/lab-carga-drenar.pid)" 2>/dev/null' >/dev/null 2>&1 || true
        echo "drenagem cancelada: a fila voltou a aceitar testes" >&2
    fi
    [ -n "$LOG_DRENAGEM" ] && rm -f "$LOG_DRENAGEM"
    return 0
}
trap limpar EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

compose() {
    docker compose --project-name lab-carga --project-directory "$RAIZ" \
        --env-file "$RAIZ/.env" -f "$RAIZ/compose.yaml" "$@"
}

# versao_no_ar imprime a versão que o container responde em /api/saude (vazio se não responder).
versao_no_ar() {
    docker exec "$CONTAINER" curl -fsS http://127.0.0.1:8090/api/saude 2>/dev/null \
        | sed -n 's/.*"versao":"\([^"]*\)".*/\1/p'
}

# aguardar_versao <versao> espera o painel responder com a versão esperada.
aguardar_versao() {
    local fim=$(( $(date +%s) + 120 ))
    while [ "$(date +%s)" -lt "$fim" ]; do
        [ "$(versao_no_ar || true)" = "$1" ] && return 0
        sleep 3
    done
    return 1
}

# gravar_var troca NOME=valor no .env sem perder as outras variáveis; retorna 1 se nada mudou.
# awk recebe o valor pelo ambiente para não interpretar caracteres do token.
gravar_var() {
    local tmp
    [ "$(sed -n "s/^$1=//p" "$RAIZ/.env" | tail -n1)" != "$2" ] || return 1
    tmp=$(mktemp "$RAIZ/.env.XXXXXX")
    NOME=$1 VALOR=$2 awk 'BEGIN { n = ENVIRON["NOME"] "="; v = ENVIRON["VALOR"] }
        index($0, n) == 1 { if (!f) print n v; f = 1; next } { print }
        END { if (!f) print n v }' "$RAIZ/.env" > "$tmp"
    mv "$tmp" "$RAIZ/.env"
}

gravar_tag() { gravar_var LAB_CARGA_TAG "$1" || true; }

# em_segundos converte 90s, 30m ou 3h em segundos.
em_segundos() {
    case $1 in
        *s) echo "${1%s}" ;;
        *m) echo $(( ${1%m} * 60 )) ;;
        *h) echo $(( ${1%h} * 3600 )) ;;
    esac
}

anterior=$(sed -n 's/^LAB_CARGA_TAG=//p' "$RAIZ/.env" | tail -n1)

# Integração dos relatos com o GitHub: o workflow de deploy passa o segredo do repositório.
# Vazio no ambiente: mantém o que já estiver no .env (configuração manual).
ambiente_mudou=false
for var in LAB_GITHUB_TOKEN LAB_GITHUB_REPO; do
    if [ -n "${!var:-}" ] && gravar_var "$var" "${!var}"; then
        echo "$var atualizado no .env"
        ambiente_mudou=true
    fi
done
rodando=false
if [ "$(docker inspect -f '{{.State.Running}}' "$CONTAINER" 2>/dev/null || true)" = true ]; then
    rodando=true
fi

# Já na versão pedida, no ar e sem variável nova: nada a fazer, nem drenagem nem backup.
# Com variável nova, segue o fluxo completo para recriar o container sem derrubar um teste.
if [ "$ambiente_mudou" = false ] && [ "$anterior" = "$VERSAO" ] && [ "$rodando" = true ] && [ "$(versao_no_ar || true)" = "$VERSAO" ]; then
    echo "lab-carga $VERSAO já está no ar"
    exit 0
fi

# Os arquivos vêm da tag publicada, então o compose acompanha a versão da imagem.
install -m 0644 "$DEPLOY_DIR/compose.yaml" "$RAIZ/compose.yaml"

# Baixar antes de drenar: se o pull falhar, a fila nunca para.
echo "baixando $IMAGEM:$VERSAO"
docker pull "$IMAGEM:$VERSAO"

if [ "$rodando" = true ]; then
    DRENANDO=1
    LOG_DRENAGEM=$(mktemp)
    echo "drenando a fila (prazo $PRAZO)"
    # O PID fica no container: se este script morrer, o trap o usa para cancelar a drenagem.
    docker exec "$CONTAINER" sh -c 'echo $$ > /tmp/lab-carga-drenar.pid; exec lab-carga drenar --prazo "$1"' sh "$PRAZO" \
        >"$LOG_DRENAGEM" 2>&1 &
    DRENAR_PID=$!

    fim=$(( $(date +%s) + $(em_segundos "$PRAZO") + 120 ))
    until grep -qx ocioso "$LOG_DRENAGEM" 2>/dev/null; do
        kill -0 "$DRENAR_PID" 2>/dev/null || { cat "$LOG_DRENAGEM" >&2; echo "drenagem encerrou antes de ficar ociosa" >&2; exit 1; }
        [ "$(date +%s)" -lt "$fim" ] || { echo "prazo de $PRAZO esgotado com teste rodando; troca cancelada" >&2; exit 1; }
        sleep 5
    done
    echo "fila ociosa"

    echo "gerando backup pre-$VERSAO"
    docker exec "$CONTAINER" lab-carga backup --nome "pre-$VERSAO"
else
    echo "container parado: sem drenagem nem backup"
fi

gravar_tag "$VERSAO"
echo "subindo $VERSAO"
# Falha no compose up também volta para a anterior: o container antigo pode ter sido trocado.
if compose up -d --pull never && aguardar_versao "$VERSAO"; then
    DRENANDO=0
    echo "lab-carga $VERSAO no ar"
    exit 0
fi

echo "lab-carga $VERSAO não subiu" >&2
if [ -n "$anterior" ] && [ "$anterior" != "$VERSAO" ]; then
    echo "voltando para $anterior" >&2
    # A recriação do container libera a fila; a drenagem não precisa mais ser cancelada à mão.
    DRENANDO=0
    gravar_tag "$anterior"
    if compose up -d --pull never && aguardar_versao "$anterior"; then
        echo "versão $anterior restaurada" >&2
    else
        echo "versão $anterior também não subiu: veja 'docker logs $CONTAINER'" >&2
    fi
fi
echo "backup da troca: $RAIZ/dados/backups/pre-$VERSAO*" >&2
echo "para restaurar: docker compose -p lab-carga -f $RAIZ/compose.yaml stop lab-carga && docker compose -p lab-carga -f $RAIZ/compose.yaml run --rm --no-deps lab-carga restaurar <arquivo>" >&2
exit 1
