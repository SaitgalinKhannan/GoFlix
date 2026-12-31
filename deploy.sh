#!/bin/bash
# Installs or updates the GoFlix server on another computer over SSH. That
# computer needs systemd and ffmpeg, but neither Go nor Docker.
#   ./deploy.sh zoltan@mahakam                  films go to ~/Videos/GoFlix there
#   ./deploy.sh zoltan@mahakam /mnt/disk/films
# The first run takes the settings and JWT_SECRET from .env here, so the TV app
# built here knows the server. Later runs keep the settings of that computer:
# ~/.local/share/goflix/.env
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
PATH=$PATH:/usr/local/go/bin
host=${1:?usage: ./deploy.sh user@host [folder for films]}
films=${2:-}
[ -f .env ] || { echo "Нет файла .env. Создай его: cp .env.example .env" >&2; exit 1; }

bundle=$(mktemp -d)
trap 'rm -rf "$bundle"' EXIT
case $(ssh "$host" uname -m) in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *) echo "Не знаю, как собрать сервер для этого компьютера" >&2; exit 1 ;;
esac
CGO_ENABLED=0 GOARCH=$arch go build -buildvcs=false -trimpath -ldflags "-s -w" -o "$bundle/goflix-server" ./cmd/server
cp install.sh "$bundle/"
(umask 077; grep -E '^(JWT_SECRET|AUTH_[A-Z]+|TORRENT_PORT|MAX_CONCURRENT_DOWNLOADS|[A-Z]+_RATE_LIMIT_KIB|AUDIO_LANGUAGE)=' .env > "$bundle/env.new")

# The other computer may have any login shell, so bash is asked for by name.
tar -C "$bundle" -cf - . | ssh "$host" "bash -c 'umask 077; mkdir -p ~/.local/share/goflix && tar -C ~/.local/share/goflix -xf -'"
ssh "$host" bash -s -- "$(printf '%q' "$films")" <<'REMOTE'
set -euo pipefail
cd ~/.local/share/goflix
if [ ! -f .env ]; then
  umask 077
  {
    echo "DATA_DIR=${1:-$HOME/Videos/GoFlix}"
    echo "TEMP_DIR=$HOME/.cache/goflix" # /tmp may be in memory
    echo "LOCAL_NAME=goflix"
    cat env.new
  } > .env
  umask 022
elif [ -n "${1:-}" ]; then
  echo "Папка для фильмов уже выбрана, поменять её можно в ~/.local/share/goflix/.env" >&2
fi
rm env.new
mkdir -p ~/.cache/goflix
./install.sh
REMOTE
