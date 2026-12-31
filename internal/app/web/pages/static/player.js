// Watching a channel in a phone browser. The server converts the film piece by
// piece, starting wherever the player jumps.
(() => {
  const root = document.getElementById("player");
  const video = root.querySelector("video");
  const $ = (id) => document.getElementById(id);
  let channel = JSON.parse(root.dataset.channel);
  let session = "", position = channel.position, dragging = false, quietTimer, slowTimer, openedAt = 0;
  let attempt = 0, opening = false;
  let wanted = localStorage.getItem("quality") || "1080";

  const clock = (s) => {
    s = Math.floor(s);
    const two = (n) => String(n).padStart(2, "0");
    return `${Math.floor(s / 3600)}:${two(Math.floor(s / 60) % 60)}:${two(s % 60)}`;
  };
  const note = (text) => { $("note").textContent = text; };
  const drop = (id) => { if (id) navigator.sendBeacon(`/api/v1/hls/${id}/close`); };
  const close = () => { drop(session); session = ""; };

  // What this film can be watched in. "original" is the picture from the file:
  // the best one, if the browser knows the format and the network is fast enough.
  function qualities() {
    const list = [{ id: "720", name: "720p", hint: "HD, до 4 Мбит/с" }];
    if (channel.width > 1280) list.push({ id: "1080", name: "1080p", hint: "Full HD, до 8 Мбит/с" });
    if (channel.original) {
      const able = video.canPlayType(channel.original.type) !== "";
      list.push({
        id: "original", name: channel.width > 1920 ? "4K" : "Как в файле", off: !able,
        hint: able ? `без сжатия, около ${channel.original.rate} Мбит/с` : "этот браузер не умеет",
      });
    }
    return list;
  }
  // The wish is remembered; a film that cannot fulfil it gets the next best.
  function quality() {
    const list = qualities().filter((q) => !q.off);
    return list.find((q) => q.id === wanted) || list.filter((q) => q.id !== "original").pop();
  }

  function menu(open) {
    const current = quality();
    $("quality").textContent = current.id === "original" && channel.width <= 1920 ? "Файл" : current.name;
    $("quality").setAttribute("aria-expanded", open);
    $("qualities").hidden = !open;
    root.classList.toggle("choosing", open);
    $("qualities").replaceChildren(...qualities().map((q) => {
      const button = document.createElement("button");
      const hint = document.createElement("small");
      hint.textContent = q.hint;
      button.append(q.name, hint);
      button.disabled = !!q.off;
      button.setAttribute("aria-pressed", q.id === current.id);
      button.onclick = () => {
        const changed = q.id !== quality().id;
        localStorage.setItem("quality", wanted = q.id);
        menu(false);
        if (changed) start();
      };
      return button;
    }));
  }

  async function start() {
    const mine = ++attempt; // a later choice cancels this one
    opening = true;
    openedAt = Date.now();
    video.pause();
    close();
    note("Включаю…");
    try {
      const query = new URLSearchParams({ audio: channel.audio, quality: quality().id, at: position });
      const answer = await fetch(`/api/v1/media/${channel.file}/hls?${query}`, { method: "POST" });
      if (!answer.ok) throw new Error(answer.status);
      const stream = await answer.json();
      if (mine !== attempt) return drop(stream.session);
      session = stream.session;
      video.src = stream.url;
      video.currentTime = position; // it may have been moved meanwhile
      opening = false;
      await video.play();
    } catch (error) {
      if (error.name === "AbortError" || mine !== attempt) return;
      opening = false;
      // Browsers forbid sound before the first touch on the page.
      note(error.name === "NotAllowedError" ? "Нажми ▶, чтобы смотреть" : "Не получилось включить. Попробуй ещё раз.");
    }
  }

  function seek(at) {
    position = Math.min(Math.max(0, at), Math.max(0, channel.duration - 5));
    if (video.src && !video.error) video.currentTime = position;
    show();
  }

  function show() {
    if (dragging) return;
    $("seek").value = position;
    $("now").textContent = clock(position);
  }

  async function report(extra) {
    const body = JSON.stringify({ channel: channel.id, file: channel.file, position, ...extra });
    const answer = await fetch("/api/v1/channels/progress", { method: "POST", body, keepalive: true });
    return answer.ok ? answer.json() : null;
  }

  function wake() {
    root.classList.remove("quiet");
    clearTimeout(quietTimer);
    quietTimer = setTimeout(() => { if (!video.paused && $("qualities").hidden) root.classList.add("quiet"); }, 3500);
  }

  const toggle = () => {
    if (opening) return;
    if (!video.src || video.error) start();
    else if (video.paused) video.play().catch(() => {}); // paused again before it began
    else video.pause();
  };

  $("play").onclick = toggle;
  $("quality").onclick = () => menu($("qualities").hidden);
  $("back").onclick = () => seek(position - 15);
  $("forward").onclick = () => seek(position + 30);
  $("seek").oninput = (e) => { dragging = true; $("now").textContent = clock(e.target.value); };
  $("seek").onchange = (e) => { dragging = false; seek(Number(e.target.value)); };
  $("full").onclick = () => {
    if (document.fullscreenElement) document.exitFullscreen();
    else if (root.requestFullscreen) root.requestFullscreen();
    else video.webkitEnterFullscreen(); // iPhone
  };
  root.addEventListener("click", wake);
  root.addEventListener("click", (e) => {
    if (!$("qualities").hidden && !e.target.closest("#quality, #qualities")) menu(false);
  });
  root.addEventListener("pointermove", wake);
  addEventListener("keydown", (e) => {
    const act = { " ": toggle, ArrowLeft: () => seek(position - 15), ArrowRight: () => seek(position + 30), f: $("full").onclick }[e.key];
    if (act && e.target.tagName !== "BUTTON") { e.preventDefault(); act(); wake(); }
  });

  const icon = (name) => {
    const use = $("play").querySelector("use");
    use.setAttribute("href", use.getAttribute("href").replace(/#.*/, "#" + name));
  };
  video.onplay = () => { icon("pause"); note(""); wake(); };
  video.onpause = () => { icon("play"); wake(); if (video.src && !video.ended) report(); };
  video.onwaiting = () => {
    note("Загружаю…");
    clearTimeout(slowTimer);
    slowTimer = setTimeout(() => {
      if (!video.paused && video.readyState < 3 && quality().id !== "720") note("Сеть не успевает. Попробуй качество ниже.");
    }, 10000);
  };
  video.onplaying = () => { clearTimeout(slowTimer); note(""); };
  video.onerror = () => {
    if (opening) return; // that was the previous stream
    // The last seconds of some files hold no picture, that is the end too.
    if (position > channel.duration - 8) finish();
    else if (Date.now() - openedAt > 15000) start(); // after a long pause the server has moved on
    else if (quality().id === "original") note("Это качество не пошло. Выбери другое.");
    else note("Связь прервалась. Нажми ▶, чтобы продолжить.");
  };
  video.ontimeupdate = () => {
    if (opening || video.seeking || video.readyState < 2) return;
    position = video.currentTime;
    show();
  };
  video.onended = finish;
  async function finish() {
    const next = await report({ finished: true });
    if (!next || next.file === channel.file) return void (location.href = "/");
    channel = next;
    $("episode").textContent = channel.episode || "";
    $("seek").max = channel.duration;
    $("total").textContent = clock(channel.duration);
    position = 0;
    menu(false);
    start();
  }
  video.onseeked = () => report();
  setInterval(() => { if (!video.paused && !video.ended) report(); }, 5000);
  // Save the place before leaving: a page being closed may not manage to.
  for (const link of root.querySelectorAll("a")) {
    link.onclick = async (event) => {
      event.preventDefault();
      video.onpause = null;
      video.pause();
      await report({ stopped: true }).catch(() => {});
      close();
      location.href = link.href;
    };
  }
  addEventListener("visibilitychange", () => { if (document.hidden && video.currentTime) report(); });
  addEventListener("pagehide", close);
  menu(false);

  if (!video.canPlayType("application/vnd.apple.mpegurl")) note("Этот браузер не умеет показывать каналы. Открой страницу в Chrome или Safari.");
  else start();
})();
