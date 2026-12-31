#!/bin/bash
# Builds the desktop app and installs it for the current user.
#   sudo apt install libmpv2     (once: the player it needs)
#   desktop/install.sh
set -euo pipefail
cd "$(dirname "$0")"
PATH=$PATH:$HOME/.cargo/bin
cargo build --release
install -Dm755 "${CARGO_TARGET_DIR:-target}/release/goflix" "$HOME/.local/bin/goflix"
install -Dm644 icon.png "$HOME/.local/share/icons/hicolor/192x192/apps/goflix.png"
data=$HOME/.local/share/applications
mkdir -p "$data"
# A full path: launchers do not always look into ~/.local/bin.
sed "s|^Exec=goflix|Exec=$HOME/.local/bin/goflix|" goflix.desktop > "$data/goflix.desktop"
update-desktop-database "$data" 2>/dev/null || true
echo "Готово. GoFlix есть в меню приложений. Чтобы он открывал magnet-ссылки:"
echo "  xdg-mime default goflix.desktop x-scheme-handler/magnet"
