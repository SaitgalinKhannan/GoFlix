//! Sign-in, the mosaic of channels and downloads.
use crate::{
    api::{Api, Channel, Fail, Torrent},
    look::{self, BARS, CREAM, DIM, INK, LINE, PANEL},
    player::Player,
    settings::Settings,
    watch::{Leave, Watch},
};
use egui::{Align, Align2, CursorIcon, Key, Layout, Margin, Rect, RichText, Sense, Ui, Vec2, pos2, vec2};
use std::{
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
        mpsc::{self, Receiver, Sender},
    },
    thread,
    time::{Duration, Instant},
};

/// What background work tells the interface.
pub enum News {
    SignedIn(Settings),
    SignInFailed(String),
    PasswordNeeded,
    SignedOut,
    Channels(Vec<Channel>),
    Torrents(Vec<Torrent>),
    Offline,
    /// How a channel goes on after its film or settings changed.
    Continue(Channel),
    Toast(String),
}

/// Sends news from any thread and wakes the interface.
#[derive(Clone)]
pub struct Post {
    sender: Sender<News>,
    ctx: egui::Context,
}

impl Post {
    pub fn send(&self, news: News) {
        let _ = self.sender.send(news);
        self.ctx.request_repaint();
    }

    /// Runs a request in the background; its failure becomes a message.
    pub fn run(&self, api: &Arc<Api>, work: impl FnOnce(&Api) -> Result<Option<News>, Fail> + Send + 'static) {
        let (post, api) = (self.clone(), api.clone());
        thread::spawn(move || match work(&api) {
            Ok(Some(news)) => post.send(news),
            Ok(None) => {}
            Err(Fail::Offline) => post.send(News::Toast("Сервер не отвечает".into())),
            Err(Fail::Denied) => post.send(News::SignedOut),
            Err(Fail::Other(text)) => post.send(News::Toast(format!("Не получилось: {text}"))),
        });
    }
}

#[derive(Default)]
struct SignIn {
    server: String,
    username: String,
    password: String,
    protected: bool, // the server has a password
    busy: bool,
    error: String,
}

/// A connection that keeps the lists fresh until it is dropped.
struct Link {
    api: Arc<Api>,
    stop: Arc<AtomicBool>,
}

impl Link {
    fn new(settings: Settings, post: Post) -> Self {
        let api = Arc::new(Api::new(settings));
        let stop = Arc::new(AtomicBool::new(false));
        let (its_api, its_stop) = (api.clone(), stop.clone());
        thread::spawn(move || {
            while !its_stop.load(Ordering::Relaxed) {
                let channels = its_api.channels().map(News::Channels);
                let torrents = its_api.torrents().map(News::Torrents);
                for answer in [channels, torrents] {
                    match answer {
                        _ if its_stop.load(Ordering::Relaxed) => return,
                        Ok(news) => post.send(news),
                        Err(Fail::Denied) => return post.send(News::SignedOut),
                        Err(Fail::Offline) => post.send(News::Offline),
                        Err(Fail::Other(text)) => eprintln!("server: {text}"),
                    }
                }
                thread::sleep(Duration::from_secs(2));
            }
        });
        Self { api, stop }
    }
}

impl Drop for Link {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Relaxed);
    }
}

pub struct App {
    news: Receiver<News>,
    post: Post,
    link: Option<Link>,
    sign_in: SignIn,
    channels: Vec<Channel>,
    torrents: Vec<Torrent>,
    /// None until the first answer.
    online: Option<bool>,
    source: String,
    deleting: Option<Torrent>,
    toast: Option<(String, Instant)>,
    player: Player,
    watch: Option<Watch>,
    waiting: Vec<String>,
}

impl App {
    pub fn new(cc: &eframe::CreationContext<'_>, waiting: Vec<String>) -> Result<Self, String> {
        look::dress(&cc.egui_ctx);
        let (sender, news) = mpsc::channel();
        let settings = Settings::load();
        let server = if settings.server.is_empty() { "http://goflix.local".into() } else { settings.server.clone() };
        let mut app = Self {
            news,
            post: Post { sender, ctx: cc.egui_ctx.clone() },
            link: None,
            sign_in: SignIn { server, ..Default::default() },
            channels: Vec::new(),
            torrents: Vec::new(),
            online: None,
            source: String::new(),
            deleting: None,
            toast: None,
            player: Player::new(cc)?,
            watch: None,
            waiting,
        };
        if !settings.refresh_token.is_empty() {
            app.connect(settings);
        }
        Ok(app)
    }

    fn connect(&mut self, settings: Settings) {
        let link = Link::new(settings, self.post.clone());
        for source in std::mem::take(&mut self.waiting) {
            add(&self.post, &link.api, source);
        }
        self.online = None;
        self.link = Some(link);
    }

    fn sign_out(&mut self) {
        if let Some(watch) = self.watch.take() {
            watch.leave(&mut self.player);
        }
        if let Some(link) = self.link.take() {
            let settings = Settings { server: link.api.settings().server, ..Default::default() };
            if let Err(error) = settings.save() {
                eprintln!("cannot save settings: {error}");
            }
        }
        self.channels.clear();
        self.torrents.clear();
    }

    fn tune(&mut self, channel: Channel, ctx: &egui::Context) {
        let Some(link) = &self.link else { return };
        if let Some(watch) = self.watch.take() {
            watch.leave(&mut self.player);
        }
        match Watch::start(channel, link.api.clone(), self.post.clone(), &mut self.player, ctx) {
            Ok(watch) => self.watch = Some(watch),
            Err(error) => self.say(format!("Не получилось включить: {error}")),
        }
    }

    fn say(&mut self, text: String) {
        self.toast = Some((text, Instant::now()));
    }

    fn read_news(&mut self, ctx: &egui::Context) {
        while let Ok(news) = self.news.try_recv() {
            match news {
                News::SignedIn(settings) => {
                    if let Err(error) = settings.save() {
                        self.say(format!("Не получилось запомнить вход: {error}"));
                    }
                    self.sign_in = SignIn { server: settings.server.clone(), ..Default::default() };
                    self.connect(settings);
                }
                News::SignInFailed(text) => {
                    self.sign_in.busy = false;
                    self.sign_in.error = text;
                }
                News::PasswordNeeded => {
                    self.sign_in.busy = false;
                    self.sign_in.error = if self.sign_in.protected { "Неверный логин или пароль" } else { "Нужен пароль" }.into();
                    self.sign_in.protected = true;
                }
                News::SignedOut => {
                    if self.link.is_some() {
                        self.sign_out();
                        self.sign_in.protected = true;
                        self.sign_in.error = "Вход устарел, войди ещё раз".into();
                    }
                }
                News::Channels(list) => {
                    self.online = Some(true);
                    self.channels = list;
                }
                News::Torrents(list) => self.torrents = list,
                News::Offline => self.online = Some(false),
                News::Continue(channel) => {
                    if self.watch.as_ref().is_some_and(|watch| watch.channel.id == channel.id) {
                        if self.watch.as_ref().is_some_and(|watch| watch.channel.file != channel.file) {
                            self.tune(channel, ctx);
                        } else {
                            self.watch = None; // the film is over
                            self.player.stop();
                            ctx.send_viewport_cmd(egui::ViewportCommand::Fullscreen(false));
                        }
                    }
                }
                News::Toast(text) => self.say(text),
            }
        }
    }

    fn sign_in_page(&mut self, ui: &mut Ui) {
        let area = ui.max_rect();
        let card = Rect::from_center_size(area.center(), vec2(400.0, if self.sign_in.protected { 500.0 } else { 320.0 }));
        look::bars(ui.painter(), Rect::from_min_size(card.min, vec2(400.0, 96.0)));
        let body = Rect::from_min_max(pos2(card.left(), card.top() + 96.0), card.max);
        ui.painter().rect_filled(body, 0.0, PANEL);
        let form = &mut self.sign_in;
        let mut go = false;
        ui.scope_builder(egui::UiBuilder::new().max_rect(body.shrink(26.0)), |ui| {
            ui.visuals_mut().extreme_bg_color = INK;
            ui.label(RichText::new("GoFlix").font(look::display(26.0)));
            let fields = [
                ("Адрес сервера", &mut form.server, false),
                ("Логин", &mut form.username, false),
                ("Пароль", &mut form.password, true),
            ];
            for (name, value, secret) in fields.into_iter().take(if form.protected { 3 } else { 1 }) {
                ui.label(RichText::new(name).font(look::strong(14.0)));
                let answer = look::field(ui, value, "", 348.0, secret);
                go |= answer.lost_focus() && ui.input(|i| i.key_pressed(Key::Enter));
            }
            ui.add_space(6.0);
            ui.horizontal(|ui| {
                go |= look::main_button(ui, if form.busy { "Подключаюсь…" } else if form.protected { "Войти" } else { "Подключиться" }).clicked();
                ui.add(egui::Label::new(RichText::new(&form.error).font(look::text(14.0)).color(BARS[4])).wrap());
            });
        });
        if go && !form.busy {
            form.busy = true;
            form.error.clear();
            let mut server = form.server.trim().trim_end_matches('/').to_string();
            if !server.contains("://") {
                server = format!("http://{server}");
            }
            let (username, password, post) = (form.username.trim().to_string(), form.password.clone(), self.post.clone());
            thread::spawn(move || {
                post.send(match Api::sign_in(&server, &username, &password) {
                    Ok(settings) => News::SignedIn(settings),
                    Err(Fail::Denied) => News::PasswordNeeded,
                    Err(Fail::Offline) => News::SignInFailed("Сервер не отвечает".into()),
                    Err(Fail::Other(text)) => News::SignInFailed(text),
                });
            });
        }
    }

    fn home(&mut self, ui: &mut Ui) {
        let Some(api) = self.link.as_ref().map(|link| link.api.clone()) else { return };
        let mut chosen = None;
        egui::ScrollArea::vertical().auto_shrink(false).show(ui, |ui| {
            let side = ((ui.available_width() - 1160.0) / 2.0).max(28.0);
            egui::Frame::new().inner_margin(Margin::symmetric(side as i8, 22)).show(ui, |ui| {
                self.header(ui);
                ui.add_space(10.0);
                self.add_form(ui, &api);
                ui.add_space(20.0);
                ui.label(RichText::new("Каналы").font(look::display(21.0)));
                chosen = self.mosaic(ui);
                if !self.torrents.is_empty() {
                    ui.add_space(24.0);
                    ui.label(RichText::new("Закачки").font(look::display(21.0)));
                    for torrent in self.torrents.clone() {
                        self.torrent_row(ui, &api, &torrent);
                    }
                }
            });
        });
        self.confirm_delete(ui, &api);
        if let Some(channel) = chosen {
            let ctx = ui.ctx().clone();
            self.tune(channel, &ctx);
        }
    }

    fn header(&mut self, ui: &mut Ui) {
        // A server without a password gives everybody the same key.
        let open = self.link.as_ref().is_some_and(|link| link.api.settings().player_token == "open");
        ui.allocate_ui_with_layout(vec2(ui.available_width(), 46.0), Layout::left_to_right(Align::Center), |ui| {
            let (mark, _) = ui.allocate_exact_size(vec2(36.0, 26.0), Sense::hover());
            look::bars(ui.painter(), mark);
            ui.add_space(4.0);
            ui.label(RichText::new("GoFlix").font(look::display(20.0)));
            ui.with_layout(Layout::right_to_left(Align::Center), |ui| {
                if look::quiet_button(ui, if open { "Сменить сервер" } else { "Выйти" }).clicked() {
                    self.sign_out();
                }
                let sum = |speed: fn(&Torrent) -> f64| look::bytes(self.torrents.iter().map(speed).sum());
                let speeds = format!("Приём {}/с, отдача {}/с", sum(|t| t.download_speed), sum(|t| t.upload_speed));
                let state = if self.online == Some(false) { "Сервер не отвечает, пробую ещё".into() } else { speeds };
                ui.label(RichText::new(state).font(look::text(15.0)).color(DIM));
            });
        });
    }

    fn add_form(&mut self, ui: &mut Ui, api: &Arc<Api>) {
        ui.allocate_ui_with_layout(vec2(ui.available_width(), 46.0), Layout::right_to_left(Align::Center), |ui| {
            if look::button(ui, "Файл .torrent").clicked() {
                let (post, api) = (self.post.clone(), api.clone());
                thread::spawn(move || {
                    let files = rfd::FileDialog::new().add_filter("Торренты", &["torrent"]).pick_files();
                    for file in files.unwrap_or_default() {
                        add(&post, &api, file.to_string_lossy().into_owned());
                    }
                });
            }
            let mut go = look::main_button(ui, "Скачать").clicked();
            let answer = look::field(ui, &mut self.source, "Вставь magnet-ссылку на фильм", ui.available_width(), false);
            go |= answer.lost_focus() && ui.input(|i| i.key_pressed(Key::Enter));
            if go && !self.source.trim().is_empty() {
                add(&self.post, api, std::mem::take(&mut self.source).trim().to_string());
            }
        });
    }

    fn mosaic(&self, ui: &mut Ui) -> Option<Channel> {
        if self.channels.is_empty() {
            let text = match self.online {
                None => "Смотрю, что есть…",
                _ => "Здесь появятся скачанные фильмы. Каждый станет каналом со своим номером.",
            };
            ui.label(RichText::new(text).color(DIM));
            return None;
        }
        let mut chosen = None;
        const GAP: f32 = 6.0;
        let columns = ((ui.available_width() + GAP) / 270.0).floor().max(1.0);
        let size = vec2((ui.available_width() + GAP) / columns - GAP, 208.0);
        egui::Grid::new("mosaic").spacing(Vec2::splat(GAP)).min_col_width(0.0).show(ui, |ui| {
            for (i, channel) in self.channels.iter().enumerate() {
                let (rect, answer) = ui.allocate_exact_size(size, Sense::click());
                tile(ui, rect, channel, answer.hovered() || answer.has_focus());
                if answer.on_hover_cursor(CursorIcon::PointingHand).clicked() {
                    chosen = Some(channel.clone());
                }
                if (i + 1) % columns as usize == 0 {
                    ui.end_row();
                }
            }
        });
        chosen
    }

    fn torrent_row(&mut self, ui: &mut Ui, api: &Arc<Api>, torrent: &Torrent) {
        ui.add_space(4.0);
        let (rule, _) = ui.allocate_exact_size(vec2(ui.available_width(), 1.0), Sense::hover());
        ui.painter().rect_filled(rule, 0.0, LINE);
        let running = !matches!(torrent.status.as_str(), "paused" | "completed" | "error");
        ui.horizontal(|ui| {
            let width = ui.available_width() - 250.0;
            ui.allocate_ui_with_layout(vec2(width, 48.0), Layout::top_down(Align::Min), |ui| {
                ui.set_width(width);
                ui.spacing_mut().item_spacing.y = 2.0;
                ui.add(egui::Label::new(RichText::new(&torrent.name).font(look::strong(16.0))).truncate());
                let color = if torrent.status == "error" { BARS[4] } else { DIM };
                ui.add(egui::Label::new(RichText::new(details(torrent)).font(look::text(14.0)).color(color)).truncate());
            });
            ui.with_layout(Layout::right_to_left(Align::Center), |ui| {
                if look::quiet_button(ui, "Удалить").clicked() {
                    self.deleting = Some(torrent.clone());
                }
                let (label, command) = if running { ("Остановить", "stop") } else { ("Продолжить", "start") };
                if look::quiet_button(ui, label).clicked() {
                    let id = torrent.id.clone();
                    self.post.run(api, move |api| api.command(&id, command).map(|()| None));
                }
            });
        });
        if torrent.progress < 1.0 {
            let (bar, _) = ui.allocate_exact_size(vec2(ui.available_width(), 4.0), Sense::hover());
            look::progress(ui.painter(), bar, torrent.progress, BARS[0], PANEL);
        }
    }

    fn confirm_delete(&mut self, ui: &mut Ui, api: &Arc<Api>) {
        let Some(torrent) = self.deleting.clone() else { return };
        let frame = egui::Frame::new().fill(PANEL).inner_margin(Margin::same(26));
        let answer = egui::Modal::new(egui::Id::unique("delete")).frame(frame).show(ui.ctx(), |ui| {
            ui.set_width(440.0);
            ui.label(RichText::new("Удалить фильм?").font(look::display(20.0)));
            ui.add(egui::Label::new(format!("«{}» исчезнет с диска и из каналов.", torrent.name)).wrap());
            ui.add_space(10.0);
            ui.horizontal(|ui| {
                if look::main_button(ui, "Удалить").clicked() {
                    let id = torrent.id.clone();
                    self.post.run(api, move |api| api.delete(&id).map(|()| Some(News::Toast("Удалено".into()))));
                    self.deleting = None;
                }
                if look::button(ui, "Оставить").clicked() {
                    self.deleting = None;
                }
            });
        });
        if answer.should_close() {
            self.deleting = None;
        }
    }

    fn show_toast(&mut self, ui: &Ui) {
        let Some((text, since)) = &self.toast else { return };
        if since.elapsed() > Duration::from_secs(4) {
            self.toast = None;
            return;
        }
        let painter = ui.ctx().layer_painter(egui::LayerId::new(egui::Order::Tooltip, egui::Id::unique("toast")));
        let galley = painter.layout(text.clone(), look::strong(16.0), INK, 460.0);
        let size = galley.size() + vec2(36.0, 24.0);
        let corner = ui.max_rect().right_top() + vec2(-28.0 - size.x, 24.0);
        painter.rect_filled(Rect::from_min_size(corner, size), 0.0, CREAM);
        painter.galley(corner + vec2(18.0, 12.0), galley, INK);
        ui.ctx().request_repaint_after(Duration::from_millis(500));
    }
}

fn add(post: &Post, api: &Arc<Api>, source: String) {
    post.run(api, move |api| api.add(&source).map(|()| Some(News::Toast("Скачиваю. Фильм станет каналом, когда загрузится.".into()))));
}

fn tile(ui: &Ui, rect: Rect, channel: &Channel, hot: bool) {
    let color = BARS[channel.color % 6];
    let painter = ui.painter();
    painter.rect_filled(rect, 3.0, if hot { color.lerp_to_gamma(CREAM, 0.25) } else { color });
    painter.text(rect.min + vec2(16.0, 8.0), Align2::LEFT_TOP, channel.number, look::display(66.0), INK);
    if channel.on_air {
        let tag = Rect::from_min_size(rect.right_top() + vec2(-92.0, 16.0), vec2(76.0, 26.0));
        painter.rect_filled(tag, 3.0, INK);
        painter.text(tag.center(), Align2::CENTER_CENTER, "смотрят", look::strong(13.0), color);
    }
    let width = rect.width() - 32.0;
    look::line(painter, rect.left_bottom() + vec2(16.0, -70.0), &channel.title, look::strong(18.0), INK, width);
    look::line(painter, rect.left_bottom() + vec2(16.0, -43.0), &about(channel), look::text(14.0), INK, width);
    let bar = Rect::from_min_max(rect.left_bottom() - vec2(0.0, 8.0), rect.max);
    let share = if channel.duration > 0.0 { channel.position / channel.duration } else { 0.0 };
    look::progress(painter, bar, share, INK, INK.gamma_multiply(0.22));
}

/// "1995 · 4K · осталось 1 ч 12 мин"
pub fn about(channel: &Channel) -> String {
    let year = if channel.year > 0 { channel.year.to_string() } else { String::new() };
    let time = match channel.duration - channel.position {
        _ if channel.duration <= 0.0 => String::new(),
        left if channel.position > 60.0 => format!("осталось\u{a0}{}", look::span(left)),
        _ => look::span(channel.duration),
    };
    look::joined(&[channel.episode.clone(), year, channel.quality.clone(), time])
}

fn details(t: &Torrent) -> String {
    let status = match t.status.as_str() {
        "metadata" => "Узнаю, что внутри",
        "queued" => "В очереди",
        "downloading" => "Скачивается",
        "seeding" => "Раздаётся",
        "completed" => "Скачан",
        "paused" => "Остановлен",
        "error" => return format!("Ошибка: {}", t.error),
        other => other,
    };
    let size = match t.status.as_str() {
        "metadata" => String::new(),
        _ if t.progress < 1.0 => format!("{} из {}", look::bytes(t.downloaded), look::bytes(t.size)),
        _ => look::bytes(t.size),
    };
    let speed = |label: &str, value: f64| if value > 0.0 { format!("{label} {}/с", look::bytes(value)) } else { String::new() };
    let eta = if t.status == "downloading" && t.eta > 0.0 { format!("ещё {}", look::span(t.eta)) } else { String::new() };
    look::joined(&[status.into(), size, speed("приём", t.download_speed), speed("отдача", t.upload_speed), eta])
}

impl eframe::App for App {
    fn ui(&mut self, ui: &mut Ui, frame: &mut eframe::Frame) {
        let ctx = ui.ctx().clone();
        self.read_news(&ctx);
        if let Some(watch) = &mut self.watch {
            match watch.show(ui, frame, &mut self.player, &self.channels) {
                Some(Leave::Home) => {
                    if let Some(watch) = self.watch.take() {
                        watch.leave(&mut self.player);
                    }
                    ctx.send_viewport_cmd(egui::ViewportCommand::Fullscreen(false));
                }
                Some(Leave::To(channel)) => self.tune(channel, &ctx),
                None => {}
            }
        } else if self.link.is_some() {
            egui::CentralPanel::default().frame(egui::Frame::new().fill(INK)).show(ui, |ui| self.home(ui));
        } else {
            egui::CentralPanel::default().frame(egui::Frame::new().fill(INK)).show(ui, |ui| self.sign_in_page(ui));
        }
        self.show_toast(ui);
    }

    fn on_exit(&mut self, _gl: Option<&eframe::glow::Context>) {
        if let Some(watch) = self.watch.take() {
            watch.save_now(&self.player);
        }
        self.player.close();
    }
}
