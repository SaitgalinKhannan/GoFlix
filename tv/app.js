// GoFlix for Samsung TVs: films as TV channels. The TV runs Chromium 69, so the
// code avoids anything newer (no "?." and "??").
(() => {
  "use strict";
  const { server, token } = window.GOFLIX; // config.js, written by build.sh
  const av = webapis.avplay;
  const $ = (selector) => document.querySelector(selector);

  let channels = [];
  let channel = null; // what is on
  let position = 0; // seconds
  let paused = false;

  // --- Server ---------------------------------------------------------------

  function address(path, params) {
    const query = Object.assign({ token }, params);
    return server + "/api/v1" + path + "?" + Object.keys(query).map((k) => k + "=" + encodeURIComponent(query[k])).join("&");
  }

  async function ask(path, params, body) {
    const abort = new AbortController();
    const timer = setTimeout(() => abort.abort(), 8000);
    try {
      const answer = await fetch(address(path, params), {
        method: body ? "POST" : "GET", body: body && JSON.stringify(body), signal: abort.signal,
      });
      if (!answer.ok) throw Object.assign(new Error("HTTP " + answer.status), { status: answer.status });
      return await answer.json();
    } finally {
      clearTimeout(timer);
    }
  }

  // Remembers the place, so the film continues from it on any screen.
  function report(extra) {
    channel.position = position;
    return ask("/channels/progress", {}, Object.assign({ channel: channel.id, file: channel.file, position }, extra));
  }
  const save = (extra) => { if (channel && started) report(extra).catch(() => {}); };

  // --- Film -----------------------------------------------------------------

  let attempt = 0; // grows with every start; answers meant for older ones are ignored
  let help = 0; // 0: the file as is, 1: the server converts the sound, 2: the picture too
  let base = 0; // where on the film a converted stream begins
  let started = false, settling = false, failures = 0;
  const helpFor = {}; // what worked for a file the last time

  function halt() {
    attempt++;
    started = false;
    try { av.stop(); } catch (e) { /* nothing was playing */ }
    try { av.close(); } catch (e) { /* nothing was open */ }
  }

  async function start(at) {
    halt();
    const mine = attempt;
    const still = (act) => (value) => { if (mine === attempt) act(value); };
    position = at;
    paused = false;
    settling = false;
    let url = address("/media/" + channel.file);
    base = 0;
    if (help > 0) {
      // A converted stream cannot be rewound, so it begins at the needed place.
      try {
        base = (await ask("/media/" + channel.file + "/keyframe", { at })).start;
      } catch (error) {
        if (mine === attempt) broken(error, true);
        return;
      }
      if (mine !== attempt) return;
      url = address("/media/" + channel.file + "/convert", { audio: channel.audio, start: base, video: help - 1 });
    }
    try {
      av.open(url);
      av.setListener({
        oncurrentplaytime: still((ms) => { if (!settling) tick(base + ms / 1000); }),
        onstreamcompleted: still(finished),
        onerror: still(broken),
        onerrormsg: () => {},
      });
      av.setDisplayMethod("PLAYER_DISPLAY_MODE_LETTER_BOX");
      av.setDisplayRect(0, 0, 1920, 1080);
      if (channel.quality === "4K" && help < 2) av.setStreamingProperty("SET_MODE_4K", "TRUE");
      const play = still(() => { av.play(); chooseSound(); });
      av.prepareAsync(still(() => {
        if (help === 0 && at > 1) av.seekTo(Math.round(at * 1000), play, play);
        else play();
      }), still(broken));
      setTimeout(still(() => { if (!started) broken("no picture for too long"); }), 30000);
    } catch (error) {
      broken(error);
    }
  }

  // The converted stream has one track, the file may have several. The TV does
  // not list those it cannot decode, so they are counted without them.
  function chooseSound() {
    if (help > 0 || !channel.tvAudio) return;
    try {
      const track = av.getTotalTrackInfo().filter((t) => t.type === "AUDIO")[channel.tvAudio];
      if (track) av.setSelectTrack("AUDIO", Number(track.index));
    } catch (e) { console.log("sound track: " + e.message); }
  }

  function tick(at) {
    if (!started) {
      if (at <= 0) return;
      started = true;
      failures = 0;
      helpFor[channel.file] = help;
      snow(false);
      wake();
      position = at;
      save();
    }
    position = at;
    drawPlate();
  }

  async function broken(error, byServer) {
    const at = position;
    console.log("player: " + (error && (error.message || error.name) || error));
    const before = started;
    halt();
    const mine = attempt;
    if (!before && help < 2 && !byServer) {
      // The TV could not begin: let the server do more of the work.
      help++;
      return start(at);
    }
    try {
      await load();
    } catch (e) {
      if (mine === attempt) boot();
      return;
    }
    if (mine !== attempt) return;
    if (++failures <= 3) return void setTimeout(() => { if (mine === attempt) start(at); }, 1000);
    snow(false);
    card("Канал " + channel.number + " не включается", "«" + channel.title + "» не удалось открыть. Кнопки ▲▼ переключат на другой фильм, OK попробует ещё раз.");
  }

  async function finished() {
    // A stream also "ends" when the laptop falls asleep in the middle of a film.
    if (channel.duration && position < channel.duration - 60 && position < channel.duration * 0.9) return broken("the stream was cut");
    const mine = attempt;
    let next = channel;
    try { next = await report({ finished: true }); } catch (e) { /* the plan stays the same */ }
    if (mine !== attempt) return;
    const series = next.file !== channel.file;
    Object.assign(channel, next);
    if (series) return tune(channel);
    halt();
    snow(false);
    openList("Фильм закончился. Что дальше?");
  }

  // --- Channels -------------------------------------------------------------

  async function load() {
    const known = channels;
    const fresh = await ask("/channels");
    channels = fresh.map((c) => (channel && c.id === channel.id
      // The TV knows better where the film it shows is.
      ? Object.assign(channel, { number: c.number, color: c.color, title: c.title }) : c));
    if (known.length) {
      const added = channels.filter((c) => !known.some((k) => k.id === c.id))[0];
      if (added) toast("Новый канал " + added.number + ": " + added.title);
    }
    if (!$("#list").hidden) drawList();
  }

  // Turns the TV on: finds the server and continues the last film.
  async function boot() {
    halt();
    const mine = attempt;
    const last = channel;
    channel = null;
    for (let tries = 0; mine === attempt; tries++) {
      try {
        await load();
        if (mine !== attempt) return;
        if (channels.length) {
          const same = last && channels.filter((c) => c.id === last.id)[0];
          return tune(same || channels.filter((c) => c.last)[0] || channels[0]);
        }
        card("Каналов пока нет", "Скачай первый фильм с телефона или компьютера: " + server.replace("http://", "") + ". Он появится здесь сам.");
      } catch (error) {
        if (mine !== attempt) return;
        if (error.status === 401) card("Телевизор не узнали", "На сервере сменился секрет GoFlix. Собери и установи приложение заново.");
        else if (tries > 0) card("Не вижу сервер", "Проверь, что компьютер с фильмами включён и подключён к домашней сети. Я продолжаю искать.");
      }
      await new Promise((done) => setTimeout(done, 3000));
    }
  }

  function tune(next) {
    if (channel && channel !== next) save({ stopped: true });
    channel = next;
    failures = 0;
    help = Math.max(helpFor[next.file] || 0, next.convertVideo ? 2 : next.convert ? 1 : 0);
    card(null);
    closeRail();
    closeOptions();
    closeList();
    snow(true);
    start(next.position || 0);
    wake();
  }

  // --- Rewinding ------------------------------------------------------------

  let target = null, presses = 0, seekTimer, calmTimer;

  function rewind(direction) {
    if (!started || !channel.duration) return;
    presses++;
    clearTimeout(calmTimer);
    calmTimer = setTimeout(() => { presses = 0; }, 900);
    const step = presses > 20 ? 120 : presses > 8 ? 30 : 10; // holding the key goes faster
    const from = target === null ? position : target;
    target = Math.min(Math.max(0, from + direction * step), Math.max(0, channel.duration - 5));
    wake();
    clearTimeout(seekTimer);
    seekTimer = setTimeout(land, 700);
  }

  function land() {
    clearTimeout(seekTimer);
    if (target === null) return;
    const at = target;
    target = null;
    if (!started) return;
    position = at;
    if (help > 0) return void start(at).then(drawPlate);
    const mine = attempt;
    settling = true;
    const done = () => {
      if (mine !== attempt) return;
      settling = false;
      if (paused) pause(false);
      save();
    };
    try {
      av.seekTo(Math.round(at * 1000), done, () => { if (mine === attempt) start(at); });
    } catch (e) { start(at); }
  }

  function pause(on) {
    if (!started) return;
    try { if (on) av.pause(); else av.play(); } catch (e) { return void start(position); }
    paused = on;
    if (on) save();
    wake();
  }

  // --- Screen ---------------------------------------------------------------

  const clock = (s) => {
    s = Math.max(0, Math.floor(s));
    const two = (n) => ("0" + n).slice(-2);
    return Math.floor(s / 3600) + ":" + two(Math.floor(s / 60) % 60) + ":" + two(s % 60);
  };
  const left = (c) => {
    const minutes = Math.ceil((c.duration - (c.position || 0)) / 60);
    const text = minutes >= 60 ? Math.floor(minutes / 60) + " ч " + (minutes % 60) + " мин" : minutes + " мин";
    return c.duration ? (c.position > 60 ? "осталось " : "") + text : "";
  };
  const joined = (parts) => parts.filter(Boolean).join(" · ");

  function node(tag, text, className) {
    const element = document.createElement(tag);
    if (text) element.textContent = text;
    if (className) element.className = className;
    return element;
  }

  function card(title, text) {
    $("#card").className = title ? "on" : "";
    if (!title) return;
    snow(false);
    $("#plate").hidden = true;
    closeList();
    $("#card h1").textContent = title;
    $("#card p").textContent = text;
  }

  // Snow covers the seconds a film needs to start.
  const canvas = $("#snow canvas"), flakes = [];
  let snowTimer;
  function snow(on) {
    clearInterval(snowTimer);
    $("#snow").className = on ? "on c" + channel.color : "";
    if (!on) return;
    const pen = canvas.getContext("2d");
    if (!flakes.length) {
      for (let n = 0; n < 5; n++) {
        const frame = pen.createImageData(canvas.width, canvas.height);
        for (let i = 0; i < frame.data.length; i += 4) {
          const light = Math.random();
          frame.data[i] = 21; frame.data[i + 1] = 19; frame.data[i + 2] = 15;
          frame.data[i + 3] = 255 * (light > 0.8 ? 0.15 : 0.62 + light * 0.45);
        }
        flakes.push(frame);
      }
    }
    let n = 0;
    const draw = () => pen.putImageData(flakes[n++ % flakes.length], 0, 0);
    draw();
    snowTimer = setInterval(draw, 60);
  }

  let sleepTimer;
  function wake() {
    if (!channel || $("#card").className || !$("#list").hidden) return;
    $("#plate").hidden = false;
    drawPlate();
    clearTimeout(sleepTimer);
    sleepTimer = setTimeout(() => {
      if (started && !paused && target === null) $("#plate").hidden = true;
      else if (!paused) wake();
    }, 4000);
  }

  function drawPlate() {
    const plate = $("#plate");
    if (plate.hidden || !channel) return;
    const at = target === null ? position : target;
    const ends = new Date(Date.now() + (channel.duration - at) * 1000);
    const now = new Date();
    const time = (d) => d.getHours() + ":" + ("0" + d.getMinutes()).slice(-2);
    plate.className = "c" + channel.color + (target === null ? "" : " seeking");
    plate.querySelector(".number").textContent = channel.number;
    plate.querySelector("h2").textContent = channel.title;
    plate.querySelector(".state").textContent = paused ? "Пауза" : time(now);
    plate.querySelector(".meta").textContent = joined([channel.episode, channel.year, channel.quality]);
    plate.querySelector(".line i").style.width = (channel.duration ? Math.min(100, at / channel.duration * 100) : 0) + "%";
    plate.querySelector(".now").textContent = clock(at);
    plate.querySelector(".total").textContent = channel.duration ? clock(channel.duration) : "";
    plate.querySelector(".end").textContent = paused ? "▼ звук и серии · «Назад» все фильмы" : channel.duration ? "закончится в " + time(ends) : "";
  }

  let toastTimer;
  function toast(text) {
    $("#toast").textContent = text;
    $("#toast").hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { $("#toast").hidden = true; }, 3500);
  }

  // --- Drum of channels -----------------------------------------------------

  const rail = $("#rail"), drum = $("#rail > div");
  let chosen = 0, zapTimer;

  function closeRail() {
    clearTimeout(zapTimer);
    rail.hidden = true;
  }

  function turn(step) {
    if (!channels.length) return;
    if (rail.hidden) {
      if (started) channel.position = position;
      closeOptions();
      drum.textContent = "";
      channels.forEach((c) => {
        const row = node("div", "", "row c" + c.color), about = node("div");
        about.appendChild(node("strong", c.title));
        about.appendChild(node("span", joined([c.episode, c.year, left(c)])));
        row.appendChild(node("b", String(c.number)));
        row.appendChild(about);
        drum.appendChild(row);
      });
      chosen = Math.max(0, channels.indexOf(channel));
      rail.hidden = false;
      $("#plate").hidden = true;
    }
    chosen = (chosen + step + channels.length) % channels.length;
    Array.prototype.forEach.call(drum.children, (row, i) => row.classList.toggle("on", i === chosen));
    drum.style.transform = "translateY(" + -9 * chosen + "rem)";
    clearTimeout(zapTimer);
    zapTimer = setTimeout(zap, 900);
  }

  function zap() {
    const next = channels[chosen];
    const showing = !$("#card").className;
    if (next === channel && showing) { closeRail(); wake(); } else if (next) tune(next);
  }

  // --- List of films ----------------------------------------------------------

  const COLUMNS = 4;
  let picked = ""; // id of the channel under the cursor

  function closeList() { $("#list").hidden = true; }

  // The film goes on behind the list, until another one is chosen.
  function openList(title) {
    if (started) channel.position = position;
    closeRail();
    closeOptions();
    $("#plate").hidden = true;
    $("#list h1").textContent = title || "Все фильмы";
    $("#list").hidden = false;
    picked = (channel || channels[0]).id;
    drawList();
    load().catch(() => {}); // new films and places reached on other screens
  }

  function drawList() {
    const films = $("#list .films");
    films.textContent = "";
    channels.forEach((c) => {
      const film = node("div", "", "film c" + c.color), line = node("i");
      const now = c === channel && started;
      film.appendChild(node("b", String(c.number)));
      film.appendChild(node("strong", c.title));
      film.appendChild(node("span", now ? "Идёт сейчас" : c.episode || joined([c.year, left(c)])));
      line.style.width = (c.duration ? Math.min(100, (c.position || 0) / c.duration * 100) : 0) + "%";
      film.appendChild(line);
      films.appendChild(film);
    });
    point();
  }

  const pickedAt = () => Math.max(0, channels.map((c) => c.id).indexOf(picked));

  function point() {
    const films = $("#list .films"), view = $("#list .window").clientHeight, at = pickedAt();
    Array.prototype.forEach.call(films.children, (film, i) => film.classList.toggle("on", i === at));
    const film = films.children[at];
    const middle = film.offsetTop - (view - film.offsetHeight) / 2;
    films.style.transform = "translateY(" + -Math.max(0, Math.min(middle, films.offsetHeight - view)) + "px)";
  }

  function step(by) {
    const at = pickedAt(), last = channels.length - 1;
    // Down from the row above a short one goes to its end.
    const to = at + by > last && Math.floor(last / COLUMNS) > Math.floor(at / COLUMNS) ? last : at + by;
    if (to < 0 || to > last) return;
    picked = channels[to].id;
    point();
  }

  function pick() {
    const next = channels[pickedAt()];
    if (next === channel && started) { closeList(); wake(); } else tune(next);
  }

  // Digits of the remote
  let typed = "", typeTimer;
  function type(digit) {
    typed += digit;
    $("#digits").textContent = typed;
    $("#digits").hidden = false;
    clearTimeout(typeTimer);
    const highest = channels.reduce((max, c) => Math.max(max, c.number), 0);
    typeTimer = setTimeout(jump, Number(typed) * 10 > highest ? 350 : 1500);
  }
  function jump() {
    clearTimeout(typeTimer);
    const number = Number(typed);
    typed = "";
    $("#digits").hidden = true;
    const next = channels.filter((c) => c.number === number)[0];
    if (!next) toast("Канала " + number + " нет");
    else if (next !== channel || $("#card").className) tune(next);
    else { closeList(); wake(); }
  }

  // --- Episode and sound ----------------------------------------------------

  let rows = null, row = 0;

  function closeOptions() {
    rows = null;
    $("#options").hidden = true;
  }

  async function openOptions() {
    const of = channel;
    let found;
    try { found = await ask("/channels/" + of.id + "/options"); } catch (e) { return toast("Сервер не отвечает"); }
    if (of !== channel || !paused) return;
    const list = (name, key, items) => ({
      name, key, values: items.map((i) => ({ label: i.label, value: i.file || i.index })),
      at: Math.max(0, items.map((i) => i.current).indexOf(true)),
    });
    rows = [];
    if ((found.episodes || []).length > 1) rows.push(list("Серия", "file", found.episodes));
    if ((found.audio || []).length) rows.push(list("Звук", "audio", found.audio));
    rows.forEach((r) => { r.was = r.at; });
    rows.push({ name: "С начала", key: "restart", values: [{ label: "", value: true }], at: 0 });
    row = 0;
    drawOptions();
  }

  function drawOptions() {
    const box = $("#options");
    box.textContent = "";
    box.className = "c" + channel.color;
    rows.forEach((r, i) => {
      const line = node("div", "", (i === row ? "on" : "") + (r.values.length > 1 ? " many" : ""));
      line.appendChild(node("b", r.name));
      line.appendChild(node("span", r.values[r.at].label));
      box.appendChild(line);
    });
    box.hidden = false;
  }

  async function applyOptions() {
    const choice = {};
    if (rows[row].key === "restart") choice.restart = true;
    rows.forEach((r) => { if (r.key !== "restart" && r.at !== r.was) choice[r.key] = r.values[r.at].value; });
    closeOptions();
    if (!Object.keys(choice).length) return pause(false);
    try {
      await report(); // the new sound continues from this very place
      const next = await ask("/channels/" + channel.id + "/options", {}, choice);
      delete helpFor[next.file];
      tune(Object.assign(channel, next));
    } catch (e) { toast("Не получилось. Попробуй ещё раз."); }
  }

  // --- Remote ---------------------------------------------------------------

  const ENTER = 13, LEFT = 37, UP = 38, RIGHT = 39, DOWN = 40, BACK = 10009;
  const CHANNEL_UP = 427, CHANNEL_DOWN = 428, PLAY_PAUSE = 10252, PLAY = 415, PAUSE = 19, STOP = 413, REWIND = 412, FORWARD = 417;
  const CHANNEL_LIST = 10073, GUIDE = 458;
  let leaving = 0;

  function press(key) {
    if (key >= 48 && key <= 57) return type(String(key - 48));
    if (typed && key === ENTER) return jump();
    if (rows) {
      const r = rows[row];
      if (key === UP || key === DOWN) row = (row + (key === UP ? -1 : 1) + rows.length) % rows.length;
      else if (key === LEFT || key === RIGHT) r.at = (r.at + (key === LEFT ? -1 : 1) + r.values.length) % r.values.length;
      else if (key === ENTER) return applyOptions();
      else if (key === BACK) return closeOptions();
      else { closeOptions(); return press(key); }
      return drawOptions();
    }
    if (!$("#list").hidden) {
      if (key === LEFT) return step(-1);
      if (key === RIGHT) return step(1);
      if (key === UP || key === CHANNEL_DOWN) return step(-COLUMNS);
      if (key === DOWN || key === CHANNEL_UP) return step(COLUMNS);
      if (key === ENTER) return pick();
      if (key === BACK) return leave();
      if (key === REWIND || key === FORWARD) return;
    }
    if (!rail.hidden && key === ENTER) return zap();
    if (!rail.hidden && key === BACK) return closeRail();

    switch (key) {
      case DOWN:
        if (paused && rail.hidden) return openOptions();
        return turn(1);
      case UP: return turn(-1);
      case CHANNEL_UP: return turn(1);
      case CHANNEL_DOWN: return turn(-1);
      case LEFT: case REWIND: return rewind(-1);
      case RIGHT: case FORWARD: return rewind(1);
      case PLAY: return pause(false);
      case PAUSE: case STOP: return pause(true);
      case ENTER: case PLAY_PAUSE:
        if (target !== null) return land();
        if ($("#card").className) return channel ? tune(channel) : undefined;
        return pause(!paused);
      case BACK: case CHANNEL_LIST: case GUIDE:
        if (channels.length) return openList();
        if (key === BACK) leave();
    }
  }

  function leave() {
    if (Date.now() - leaving < 3000) {
      save({ stopped: true });
      return void setTimeout(() => tizen.application.getCurrentApplication().exit(), 200);
    }
    leaving = Date.now();
    toast("Нажми «Назад» ещё раз, чтобы выйти");
  }

  ["ChannelUp", "ChannelDown", "ChannelList", "Guide", "MediaPlayPause", "MediaPlay", "MediaPause", "MediaStop", "MediaRewind", "MediaFastForward",
    "0", "1", "2", "3", "4", "5", "6", "7", "8", "9"].forEach((name) => {
    try { tizen.tvinputdevice.registerKey(name); } catch (e) { /* this remote has no such key */ }
  });
  addEventListener("keydown", (event) => { event.preventDefault(); press(event.keyCode); });

  // The TV was switched off or another app came forward, then back.
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) { save({ stopped: true }); halt(); } else boot();
  });

  setInterval(() => { if (started && !paused) save(); }, 10000);
  setInterval(() => { if (started) load().catch(() => {}); }, 20000);
  boot();
})();
