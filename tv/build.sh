#!/bin/bash
# Builds and signs the TV app, and installs it when a TV address is given:
#   tv/build.sh http://192.168.0.106:8081
#   tv/build.sh http://192.168.0.106:8081 192.168.0.110
# The app gets the server address and a key derived from JWT_SECRET (.env), so
# nobody has to type a password with the remote.
set -euo pipefail
cd "$(dirname "$0")"

server=${1:?usage: tv/build.sh http://<laptop>:8081 [TV address]}
tv=${2:-}
profile=${TIZEN_PROFILE:-GoFlix}
tizen=${TIZEN_CLI:-$HOME/tizen-studio/tools/ide/bin/tizen}
sdb=${SDB:-$HOME/tizen-studio/tools/sdb}

secret=${JWT_SECRET:-$(sed -n 's/^JWT_SECRET=//p' ../.env | tail -1 | sed -E "s/^(['\"])(.*)\1$/\2/")}
[ -n "$secret" ] || { echo "JWT_SECRET is not set in .env" >&2; exit 1; }
# The secret goes through the environment: arguments are visible to other users.
token=$(SECRET=$secret python3 -c 'import hashlib, hmac, os
print(hmac.new(os.environ["SECRET"].encode(), b"goflix-player", hashlib.sha256).hexdigest()[:32])')

rm -rf build
mkdir -p build/app/fonts
cp config.xml index.html style.css app.js icon.png build/app/
cp ../internal/app/web/pages/static/fonts/*.woff2 build/app/fonts/
(umask 077; echo "window.GOFLIX = { server: \"${server%/}\", token: \"$token\" };" > build/app/config.js)

"$tizen" package -t wgt -s "$profile" -o "$PWD/build" -- "$PWD/build/app"
echo "Готово: tv/build/GoFlix.wgt"

if [ -n "$tv" ]; then
  "$sdb" connect "$tv:26101"
  "$tizen" install -n GoFlix.wgt -s "$tv:26101" -- "$PWD/build"
  echo "Установлено. Приложение GoFlix появится в списке приложений телевизора."
fi
