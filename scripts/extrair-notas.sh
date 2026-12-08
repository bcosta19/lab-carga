#!/usr/bin/env bash
# Imprime o corpo da seção da versão no CHANGELOG.md: são as notas do release.
#   scripts/extrair-notas.sh 0.1.0
# Falha se a seção não existir, se a data não for real ou se o corpo estiver vazio.
set -euo pipefail
cd "$(dirname "$0")/.."

[ $# -eq 1 ] || { echo "uso: scripts/extrair-notas.sh <versao>" >&2; exit 2; }
VERSAO=${1#v}
[[ $VERSAO =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "versão inválida: $VERSAO" >&2; exit 2; }

cabecalho=$(grep -E "^## \[$VERSAO\] - " CHANGELOG.md | head -n1 || true)
[ -n "$cabecalho" ] || { echo "CHANGELOG.md sem a seção $VERSAO" >&2; exit 1; }

# A data vem no formato AAAA-MM-DD; date -d rejeita datas que não existem (ex.: 2026-02-30).
data=${cabecalho##* - }
if ! [ "$(date -d "$data" +%F 2>/dev/null || true)" = "$data" ]; then
    echo "data inválida na seção $VERSAO: $data" >&2
    exit 1
fi

# Corpo: as linhas entre o cabeçalho e a próxima seção, sem linhas em branco nas pontas.
corpo=$(awk -v cab="$cabecalho" '
    $0 == cab { ativo = 1; next }
    /^## \[/ { ativo = 0 }
    ativo { print }
' CHANGELOG.md | sed -e '/./,$!d' -e :a -e '/^\n*$/{$d;N;ba' -e '}')

if [ -z "$(printf '%s' "$corpo" | tr -d '[:space:]')" ]; then
    echo "seção $VERSAO do CHANGELOG.md está vazia" >&2
    exit 1
fi
printf '%s\n' "$corpo"
