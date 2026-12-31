#!/bin/bash
# Installs the GoFlix server as a service of the current user, without Docker.
# Run it again after an update or a change in .env.
#   ./install.sh            install and start
#   ./install.sh remove     stop and remove; films and settings stay
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"
PATH=$PATH:/usr/local/go/bin
binary=$HOME/.local/bin/goflix-server
unit=$HOME/.config/systemd/user/goflix.service

if [ "${1:-}" = remove ]; then
  systemctl --user disable --now goflix.service || true
  rm -f "$binary" "$unit"
  systemctl --user daemon-reload
  echo "GoFlix удалён из автозапуска. Фильмы и настройки на месте."
  exit
fi

[ -f .env ] || { echo "Нет файла .env. Создай его: cp .env.example .env" >&2; exit 1; }
command -v ffmpeg ffprobe >/dev/null || { echo "Нужен ffmpeg: sudo apt install ffmpeg" >&2; exit 1; }
setting() { sed -n "s/^$1=//p" .env | tail -1 | tr -d "\"'\r"; }
data=$(realpath -m "$(setting DATA_DIR)")
port=$(setting PORT); port=${port:-$(setting TORRENT_PORT)}; port=${port:-8081}
[ -n "$(setting DATA_DIR)" ] || { echo "В .env не указан DATA_DIR, папка для фильмов" >&2; exit 1; }
mkdir -p "$data" 2>/dev/null || true
# Files downloaded through Docker belong to root.
if [ ! -w "$data" ] || [ -n "$(find "$data" ! -user "$(id -u)" -print -quit 2>/dev/null)" ]; then
  echo "Папка с фильмами принадлежит другому пользователю. Выполни и запусти установку ещё раз:" >&2
  echo "  sudo chown -R $(id -un): '$data'" >&2
  exit 1
fi

mkdir -p "$(dirname "$binary")" "$(dirname "$unit")"
if [ -f goflix-server ]; then # built elsewhere, see deploy.sh
  install -m 755 goflix-server "$binary.new"
else
  go build -buildvcs=false -trimpath -ldflags "-s -w" -o "$binary.new" ./cmd/server
fi
mv "$binary.new" "$binary"
cat > "$unit" <<UNIT
[Unit]
Description=GoFlix: films as TV channels

[Service]
# .env is read from here
WorkingDirectory=$PWD
# Wait for the disk with films instead of starting an empty library elsewhere.
ExecStartPre=/usr/bin/test -w "$data"
ExecStart=$binary
Restart=on-failure
RestartSec=10
TimeoutStopSec=20
Nice=5

[Install]
WantedBy=default.target
UNIT
systemctl --user daemon-reload
systemctl --user enable --quiet goflix.service
systemctl --user restart goflix.service

for _ in $(seq 20); do
  if curl -sf -o /dev/null "http://127.0.0.1:$port/api/health"; then
    # Only real network cards: a VPN or Docker address is of no use to the TV.
    address=$(for card in /sys/class/net/*/device; do
      ip -4 -o addr show "$(basename "$(dirname "$card")")" scope global
    done 2>/dev/null | sed -n 's/.* inet \([0-9.]*\).*/\1/p' | head -1)
    echo "Готово. На этом компьютере: http://localhost:$port, в домашней сети: http://${address:-<адрес>}:$port"
    name=$(setting LOCAL_NAME)
    if [ -n "$name" ] && ! command -v avahi-publish >/dev/null; then
      echo "Для адреса $name.local нужен Avahi: пакет avahi-utils (Debian, Ubuntu) или avahi (Arch)"
    elif [ -n "$name" ] && curl -sf -o /dev/null http://127.0.0.1/api/health; then
      echo "По имени: http://$name.local"
    elif [ -n "$name" ]; then
      echo "По имени: http://$name.local:$port. Чтобы открывать без порта, выполни и запусти установку ещё раз:"
      echo "  echo net.ipv4.ip_unprivileged_port_start=80 | sudo tee /etc/sysctl.d/90-goflix.conf && sudo sysctl --system"
    fi
    [ "$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null)" = yes ] ||
      loginctl --no-ask-password enable-linger 2>/dev/null ||
      echo "Чтобы сервер работал без входа в систему: sudo loginctl enable-linger $(id -un)"
    exit
  fi
  sleep 0.5
done
echo "Сервер не ответил. Что случилось: journalctl --user -u goflix -n 30" >&2
exit 1
