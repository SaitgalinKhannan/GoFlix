# Поиск торрент-раздач фильмов для GoFlix

Инструкция для ИИ-агентов: как найти раздачу фильма с нормальной русской
озвучкой и отдать её серверу GoFlix. Проверено **31 декабря 2026** из домашней
сети; статус внешних сервисов со временем меняется, поэтому перед поиском
сначала повторяют проверку доступности из таблицы ниже.

## Рабочий рецепт (быстрый путь)

1. Узнать IMDb-ID фильма (например, `tt0099785` для «Один дома», 1990).
2. Запросить поиск:

   ```bash
   curl -s --get \
     --data-urlencode 'imdb=tt0099785' \
     --data-urlencode 'language=russian' \
     --data-urlencode 'limit=50' \
     --data-urlencode 'clean=1' \
     'https://therarbg.to/api/v1/search/'
   ```

   Если `total: 0` — повторить без `clean=1` (`clean=1` отбрасывает раздачи,
   в которых не совпало каждое слово запроса), либо искать по названию:

   ```bash
   curl -s --get --data-urlencode 'q=Один дома 1990' \
     --data-urlencode 'language=russian' --data-urlencode 'limit=50' \
     'https://therarbg.to/api/v1/search/'
   ```

   Ответ — JSON: `results[]` с `id`, `name`, `infoHash`, `magnet`, `size`,
   `seeders`, `leechers`, `imdb`, `qualityScore`, `resolution`, `source`,
   `audio`, `tags`, `url`.

3. Выбрать раздачу: сначала по названию и типу перевода, затем по `seeders > 0`,
   размеру и `qualityScore`. Для проверки точного состава дорожек открыть
   страницу `url` (там раздел **Description** с Verifile-списком аудио- и
   субтитровых дорожек, прочитанным из самого файла).
4. Отдать `magnet` в GoFlix:

   ```bash
   curl -X POST 'http://<server>:8081/api/v1/torrents' \
     -H 'Authorization: Bearer <access token>' \
     -F 'magnet=<magnet из ответа API>'
   ```

   Без пароля заголовок не нужен. Тот же magnet можно вставить в форму на
   веб-странице `http://<server>:8081`.

**Правило:** никогда не придумывать `infoHash` или `magnet` — брать их только
из ответа API или со страницы раздачи. Перед добавлением показать пользователю
название, размер, число сидов и озвучку.

### Важные оговорки `therarbg.to` (проверено 31.12.2026)

- **`imdb=` sometimes maps to the wrong film.** Запросы `tt0073812` («Ирония
  судьбы»), `tt0910970` («Скрудж») и `tt0119291` («Один дома 3») вернули
  соответственно `Tommy (1975)`, `WALL·E (2008)` и `Highball (1997)`.
  Всегда сверять название и год в ответе с запрошенным фильмом; при расхождении
  искать по `q`.
- **`language=russian` отбирает только раздачи с тегом `Russian`** и пропускает
  русскоязычные релизы без тега — например, «Один дома.1990.OM... ENGINEER» и
  «Один дома 2... ENGINEER», у которых 20+ русских дорожек. Если с фильтром
  `total: 0`, повторить без него и проверить `Description` на странице раздачи.
- **`clean=1` требует совпадения каждого слова запроса**; при `total: 0`
  повторить с `clean=0` и отобрать вручную.
- **Топ раздач по сидам часто имеет только английский звук** (`Track 1: AAC /
  ENG`) и русские субтитры. Русская озвучка встречается в релизах с кириллицей
  в названии (`OM`, `ENGINEER`, `Dub`, `MVO`, `Дубляж`) и на Rutracker; наличие
  `RUS` в списке *субтитров* не означает русскую *озвучку*.
- Python `urllib` получает 403 на этом API; использовать `curl` (или клиент с
  совместимым TLS fingerprint). Лимит без ключа — 30 запросов/мин.

## Статус источников (проверено 2026-12-31)

| Источник | Статус | Комментарий |
| --- | --- | --- |
| `https://therarbg.to/api/v1/search/` | ✅ Работает | Без ключа, JSON + magnet, поиск по `q` и `imdb`, фильтры `language`, `category`, `resolution`, `min_seeders`, `year_min/year_max`, `sort`, `clean`, `limit` (1–50); лимит 30 запросов/мин без ключа. Основной вариант для интеграции. |
| `https://api.rutracker.cc/v1/` | ⚠️ Частично | `get_limit` отвечает (`{"result":{"limit":50}}`), но `get_tor_hash` и `get_tor_topic_data` вернули `{"error":{"code":1,"text":"Temporarily disabled"}}`. Проверить повторно позже. |
| `https://api.t-ru.org/v1/`, `https://api.rutracker.org/v1/` | ❌ Недоступны | Нет ответа из этой сети. |
| `https://rutracker.org/forum/tracker.php?nm=...` | ❌ 403 | Поиск по сайту требует авторизации/защиты; не обходить капчу и логин. |
| `https://torapi.vercel.app` | ❌ Упал | `FUNCTION_INVOCATION_FAILED` (публичный инстанс TorAPI). |
| `https://jacred.stream/torznab/api` | ❌ Заблокирован | Cloudflare block. |
| `https://theblackholebay.lol/api/search` | ✅ Отвечает | По русским названиям фильмов возвращает посторонний DHT-мусор; для русского кино не годится. |

## Rutracker: как искать, когда API снова включится

Официальный JSON API v1 (`https://api.rutracker.cc/v1/`) **не ищет по названию**,
а уточняет данные по уже известному `topic_id` или `info_hash` (батч до 100):

```bash
curl 'https://api.rutracker.cc/v1/get_limit'
curl 'https://api.rutracker.cc/v1/get_tor_hash?by=topic_id&val=6405951'
curl 'https://api.rutracker.cc/v1/get_tor_topic_data?by=topic_id&val=6405951'
```

Из полученного хеша собирается magnet:

```text
magnet:?xt=urn:btih:<info_hash>&dn=<название>&tr=http://bt.t-ru.org/ann?magnet
```

Дополнительные трекеры: `bt2.t-ru.org`, `bt3.t-ru.org`, `bt4.t-ru.org` с тем же
путём `/ann?magnet`.

Где брать `topic_id`, если поиск на сайте недоступен:

- **Неофициальная XML-база раздач** (`rutracker.org/forum/viewtopic.php?t=5591249`):
  ежемесячный дамп ~3.8 ГБ (`.xz`/`.zst`) со всеми названиями, описаниями,
  хешами и magnet-ссылками. Скачивается торрентом, дальше поиск полностью
  офлайн: `trusearch` (Go, JS-фильтры), `error0x001/local-rutracker`
  (PostgreSQL + `GET /api/search?q=...`), либо импорт в SQLite.
- **Метапоиск через веб/поисковый индекс** по `site:rutracker.org/forum/viewtopic.php`
  и названию фильма — даёт `topic_id` и полное описание дорожек прямо в сниппете.

## Другие варианты (если основной недоступен)

- **Prowlarr** (900+ индексеров, REST `/api/v1/search` и Torznab) или
  **Jackett** (1000+, Torznab на `:9117/api/v2.0/indexers/<name>/results/torznab/api?apikey=...&t=movie&q=...&year=...`).
  Поднимаются в Docker рядом с GoFlix, умеют публичные и приватные трекеры
  (для приватных нужен аккаунт), дают RSS. Определения обновляются из Cardigann YML.
- **TorAPI** (`Lifailon/TorAPI`, MIT) — поиск по RuTracker / Kinozal / RuTor /
  NNM-Club по названию и ID, магнеты, RSS; лучше поднимать свой инстанс,
  публичный на Vercel сейчас падает.
- **Другие публичные JSON/Torznab API**: `https://therarbg.to/api/torznab`,
  `https://theblackholebay.lol/torznab/api`, `https://therarbg.to/api/rss/search/?q=...`.
- **DHT-краулеры** (`Magnetissimo`, `FileMood`, `BTdirectory`) — ищут хеши без
  трекера, но встречаются битые и старые раздачи.

## Как выбрать «нормальную русскую озвучку»

Приоритет типов перевода в описании раздачи:

1. **Dub / Дубляж** — полный профессиональный дубляж (лучший вариант).
2. **MVO / Многоголосый закадровый** — качественный телевизионный/студийный.
3. **DVO / Двухголосый закадровый**.
4. **AVO / VO** — авторский или одноголосый закадровый (часто «отсебятина»).

Обращать внимание:

- Наличие **нескольких русских дорожек в одном MKV** — тогда в GoFlix можно
  переключать их через `GET/POST /api/v1/channels/{id}/options` и не искать
  другую раздачу.
- Формат дорожки: `AC-3` / `AAC` играет на ТВ сразу, `DTS-HD` / `TrueHD`
  сервер перекодирует на лету (`internal/app/library/media.go`).
- Известные хорошие варианты для классики: для «Один дома» — дубляж
  **к/с им. А. Довженко («Хлопушка»)**, MVO **РЕН-ТВ**, **TVShows**,
  **НТВ+**, двухголосый **НТВ/ОРТ**, **Премьер Видео фильм**.
- Избегать раздач с пометкой «переозвучка», «авторский» и без указания студии,
  если нужен именно дубляж; читать комментарии к раздаче на предмет «звук
  плывёт», «вставки на оригинале».
- Проверять `seeders` и дату проверки/Verifile; раздача с 0 сидов для теста
  бесполезна.

## Готовый тестовый пример: «Один дома» (1990, `tt0099785`)

**Выбранная раздача:** `Один дома.1990.OM.WEB-DL.1080p-ENGINEER`
(therarbg.to `id=933668`), 14.59 ГБ, 29 сидов, Verifile от 2026-11-22,
качество 67/100, один файл `.mkv`, 1920×1080 H.264.

Аудиодорожки (24 русские): дубляж Киностудии имени А. Довженко, MVO РЕН-ТВ
(Rey Gleeson), НТВ+, R5 «Двадцатый век Фокс СНГ», Family Fan Edition;
DVO НТВ/ОРТ, Премьер Видео фильм, Лазер Видео, DDV; AVO В. Горчаков,
А. Карповский, А. Михалёв и ещё ~12; субтитры RUS, UKR, ENG (7 дорожек).
Проверяет в GoFlix и выбор аудиодорожки, и конвертацию DTS→AC-3 для ТВ.

```text
magnet:?xt=urn:btih:97331361d839aedadc8896fceab1c2c72dd79fde&dn=%D0%9E%D0%B4%D0%B8%D0%BD%20%D0%B4%D0%BE%D0%BC%D0%B0.1990.OM.WEB-DL.1080p-ENGINEER&tr=udp%3A%2F%2Ftracker.opentrackr.org%3A1337%2Fannounce&tr=udp%3A%2F%2Fopen.stealth.si%3A80%2Fannounce&tr=udp%3A%2F%2Fexodus.desync.com%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.therarbg.to%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.qu.ax%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.tryhackx.org%3A6969%2Fannounce&tr=udp%3A%2F%2Fopen.tracker.cl%3A1337%2Fannounce&tr=udp%3A%2F%2Ftracker-udp.gbitt.info%3A80%2Fannounce&tr=udp%3A%2F%2Fretracker01-msk-virt.corbina.net%3A80%2Fannounce&tr=udp%3A%2F%2Ftracker.gmi.gd%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.torrent.eu.org%3A451%2Fannounce&tr=udp%3A%2F%2Fopen.demonii.com%3A1337%2Fannounce&tr=udp%3A%2F%2Fexplodie.org%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.bittor.pw%3A1337%2Fannounce&tr=udp%3A%2F%2Ftracker.ducks.party%3A1984%2Fannounce&tr=udp%3A%2F%2Ftracker.nyaa.vc%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.corpscorp.online%3A80%2Fannounce&tr=http%3A%2F%2Ftracker2.dler.org%3A80%2Fannounce&tr=http%3A%2F%2Ftracker.dler.com%3A6969%2Fannounce&tr=http%3A%2F%2Ftracker.dler.org%3A6969%2Fannounce&tr=http%3A%2F%2Ftracker.renfei.net%3A8080%2Fannounce&tr=https%3A%2F%2Fht.therarbg.to%2Fannounce
```

Запасные варианты с Rutracker (нужен `topic_id` → хеш через v1 API, страницу
раздачи или XML-базу):

| `topic_id` | Раздача | Озвучка | Размер |
| --- | --- | --- | --- |
| `6405951` | BDRemux 1080p 4K Remastered | Dub + 5×MVO + 5×DVO + 6×AVO + 4×VO (включая «Хлопушка», TVShows, РЕН-ТВ, НТВ+, НТВ/ОРТ) | 53.21 ГБ |
| `6374673` | BDRip 1080p Extended Edition | Советский дубляж (качество звука в комментариях ругают) | 3.34 ГБ |
| `5095086` | BDRip AVI 720×384 | Dub «Хлопушка» + DVO НТВ/ОРТ | 1.46 ГБ |

## Проверенные новогодние кандидаты (31.12.2026)

Готовы к загрузке на `mahakam` прямо сейчас — русская озвучка подтверждена по
Verifile-описанию, сиды живые:

| Фильм | `id` | Сиды | Размер | Озвучка |
| --- | --- | --- | --- | --- |
| Один дома 2 (1992), BDRip 1080p 10-bit HEVC | `931c64` | 16 | 6.79 ГБ | AC-3 5.1 «Дубляж [Blu-Ray CEE]» + MVO R5 + ENG; самый лёгкий и без DTS |
| Один дома 2 (1992), OM WEB-DL 1080p ENGINEER | `931b5c` | 18 | 13.76 ГБ | ~20 русских дорожек: DTS 5.1 «Blu-Ray CEE, Дублированный», РЕН-ТВ, R5, Премьер Видео, ОРТ, НТВ и др. |
| Карнавальная ночь (1956), реставрация МФ | `938170` | 4 | 4.93 ГБ | AAC stereo, исходный русский; видео 2960×2160 (апскейл) |

```text
magnet:?xt=urn:btih:9fcf477063967a709d65ba12c3340f1be30b24c7&dn=%D0%9E%D0%B4%D0%B8%D0%BD%20%D0%B4%D0%BE%D0%BC%D0%B0%202%20-%20%D0%97%D0%B0%D1%82%D0%B5%D1%80%D1%8F%D0%BD%D0%BD%D1%8B%D0%B9%20%D0%B2%20%D0%9D%D1%8C%D1%8E-%D0%99%D0%BE%D1%80%D0%BA%D0%B5%20%281992%29%20BDRip%201080p%20%5BHEVC%5D%2010%20bit&tr=udp%3A%2F%2Ftracker.opentrackr.org%3A1337%2Fannounce&tr=udp%3A%2F%2Fopen.stealth.si%3A80%2Fannounce&tr=udp%3A%2F%2Fexodus.desync.com%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.therarbg.to%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.qu.ax%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.tryhackx.org%3A6969%2Fannounce&tr=udp%3A%2F%2Fopen.tracker.cl%3A1337%2Fannounce&tr=udp%3A%2F%2Ftracker-udp.gbitt.info%3A80%2Fannounce&tr=udp%3A%2F%2Fretracker01-msk-virt.corbina.net%3A80%2Fannounce&tr=udp%3A%2F%2Ftracker.gmi.gd%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.torrent.eu.org%3A451%2Fannounce&tr=udp%3A%2F%2Fopen.demonii.com%3A1337%2Fannounce&tr=udp%3A%2F%2Fexplodie.org%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.bittor.pw%3A1337%2Fannounce&tr=udp%3A%2F%2Ftracker.ducks.party%3A1984%2Fannounce&tr=udp%3A%2F%2Ftracker.nyaa.vc%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.corpscorp.online%3A80%2Fannounce&tr=http%3A%2F%2Ftracker2.dler.org%3A80%2Fannounce&tr=http%3A%2F%2Ftracker.dler.com%3A6969%2Fannounce&tr=http%3A%2F%2Ftracker.dler.org%3A6969%2Fannounce&tr=http%3A%2F%2Ftracker.renfei.net%3A8080%2Fannounce&tr=https%3A%2F%2Fht.therarbg.to%2Fannounce
```

```text
magnet:?xt=urn:btih:5b575a7276091b52f9739315ef55cb6becea8ca3&dn=%D0%9E%D0%B4%D0%B8%D0%BD%20%D0%B4%D0%BE%D0%BC%D0%B0%202.%D0%97%D0%B0%D1%82%D0%B5%D1%80%D1%8F%D0%BD%D0%BD%D1%8B%D0%B9%20%D0%B2%20%D0%9D%D1%8C%D1%8E-%D0%99%D0%BE%D1%80%D0%BA%D0%B5.1992.OM.WEB-DL.1080p-ENGINEER&tr=udp%3A%2F%2Ftracker.opentrackr.org%3A1337%2Fannounce&tr=udp%3A%2F%2Fopen.stealth.si%3A80%2Fannounce&tr=udp%3A%2F%2Fexodus.desync.com%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.therarbg.to%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.qu.ax%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.tryhackx.org%3A6969%2Fannounce&tr=udp%3A%2F%2Fopen.tracker.cl%3A1337%2Fannounce&tr=udp%3A%2F%2Ftracker-udp.gbitt.info%3A80%2Fannounce&tr=udp%3A%2F%2Fretracker01-msk-virt.corbina.net%3A80%2Fannounce&tr=udp%3A%2F%2Ftracker.gmi.gd%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.torrent.eu.org%3A451%2Fannounce&tr=udp%3A%2F%2Fopen.demonii.com%3A1337%2Fannounce&tr=udp%3A%2F%2Fexplodie.org%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.bittor.pw%3A1337%2Fannounce&tr=udp%3A%2F%2Ftracker.ducks.party%3A1984%2Fannounce&tr=udp%3A%2F%2Ftracker.nyaa.vc%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.corpscorp.online%3A80%2Fannounce&tr=http%3A%2F%2Ftracker2.dler.org%3A80%2Fannounce&tr=http%3A%2F%2Ftracker.dler.com%3A6969%2Fannounce&tr=http%3A%2F%2Ftracker.dler.org%3A6969%2Fannounce&tr=http%3A%2F%2Ftracker.renfei.net%3A8080%2Fannounce&tr=https%3A%2F%2Fht.therarbg.to%2Fannounce
```

```text
magnet:?xt=urn:btih:3ac3c5481452ee81be829c8ce5796b38a321e054&dn=%D0%9A%D0%B0%D1%80%D0%BD%D0%B0%D0%B2%D0%B0%D0%BB%D1%8C%D0%BD%D0%B0%D1%8F%20%D0%BD%D0%BE%D1%87%D1%8C%20%281956%29%20WEBRip%20%5BH.264%2F2160p%5D%20%5B%D0%A0%D0%B5%D1%81%D1%82%D0%B0%D0%B2%D1%80%D0%B0%D1%86%D0%B8%D1%8F%20%D0%9C%D0%A4%5D&tr=udp%3A%2F%2Ftracker.opentrackr.org%3A1337%2Fannounce&tr=udp%3A%2F%2Fopen.stealth.si%3A80%2Fannounce&tr=udp%3A%2F%2Fexodus.desync.com%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.therarbg.to%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.qu.ax%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.tryhackx.org%3A6969%2Fannounce&tr=udp%3A%2F%2Fopen.tracker.cl%3A1337%2Fannounce&tr=udp%3A%2F%2Ftracker-udp.gbitt.info%3A80%2Fannounce&tr=udp%3A%2F%2Fretracker01-msk-virt.corbina.net%3A80%2Fannounce&tr=udp%3A%2F%2Ftracker.gmi.gd%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.torrent.eu.org%3A451%2Fannounce&tr=udp%3A%2F%2Fopen.demonii.com%3A1337%2Fannounce&tr=udp%3A%2F%2Fexplodie.org%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.bittor.pw%3A1337%2Fannounce&tr=udp%3A%2F%2Ftracker.ducks.party%3A1984%2Fannounce&tr=udp%3A%2F%2Ftracker.nyaa.vc%3A6969%2Fannounce&tr=udp%3A%2F%2Ftracker.corpscorp.online%3A80%2Fannounce&tr=http%3A%2F%2Ftracker2.dler.org%3A80%2Fannounce&tr=http%3A%2F%2Ftracker.dler.com%3A6969%2Fannounce&tr=http%3A%2F%2Ftracker.dler.org%3A6969%2Fannounce&tr=http%3A%2F%2Ftracker.renfei.net%3A8080%2Fannounce&tr=https%3A%2F%2Fht.therarbg.to%2Fannounce
```

**Легендарная классика, которой на `therarbg.to` нет с русской озвучкой**
(топовые раздачи ниже — только ENG + русские субтитры; искать на Rutracker
через XML-базу / Prowlarr / Jackett):

| Фильм | Лучшее на therarbg.to | Русский звук |
| --- | --- | --- |
| Ирония судьбы (1975) | `total: 0` | нет ни одной раздачи |
| Полярный экспресс (2004) | `total: 0` по названию | нет |
| Гринч — похититель Рождества (2000) | `81a61e`, 6281 сид, 1.80 ГБ | только ENG + RUS сабы |
| Санта-Клаус (1994) | `407dbf`, 634 сида, 1.30 ГБ | только ENG |
| Клаус (2019) | `112eb7`, 1041 сид, 1.50 ГБ | только ENG |
| Рождественская история / Скрудж (2009) | `55f3ad`, 176 сидов, 1.45 ГБ | только ENG |
| День сурка (1993) | `8573d8`, 935 сидов, 1.70 ГБ | только ENG |
| Ёлки (2010) | только «Ёлки 13 (2026)» | не тот фильм |

## Чек-лист для агента

- [ ] Сначала проверить работоспособность `therarbg.to/api/v1/search/` (таблица статусов).
- [ ] Искать по IMDb-ID, если он известен; иначе по названию на русском и английском.
- [ ] При `total: 0` убрать `clean=1` и/или языковой фильтр, затем вручную отобрать по названию.
- [ ] Прочитать описание раздачи и убедиться, что русская озвучка нужного типа есть.
- [ ] Проверить `seeders > 0`, размер и список файлов (без `.exe`/`.iso`/посторонних вложений).
- [ ] Не выдумывать хеш и magnet; не обходить капчу, логин и блокировки.
- [ ] Показать пользователю вариант(ы) и получить подтверждение перед добавлением в GoFlix.
- [ ] Передать `magnet` в `POST /api/v1/torrents` и проверить статус через `GET /api/v1/torrents/{id}`.
