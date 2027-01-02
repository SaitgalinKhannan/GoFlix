# GoFlix

Films as TV channels at home. The laptop downloads torrents, and every film
becomes a channel with its own number and colour. Switch channels on the TV with
▲▼, and each film goes on from where it was left, on any screen.

```
torrents ──► server on the laptop (Go) ──┬──► Samsung TV app      (tv/)
             downloads, channels, web    ├──► phone: PWA in the browser
             page, sound conversion      └──► PC app, Rust + mpv  (desktop/)
```

- A film is one channel, a series is one channel whose episodes play in order.
- The position is shared: start on the TV, finish on the phone.
- Sound the TV cannot decode (DTS, TrueHD, AAC 7.1) is converted on the fly. The picture
  is left alone unless the TV cannot decode it either.
- No accounts and no password at home. A password can be set, see below.

## Which app is which

Everything talks to the same Go server. Only the server stores films and state;
the other apps are different screens for watching and managing it.

| Where | What it is | Where the code is | How it is installed | What it is for |
| --- | --- | --- | --- | --- |
| Machine with the films | **Server** — one Go process: torrent client, queue, channels, positions, sound and video conversion, HTTP API | `cmd/server/`, `configs/`, `internal/{app,pkg}/` | `./install.sh` locally, or `./deploy.sh user@host` to another computer | Downloads films, keeps channel numbers and viewing positions, serves the page and the API on port 8081 |
| Any browser | **Web page (server console)** — built into the server, no separate install | `internal/app/web/pages/` (`templates/`, `static/`) | Open `http://<server>:8081` | The download manager: live torrent list and speeds, add a magnet or `.torrent`, speed limits, "Проверить файлы", settings, plus the browser player |
| Phone | **PWA** — the same web page added to the home screen | `internal/app/web/pages/static/{manifest.webmanifest,sw.js,offline.html}` | "Add to Home screen" over HTTPS (Tailscale or Cloudflare Tunnel, see HTTPS above) | Watch channels in the browser `<video>` with HLS quality choice; on Android, share magnet links to GoFlix |
| Samsung TV (Tizen 5.0+) | **TV widget** — standalone Tizen app | `tv/` (`app.js`, `index.html`, `style.css`, `build.sh`) | `tv/build.sh http://<server>:8081 <TV address>` (Tizen Studio CLI + TV certificate) | Watch channels with the remote (▲▼, 0–9, OK), switch episodes and audio tracks, resume where you left off |
| Linux PC | **Desktop app** — native Rust + egui + libmpv2 (the old Tauri shell was replaced by it) | `desktop/` (`src/`, `Cargo.toml`, `install.sh`, `goflix.desktop`, `icon.png`) | `desktop/install.sh` on the PC where you want the icon and the player | Both the download manager (torrent list, speeds, add magnet / `.torrent`) **and** watching: plays the original files with hardware decoding, subtitles and audio switching |

The **web page and the desktop app are the two ways to manage downloads**. The TV widget and the phone PWA are for watching; both resume from the position saved by the server. Without a password the server accepts requests only from home addresses (`goflix.local`, an IP address, Tailscale), so open the web page at one of those, not at a public hostname.

## Server

One program that runs as a service of the current user. It needs Go to build and
`ffmpeg` to play:

```bash
cp .env.example .env     # set DATA_DIR and JWT_SECRET (openssl rand -hex 32)
./install.sh             # again after an update or a change in .env
```

```bash
systemctl --user stop goflix         # until the next login or start
journalctl --user -u goflix -f       # what it is doing
./install.sh remove                  # films and settings stay
```

Open `http://<server>:8081` and paste a magnet link or choose a
`.torrent` file. The film appears among the channels when it is downloaded.

To run it on another computer, for example a small home server, build it here and
install it there over SSH. That computer needs only systemd and `ffmpeg`:

```bash
./deploy.sh user@host [folder for films]    # again after an update
```

Port 8081 has to be open there for the home network, for the TV above all.

After a restart only films whose size or date has changed are read again. The
"Проверить файлы" button of a download reads the whole film and finds silent
damage, too.

Docker works too: `docker compose up -d --build` with the same `.env`. Its files
belong to root; `install.sh` tells what to do when moving away from it.

### Configuration

| Variable                   | Default                         | Description                                                  |
| -------------------------- | ------------------------------- | ------------------------------------------------------------ |
| `DATA_DIR`                 | `/app/data` (`.env`: `./data`) | Folder for films and state                                   |
| `JWT_SECRET`               | _(required)_                    | The key of the TV app is derived from it; signs sessions     |
| `AUTH_USERNAME`            | _(empty)_                       | Login for the web page and the PC app, see Password          |
| `AUTH_PASSWORD`            | _(empty)_                       | Password (hashed at startup)                                 |
| `PORT`, `TORRENT_PORT`     | `8081`                          | Port of the server (`PORT` wins if both are set)             |
| `LOCAL_NAME`               | _(empty)_                       | `goflix` makes the server `http://goflix.local`, see below   |
| `AUDIO_LANGUAGE`           | `rus`                           | Preferred sound track, ISO 639-2                             |
| `MAX_CONCURRENT_DOWNLOADS` | `3`                             | Extra downloads wait in the queue                            |
| `DOWNLOAD_RATE_LIMIT_KIB`  | `0`                             | Initial limit, `0` = unlimited; the page can change it later |
| `UPLOAD_RATE_LIMIT_KIB`    | `0`                             | The same for uploads                                         |
| `TUNNEL_TOKEN`             | _(empty)_                       | Cloudflare Tunnel, see below                                 |
| `TORRENTS_DIR`             | `DATA_DIR/torrents`             | Films                                                        |
| `TORRENTS_STATES_FILE`     | `DATA_DIR/torrent_states.json`  | Torrents to resume after a restart                           |
| `CHANNELS_FILE`            | `DATA_DIR/channels.json`        | Channel numbers, titles and positions                        |
| `SPEED_LIMITS_FILE`        | `DATA_DIR/speed_limits.json`    | Limits set on the page                                       |
| `PIECE_COMPLETION_DIR`     | `DATA_DIR/torrent_data`         | Saved `.torrent` files, so a restart needs no peers          |
| `TEMP_DIR`                 | system temp                     | Pieces converted for phones, about 1 GB per viewer           |

### Name in the home network

With `LOCAL_NAME=goflix` phones and computers open `http://goflix.local`, whatever
the address of the server is. The router needs no settings; the server needs
Avahi (`avahi-utils`, on Arch `avahi`). `install.sh` prints one more command that
allows the port 80, otherwise the name needs `:8081` after it. The TV does not
know such names, so its app is built with the address.

### Password

There is none by default: everybody in the home network can watch, add and delete
films. Such a server answers only to home addresses (`goflix.local`, an IP
address, Tailscale) and refuses requests that other web sites send from a browser
at home. Set `AUTH_USERNAME` and `AUTH_PASSWORD` before opening the server to the
internet; the tunnel below does not work without them.

### HTTPS

Phones install the page as an app only over HTTPS. Either of these gives it:

- **Tailscale**: `tailscale serve --bg 8081`, then open the address it prints.
- **Cloudflare Tunnel** (with Docker): create a tunnel (Zero Trust → Networks → Tunnels), route
  a public hostname to `http://torrent-service:8081`, put the token into
  `TUNNEL_TOKEN` and start with `docker compose --profile tunnel up -d --build`.

## Samsung TV app (`tv/`)

For TVs with Tizen 5.0 and newer. It needs Tizen Studio CLI, the TV in developer
mode and a Samsung certificate made for this TV:

```bash
# once: tell Tizen Studio about the certificate
tizen security-profiles add -n GoFlix -a author.p12 -p … -d distributor.p12 -dp …
# build, sign and install
tv/build.sh http://<server>:8081 <TV address>
```

Build it again when the server's address or `JWT_SECRET` changes. Reserve both
addresses in the router, so that they do not.

| Key            | Action                                                             |
| -------------- | ------------------------------------------------------------------ |
| ▲ ▼, CH        | Choose a channel; it turns on by itself or with OK                 |
| ◀ ▶            | Rewind; hold to go faster                                          |
| OK, play/pause | Pause                                                              |
| ▼ on pause     | Episode, sound track, start again                                  |
| 0–9            | Channel by number                                                  |
| Back           | All films: arrows and OK; the film goes on until another is chosen |
| Back in it, ×2 | Leave                                                              |

## PC app (`desktop/`)

Native Rust, egui and mpv — the replacement for the earlier Tauri shell. It is
**not** a browser page: it installs as a normal desktop program with a "GoFlix"
icon in the application menu. It shows both the channels and the download list,
accepts new magnets and `.torrent` files, and plays the original files with
hardware decoding and subtitles.

```bash
sudo apt install libmpv2     # runtime library needed by mpv
desktop/install.sh           # needs Rust; builds and installs into ~/.local
```

`install.sh` puts the binary into `~/.local/bin/goflix`, the icon into
`~/.local/share/icons/hicolor/192x192/apps/goflix.png` and the launcher into
`~/.local/share/applications/goflix.desktop`. Run it on every PC where you want
the app and its icon; without `libmpv2` the binary will not start.

On the first launch the app asks for **"Адрес сервера"** and defaults to
`http://goflix.local`. If that name does not resolve on this PC, enter the
address of the machine running the server: `http://localhost:8081` on the server
itself, `http://192.168.0.113:8081` / `http://goflix.local` in the home network,
or `http://<server>:8081` over Tailscale. No login is needed when the server has
no password; the address is remembered in `~/.config/goflix/settings.json`.

Keys: ▲▼ channels, ◀▶ 10 seconds, Space pause, F full screen, A sound, S
subtitles, +/− volume, digits, Esc back. `GOFLIX_MPV="hwdec=no"` passes options to
mpv if the video card misbehaves.

## Phone

Open the page over HTTPS and choose "Add to Home screen"; browsers only install a
PWA over HTTPS (see above). On Android, magnet links can then be shared to
GoFlix. The player is the browser's own `<video>` with our buttons.

The quality button of the player offers 720p, 1080p and the picture from the file
(4K if the film has it). The first two are converted while playing, on the
graphics card if there is one that can (VAAPI). The last one is only repacked, so
it costs the server nothing, but it needs a phone that decodes the format and
Wi-Fi faster than the bitrate shown next to it. The choice is remembered.

## API

Without a password no keys are needed. With one, `/api/v1/auth/*` and `/api/health`
are public. Downloads and settings need `Authorization: Bearer
<access token>` (15 minutes, renewed with the refresh token). Watching also works
with the page's cookie or the permanent player token, sent as `X-Player-Token` or
`?token=`.

```
POST   /api/v1/auth/login            { username, password } → { accessToken, refreshToken, expiresIn }
POST   /api/v1/auth/refresh          { refreshToken } → new token pair

Downloads
GET    /api/v1/torrents              → TorrentStatus[]
POST   /api/v1/torrents              multipart/form-data: "magnet" or "file" → 201 TorrentStatus
GET    /api/v1/torrents/{id}         → TorrentStatus with files[]
DELETE /api/v1/torrents/{id}         ?deleteFiles=true → 204
POST   /api/v1/torrents/{id}/start | /stop | /recheck
GET    /api/v1/settings/speed-limits → { download, upload } bytes/s
PUT    /api/v1/settings/speed-limits
GET    /api/v1/events                Server-Sent Events: live TorrentStatus[]
GET    /api/v1/player-token          → { token }

Watching
GET    /api/v1/channels              → Channel[]
POST   /api/v1/channels/progress     { channel, file, position, finished, stopped } → Channel to go on with
GET    /api/v1/channels/{id}/options → { episodes[], audio[] }
POST   /api/v1/channels/{id}/options { file, audio, restart } → Channel
GET    /api/v1/media/{file}          the file itself, with ranges
GET    /api/v1/media/{file}/keyframe ?at= → { start }: where a converted stream can begin
GET    /api/v1/media/{file}/convert  ?audio=&start=&video=1 → MPEG-TS with AC-3 sound
POST   /api/v1/media/{file}/hls      ?audio=&quality=720|1080|original&at= → { session, url }
GET    /api/v1/hls/{session}/index.m3u8
GET    /api/v1/hls/{session}/init.mp4
GET    /api/v1/hls/{session}/{piece:[0-9]+}.ts | .m4s
POST   /api/v1/hls/{session}/close
```

```ts
type TorrentStatus = {
  id: string;
  infoHash: string;
  name: string;
  status: "metadata" | "queued" | "downloading" | "seeding" | "completed" | "paused" | "error";
  progress: number;        // 0..1
  downloadSpeed: number;   // bytes/s
  uploadSpeed: number;     // bytes/s
  seeders: number;         // currently connected peers with all pieces
  leechers: number;        // currently connected peers still downloading
  size: number;            // bytes
  downloaded: number;      // bytes
  addedAt: string;         // ISO 8601
  completedAt?: string;
  error?: string;
  files?: { path: string; size: number }[];
};
```

### Examples

```bash
# Only with a password: login → save the access token
TOKEN=$(curl -s -X POST http://localhost:8081/api/v1/auth/login \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"admin"}' | jq -r .accessToken)

# Add via magnet
curl -X POST http://localhost:8081/api/v1/torrents \
  -H "Authorization: Bearer $TOKEN" \
  -F "magnet=magnet:?xt=urn:btih:..."

# Add via .torrent file
curl -X POST http://localhost:8081/api/v1/torrents \
  -H "Authorization: Bearer $TOKEN" \
  -F "file=@movie.torrent"

# List
curl http://localhost:8081/api/v1/torrents -H "Authorization: Bearer $TOKEN"

# Delete and remove files
curl -X DELETE "http://localhost:8081/api/v1/torrents/<id>?deleteFiles=true" \
  -H "Authorization: Bearer $TOKEN"
```

## Development

```bash
go vet ./... && go test ./...          # conversion tests need ffmpeg
cd desktop && cargo test && cargo run
```

See [TORRENT_SEARCH.md](TORRENT_SEARCH.md) for finding film releases with Russian audio.

```
cmd/server/               entry point
configs/                  settings from the environment
internal/app/torrent/     torrent client, queue, state
internal/app/library/     channels, positions, media probing and conversion
internal/app/web/         routes and API; pages/ is the web page (html/template + htmx)
internal/app/auth/        sessions and the player token
tv/                       Samsung TV app
desktop/                  PC app
```
