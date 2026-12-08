#!/usr/bin/env bash
# Prepara o host de produção: usuário do runner, runner self-hosted do GitHub Actions
# (labels self-hosted,lab-carga) limitado aos núcleos do sistema, e a raiz /srv/lab-carga
# com .env e compose.yaml. Roda uma vez por máquina, como root:
#   sudo scripts/instalar-runner.sh [--repo bcosta19/lab-carga] [--cpus 0-1] [--raiz /srv/lab-carga]
# Pede o token de registro (Settings > Actions > Runners > New self-hosted runner); ele vale 1 hora.
set -euo pipefail
cd "$(dirname "$0")/.."

REPO=bcosta19/lab-carga
CPUS=0-1
RAIZ=/srv/lab-carga
USUARIO=lab-runner
# Versão do runner pinada: a atualização é um commit deste script.
RUNNER_VERSAO=${RUNNER_VERSAO:-2.338.2}

while [ $# -gt 0 ]; do
    case $1 in
        --repo) REPO=$2; shift 2 ;;
        --cpus) CPUS=$2; shift 2 ;;
        --raiz) RAIZ=$2; shift 2 ;;
        *) echo "uso: sudo scripts/instalar-runner.sh [--repo R] [--cpus C] [--raiz D]" >&2; exit 2 ;;
    esac
done

[ "$(id -u)" -eq 0 ] || { echo "rode como root: sudo scripts/instalar-runner.sh" >&2; exit 1; }
getent group docker >/dev/null || { echo "grupo docker ausente: instale o Docker antes" >&2; exit 1; }

case $(uname -m) in
    x86_64) ARCH=x64 ;;
    aarch64) ARCH=arm64 ;;
    *) echo "arquitetura não suportada: $(uname -m)" >&2; exit 1 ;;
esac

# Usuário dedicado: o runner executa os deploys e o dono de dados/ é este usuário (LAB_UID/LAB_GID).
id "$USUARIO" >/dev/null 2>&1 || useradd -m -s /bin/bash "$USUARIO"
usermod -aG docker "$USUARIO"
HOME_RUNNER=$(getent passwd "$USUARIO" | cut -d: -f6)
DIR=$HOME_RUNNER/actions-runner

if [ ! -f "$DIR/config.sh" ]; then
    install -d -o "$USUARIO" -g "$USUARIO" "$DIR"
    curl -fsSL -o "$DIR/runner.tar.gz" \
        "https://github.com/actions/runner/releases/download/v$RUNNER_VERSAO/actions-runner-linux-$ARCH-$RUNNER_VERSAO.tar.gz"
    tar -xzf "$DIR/runner.tar.gz" -C "$DIR"
    rm -f "$DIR/runner.tar.gz"
    chown -R "$USUARIO:$USUARIO" "$DIR"
fi
# O instalador de dependências do GitHub não reconhece Arch/Omarchy.
# Não sincronize só a base do pacman (-Sy): isso criaria uma atualização parcial.
ID=''
ID_LIKE=''
if [ -r /etc/os-release ]; then
    # shellcheck disable=SC1091
    . /etc/os-release
fi
case " $ID $ID_LIKE " in
    *" arch "*|*" omarchy "*)
        echo "instalando dependências do runner com pacman (Arch/Omarchy)"
        pacman -S --needed --noconfirm icu krb5 openssl zlib
        ;;
    *)
        echo "instalando dependências do runner com o instalador do GitHub"
        "$DIR/bin/installdependencies.sh"
        ;;
esac

if [ ! -f "$DIR/.runner" ]; then
    TOKEN=${RUNNER_TOKEN:-}
    if [ -z "$TOKEN" ]; then
        read -rsp "token de registro do runner: " TOKEN
        echo
    fi
    runuser -u "$USUARIO" -- "$DIR/config.sh" --unattended --replace \
        --url "https://github.com/$REPO" --token "$TOKEN" \
        --labels self-hosted,lab-carga --name "$(hostname -s)-lab-carga" --work _work
    unset TOKEN
fi

if [ ! -f "$DIR/.service" ]; then
    (cd "$DIR" && ./svc.sh install "$USUARIO")
fi
UNIDADE=$(cat "$DIR/.service")
# Os núcleos do sistema ficam com o runner; os testes usam os demais.
install -d "/etc/systemd/system/$UNIDADE.d"
printf '[Service]\nCPUAffinity=%s\n' "$CPUS" > "/etc/systemd/system/$UNIDADE.d/cpu.conf"
systemctl daemon-reload
systemctl enable "$UNIDADE" >/dev/null
systemctl restart "$UNIDADE"

# Raiz do laboratório: dono é o usuário do runner; dados/home é o HOME do container (git/ssh e cliente docker).
install -d -m 0755 -o "$USUARIO" -g "$USUARIO" "$RAIZ" "$RAIZ/dados"
install -d -m 0700 -o "$USUARIO" -g "$USUARIO" "$RAIZ/dados/home/.ssh"
install -m 0644 -o "$USUARIO" -g "$USUARIO" deploy/compose.yaml "$RAIZ/compose.yaml"

if [ ! -f "$RAIZ/.env" ]; then
    LAB_UID=$(id -u "$USUARIO")
    LAB_GID=$(id -g "$USUARIO")
    DOCKER_GID=$(getent group docker | cut -d: -f3)
    sed -e "s|^LAB_RAIZ=.*|LAB_RAIZ=$RAIZ|" \
        -e "s|^LAB_UID=.*|LAB_UID=$LAB_UID|" \
        -e "s|^LAB_GID=.*|LAB_GID=$LAB_GID|" \
        -e "s|^DOCKER_GID=.*|DOCKER_GID=$DOCKER_GID|" \
        -e "s|^LAB_CPUS_SISTEMA=.*|LAB_CPUS_SISTEMA=$CPUS|" \
        -e "s|^LAB_GITHUB_REPO=.*|LAB_GITHUB_REPO=$REPO|" \
        deploy/.env.exemplo > "$RAIZ/.env"
    chown "$USUARIO:$USUARIO" "$RAIZ/.env"
    chmod 0600 "$RAIZ/.env"
fi

cat <<EOF

runner instalado: $UNIDADE (labels self-hosted,lab-carga) em $REPO.
raiz: $RAIZ (.env criado a partir de deploy/.env.exemplo).

Falta, na máquina:
  1. após o primeiro deploy, consulte os logs para configurar o primeiro administrador;
  2. se o projeto for clonado por SSH, criar a chave do usuário do container:
     sudo -u $USUARIO ssh-keygen -t ed25519 -N '' -f $RAIZ/dados/home/.ssh/id_ed25519

Relatos do painel como issues: guarde o token como segredo do repositório (de qualquer máquina
com o gh logado); o deploy grava no .env a cada release:
  gh secret set LAB_GITHUB_TOKEN --repo $REPO
EOF
